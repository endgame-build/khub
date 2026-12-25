// upgrade.go ports kb's cmd_upgrade / _replace_config / _schema_drift into
// the workspace core: bring an existing workspace up to the khub binary now
// on PATH.
//
// Deliberately not a re-init. Init never writes over a .khub/ file the
// workspace already owns — editing it IS the override mechanism. Upgrade must,
// because provision reads the workspace's own layer files and templates:
// leave old files in place and a type — or a section — shipped in a new
// preset can never reach an existing workspace, which makes the verb an
// upgrade in name only. So .khub/ goes FIRST: replace, re-read, then
// provision.
//
// An edited file is copied to <name>.bak before it is replaced. Overwriting
// is the point; doing it silently and unrecoverably to someone's own ontology
// is not. Publication stages originals and replacements for rollback and crash inspection.

package workspace

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

// UpgradeOptions controls planning and schema refresh. NoSchema keeps
// the workspace's .khub/ files — layers, templates and the provenance stamp —
// as they are and reports what the shipped ontology has that they do not. An
// ontology in khub's own vocabulary is still converted to Ossie.
type UpgradeOptions struct {
	NoSchema bool
	DryRun   bool
	// Preview runs dry-run tails against the prepared temporary workspace.
	Preview func(string) error
	// Unlock names the locked elements this run may remove: a type by name,
	// a predicate as `type.predicate`. A name that unlocks nothing is inert.
	Unlock []string
	// AcceptLoss names what this run may leave unread, spelled as Unlock is: a
	// type, or a field or relation as `type.name`. A name that loses nothing is
	// inert. errs.UnreadableSchema accepts that a schema khub cannot read is
	// replaced.
	AcceptLoss []string
	// Tails runs after a real upgrade has published, still under the workspace
	// lock, so the wire and index tails see exactly the tree the core
	// committed. The callee must use the Held variants (wire.WireHeld,
	// reindex.ReindexHeld): fsio.Locked is not re-entrant.
	// Tails are non-fatal; the hook returns nothing.
	Tails func(root string)
}

// ConfigChange is one workspace-owned file upgrade touched. Name and Backup
// are workspace-relative (.khub/storage.yaml, .khub/storage.yaml.bak); Action
// is "created" (the workspace had none — nothing to lose, no backup),
// "replaced", "converted" for an ontology whose language moved to Ossie
// and whose schema did not, or "renamed" for one whose types' own `status`
// upgrade renamed (Types). An unchanged file is not reported at all. Backup
// is "" when nothing was at risk: a replaced file whose only difference was
// the provenance header collects no .bak, and neither does an ontology that
// already declared what the preset ships.
type ConfigChange struct {
	Name   string
	Action string
	Backup string
	// Types names the types whose `status` an ActionRenamed change renamed to
	// StatusRename, in the order the resolver refused them.
	Types []string
}

// UpgradeResult is the outcome of one upgrade. Field order is the order the
// CLI's JSON payload preserves. Every slice is initialised empty, never nil,
// so the payload renders [] rather than null.
type UpgradeResult struct {
	// Path is in slash form on every platform, as khub prints every path.
	Path        string
	Preset      string
	VersionFrom string
	VersionTo   string
	Config      []ConfigChange
	// Carried lists the policy and storage keys kept from the workspace over
	// the shipped files (see settleCarried).
	Carried []Carried
	// Dropped lists the carried keys let go because the schema they produced
	// did not resolve (see settleCarried).
	Dropped []Dropped
	// LocationsKept lists the types that stay where the workspace has them while
	// the preset ships another location. Empty under NoSchema, which reads no
	// shipped location.
	LocationsKept []KeptLocation
	// SingletonsCreated names the singleton types this run minted — creations
	// only, the same rule init follows.
	SingletonsCreated []string
	// SchemaDrift lists the shipped types the workspace ontology lacks. Filled
	// only under NoSchema: after a refresh the files are never stale.
	SchemaDrift []string
	// PresetMissing is why the preset could not be read under NoSchema, where
	// the upgrade goes on without it and SchemaDrift stays empty. It is "" when
	// the preset was read.
	PresetMissing string
	DryRun        bool
	RemovedTypes  []string
	// Migrated lists the entities rewritten from a legacy shape, and
	// MigrationConflicts the ones left unchanged because their fields disagree.
	Migrated           []migrate.Entity
	MigrationConflicts []migrate.Conflict
	// SavedQueries and Templates list the ones that use a name the schema
	// renamed.
	SavedQueries []migrate.Reference
	Templates    []migrate.Reference
	// Reread lists the entities khub 0.38.0 read differently. They are left as
	// written.
	Reread []migrate.Entity
	// SchemaChanges lists what the upgrade removed from the workspace's schema,
	// renamed or changed in it. What it added is not listed.
	SchemaChanges []introspect.Change
	// Losses lists what the upgrade leaves unread, each accepted by name.
	Losses []errs.Loss
	// DroppedValues lists the values entities hold that the schema before the
	// upgrade allowed and the enum no longer lists. Unjudged counts those that may
	// have gone away with an earlier rename. Neither stops the upgrade.
	DroppedValues []migrate.DroppedValue
	Unjudged      migrate.Unjudged
	// Unmatched lists the AcceptLoss names that match no loss, when the schemas
	// were compared.
	Unmatched []string
	// NotCompared is why the schema before the upgrade, replaced as
	// errs.UnreadableSchema accepts, could not be compared with the one after
	// it, or "".
	NotCompared string
}

// lockedRemovals lists what the current schema locks and the candidate drops,
// in the current schema's declaration order: each type, then its locked
// predicates. all is every such element; blocked is all minus the unlocked
// names. A predicate goes with its type, so a removed type's locked
// predicates need their own unlock — every locked element a migration
// removes is named, never implied. A declared rename to another relation keeps
// the edges, so it removes nothing. An unlock that names nothing is inert.
func lockedRemovals(old, next *schema.ResolvedSchema, unlock []string) (blocked, all []string) {
	unlocked := map[string]bool{}
	for _, n := range unlock {
		unlocked[n] = true
	}
	blocked, all = []string{}, []string{}
	add := func(name string) {
		all = append(all, name)
		if !unlocked[name] {
			blocked = append(blocked, name)
		}
	}
	for _, name := range old.Types.Keys() {
		ot, _ := old.Types.Get(name)
		nt, kept := next.Types.Get(name)
		if ot.Locked && !kept {
			add(name)
		}
		for _, pred := range ot.LockedRelations {
			if kept {
				if to, _ := nt.RenamedTo(pred); nt.Relations.Has(pred) || nt.Relations.Has(to) {
					continue
				}
			}
			add(name + "." + pred)
		}
	}
	return blocked, all
}

// rawLocks reads the locks from a current schema that does not resolve, so a
// typo in a lock — or any unrelated schema error — cannot switch every lock
// off. It reads every layer file leniently, joining on the top-level keys as
// resolve does: the types are ontology.entities' names, then any name policy
// alone mentions; a lock is any `locked` other than false or null (a
// malformed lock still holds), and locked_relations is a list of names or a
// single one. A file that does not parse at all and mentions `locked` is
// locks_unreadable: what it locks cannot be known.
func rawLocks(root string) (*schema.ResolvedSchema, error) {
	types := schema.NewOrdered[*schema.ResolvedType]()
	declare := func(name string) *schema.ResolvedType {
		rt, ok := types.Get(name)
		if !ok {
			rt = &schema.ResolvedType{Name: name, Relations: schema.NewOrdered[*schema.ResolvedRelation]()}
			types.Set(name, rt)
		}
		return rt
	}
	var policies []*omap.Map
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		rel := ".khub/" + name
		raw, err := fsio.ReadFile(root, filepath.Join(root, osPath(rel)))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		doc, perr := schema.ParseDoc(rel, string(raw))
		if perr != nil {
			if strings.Contains(string(raw), "locked") {
				return nil, errs.LocksUnreadable(rel, perr.Error())
			}
			continue
		}
		for _, tn := range schema.DeclaredTypes(doc) {
			declare(tn)
		}
		if policy, ok := mapAt(doc, "policy"); ok {
			policies = append(policies, policy)
		}
	}
	for _, policy := range policies {
		for _, tn := range policy.Keys() {
			entry, ok := mapAt(policy, tn)
			if !ok {
				continue
			}
			rt := declare(tn)
			if v, has := entry.Get("locked"); has && v != nil && v != false {
				rt.Locked = true
			}
			v, _ := entry.Get("locked_relations")
			names, _ := v.([]any)
			if s, isStr := v.(string); isStr {
				names = []any{s}
			}
			for _, n := range names {
				if s, isStr := n.(string); isStr && !slices.Contains(rt.LockedRelations, s) {
					rt.LockedRelations = append(rt.LockedRelations, s)
				}
			}
		}
	}
	return &schema.ResolvedSchema{Types: types}, nil
}

// mapAt walks nested mapping keys, reporting false at the first that is
// absent or not a mapping.
func mapAt(m *omap.Map, keys ...string) (*omap.Map, bool) {
	for _, k := range keys {
		v, _ := m.Get(k)
		next, ok := v.(*omap.Map)
		if !ok {
			return nil, false
		}
		m = next
	}
	return m, true
}

// Upgrade brings the workspace at root up to the preset the binary ships:
// the layer files and templates are replaced from the embedded (or recorded
// --preset-source) preset named in .khub/config.yaml, the provenance version
// is restamped, the schema is re-read, and directories and singletons the
// ontology gained are provisioned. Under NoSchema the first two steps are
// skipped and SchemaDrift says what was left behind.
//
// root must be a workspace (the CLI resolves it through FindWorkspace); a
// config.yaml recording no preset is the no_preset refusal.
func upgradeCandidate(root string, opt UpgradeOptions, sourceDir string) (*UpgradeResult, error) {
	prov, err := Provenance(root)
	if err != nil {
		return nil, err
	}
	recorded := configString(prov, "preset")
	if recorded == "" {
		return nil, errs.NoPreset(root)
	}
	versionFrom := configString(prov, "version")

	source := presets.Source(sourceDir)
	// A workspace recorded under a retired name upgrades onto the preset that
	// replaced it, and config.yaml is restamped with the canonical name below.
	preset := presets.Canonical(recorded, source)
	schemaPath, err := presets.Resolve(preset, source)
	var merged *flattened
	if err == nil {
		merged, err = flatten(preset, source, schemaPath)
	}
	// `--no-schema` keeps the workspace's own schema, so a preset that is not
	// on this machine does not stop it. Only the drift report needs the preset.
	presetMissing := ""
	var unknown *errs.Located
	if opt.NoSchema && errors.As(err, &unknown) && unknown.Code == "unknown_preset" {
		presetMissing, err = unknown.Message, nil
	}
	if err != nil {
		return nil, err
	}

	target := pyPath(filepath.ToSlash(root))
	khubDir := pyJoin(target, ".khub")
	config := []ConfigChange{}
	carried := []Carried{}
	dropped := []Dropped{}
	versionTo := versionFrom
	if !opt.NoSchema {
		sameVersion := preset == recorded && versionFrom == merged.Version
		config, carried, dropped, err = replaceConfig(target, khubDir, preset, merged, source, sameVersion)
		if err != nil {
			return nil, err
		}
		if err := restampConfig(pyJoin(khubDir, "config.yaml"), "version", merged.Version); err != nil {
			return nil, err
		}
		if preset != recorded {
			if err := restampConfig(pyJoin(khubDir, "config.yaml"), "preset", preset); err != nil {
				return nil, err
			}
		}
		versionTo = merged.Version
	} else {
		// The workspace keeps its own types. A `status` of a type's own is
		// renamed first, so the ontology resolves, and its language still moves.
		renames, err := renameStatus(target, khubDir)
		if err != nil {
			return nil, err
		}
		config = append(config, renames...)
		renamedOntology := false
		for _, r := range renames {
			renamedOntology = renamedOntology || r.Name == relTo(target, pyJoin(khubDir, presets.OntologyFile))
		}
		change, reported, err := convertOntology(target, khubDir, preset, versionFrom, renamedOntology)
		if err != nil {
			return nil, err
		}
		if reported {
			config = append(config, change)
		}
	}

	// Re-read what is now on disk and provision off the RESOLVED types, exactly
	// as init does — a type the ontology gained gets its directory, a templated
	// singleton the workspace lacks gets its file.
	resolved, err := introspect.LoadSchema(osPath(target))
	if err != nil {
		return nil, err
	}
	var createdSingletons []singleton
	if err := provision(target, resolved, &createdSingletons); err != nil {
		return nil, err
	}
	created := make([]string, 0, len(createdSingletons))
	for _, s := range createdSingletons {
		created = append(created, s.typeName)
	}

	stay := []KeptLocation{}
	if !opt.NoSchema {
		if stay, err = keptLocations(merged, resolved); err != nil {
			return nil, err
		}
	}
	drift := []string{}
	if opt.NoSchema && merged != nil {
		drift = schemaDrift(merged, resolved)
	}
	return &UpgradeResult{
		PresetMissing:     presetMissing,
		Path:              target,
		Preset:            preset,
		VersionFrom:       versionFrom,
		VersionTo:         versionTo,
		Config:            config,
		Carried:           carried,
		Dropped:           dropped,
		LocationsKept:     stay,
		SingletonsCreated: created,
		SchemaDrift:       drift,
	}, nil
}

// replaceConfig puts every shipped file back over the workspace copy: the
// three layer files in write order, then by name the templates a type of the
// result reads. policy.yaml
// and storage.yaml keep the workspace's own locations and per-type keys
// (settleCarried); the
// ontology is replaced whole. Only what changed is reported. An ontology in
// khub's vocabulary that already declares what the preset ships is reported
// as converted and leaves no .bak, since nothing in it was the workspace's
// own. Any other is replaced, with the original as its .bak.
func replaceConfig(target, khubDir, preset string, merged *flattened, source fs.FS, sameVersion bool) ([]ConfigChange, []Carried, []Dropped, error) {
	changes := []ConfigChange{}
	declared := map[string]bool{}
	for _, t := range schema.DeclaredTypes(merged.Ontology) {
		declared[t] = true
	}
	settled, carried, dropped, err := settleCarried(target, khubDir, merged, declared, sameVersion)
	if err != nil {
		return nil, nil, nil, err
	}
	carried = append([]Carried{}, carried...)
	dropped = append([]Dropped{}, dropped...)
	// An ontology still in khub's vocabulary is translated first, to tell a
	// workspace whose schema is the shipped one from one that was edited. The
	// two are compared as resolved schemas, since the shipped file words its
	// sentences by hand. A file with no Ossie form counts as edited, and is
	// replaced.
	shippedSchema := false
	if doc, inKhubVocabulary, cerr := workspaceAsOssie(target, khubDir, preset); inKhubVocabulary && cerr == nil {
		shippedSchema = declareOneSchema(doc, merged.Ontology)
	}
	for _, layer := range merged.layers() {
		doc := layer.Doc
		path := pyJoin(khubDir, layer.File)
		if d, ok := settled[layer.File]; ok {
			doc = d
		}
		incoming, err := layerBytes(preset, merged.Version, doc)
		if err != nil {
			return nil, nil, nil, err
		}
		sameSchema := layer.File == presets.OntologyFile && shippedSchema
		change, reported, err := replaceFile(target, path, incoming, true, sameSchema)
		if err != nil {
			return nil, nil, nil, err
		}
		if sameSchema {
			change.Action = ActionConverted
		}
		if reported {
			changes = append(changes, change)
		}
	}
	if !presets.HasTemplates(preset, source) {
		return changes, carried, dropped, nil
	}
	resolved, err := introspect.LoadSchema(osPath(target))
	if err != nil {
		return nil, nil, nil, err
	}
	tplDir := pyJoin(khubDir, "templates")
	if err := fsio.MkdirAll(osPath(target), osPath(tplDir)); err != nil {
		return nil, nil, nil, err
	}
	for _, tpl := range usableTemplates(preset, source, resolved) {
		payload, err := fs.ReadFile(source, tpl)
		if err != nil {
			return nil, nil, nil, err
		}
		change, reported, err := replaceFile(target, pyJoin(tplDir, pyName(tpl)), string(payload), false, false)
		if err != nil {
			return nil, nil, nil, err
		}
		if reported {
			changes = append(changes, change)
		}
	}
	return changes, carried, dropped, nil
}

// replaceFile is kb's _replace_config for one file. A workspace predating the
// file has nothing to lose, so it is created rather than replaced and collects
// no .bak. A file equal to what khub ships is left alone and unreported. With
// headed set, the layer provenance line is stripped before comparing: a file
// whose only difference is the header — the version bump itself — is replaced
// without a backup, since there is no edit to preserve. The same holds when
// the caller says the file is unedited, as an ontology is when it differs from
// the shipped one in language alone. Anything else is copied to <name>.bak
// first.
func replaceFile(target, path, incoming string, headed, unedited bool) (ConfigChange, bool, error) {
	name := relTo(target, path)
	raw, err := fsio.ReadFile(osPath(target), osPath(path))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return ConfigChange{}, false, err
		}
		if merr := fsio.MkdirAll(osPath(target), osPath(pyParent(path))); merr != nil {
			return ConfigChange{}, false, merr
		}
		if werr := fsio.AtomicWriteIn(osPath(target), osPath(path), []byte(incoming)); werr != nil {
			return ConfigChange{}, false, werr
		}
		return ConfigChange{Name: name, Action: "created"}, true, nil
	}
	current := string(raw)
	if current == incoming {
		return ConfigChange{}, false, nil
	}
	backup := ""
	if !unedited && (!headed || stripHeader(current) != stripHeader(incoming)) {
		backupPath := path + ".bak"
		if werr := fsio.AtomicWriteIn(osPath(target), osPath(backupPath), []byte(current)); werr != nil {
			return ConfigChange{}, false, werr
		}
		backup = relTo(target, backupPath)
	}
	if werr := fsio.AtomicWriteIn(osPath(target), osPath(path), []byte(incoming)); werr != nil {
		return ConfigChange{}, false, werr
	}
	return ConfigChange{Name: name, Action: "replaced", Backup: backup}, true, nil
}

// stripHeader drops the layer provenance line when text opens with one, so
// two layer files compare on their bodies.
func stripHeader(text string) string {
	if !strings.HasPrefix(text, layerHeaderPrefix) {
		return text
	}
	if _, rest, found := strings.Cut(text, "\n"); found {
		return rest
	}
	return ""
}

// relTo renders a slash path under target the way the reports print it —
// ".khub/storage.yaml", never the absolute form. A "." target (the CLI at
// the workspace root, as init's target is) joins away in pyJoin, so path is
// already relative and there is no prefix to strip.
func relTo(target, path string) string {
	if target == "." {
		return path
	}
	return strings.TrimPrefix(strings.TrimPrefix(path, target), "/")
}

// restampConfig writes one scalar into config.yaml — the shipped `version`,
// or the canonical `preset` when the workspace was recorded under a retired
// name — touching only that scalar (the workspace may have edited stale_days,
// and a comment beside it should survive). A change the splicer cannot
// express re-emits the document through the same wide dump init wrote it with.
func restampConfig(configPath, key, value string) error {
	raw, err := fsio.ReadFile(filepath.Dir(filepath.Dir(osPath(configPath))), osPath(configPath))
	if err != nil {
		return err
	}
	v, err := canon.LoadDoc(string(raw))
	if err != nil {
		return err
	}
	cfg, err := asMapOrEmpty(v, "config.yaml")
	if err != nil {
		return err
	}
	if configString(cfg, key) == value {
		return nil
	}
	cfg.Set(key, value)
	out, err := canon.SpliceMapping(raw, cfg)
	if errors.Is(err, canon.ErrNoSplice) {
		text, derr := canon.DumpWide(cfg)
		if derr != nil {
			return derr
		}
		out = []byte(text)
	} else if err != nil {
		return err
	}
	return fsio.AtomicWriteIn(filepath.Dir(filepath.Dir(osPath(configPath))), osPath(configPath), out)
}

// schemaDrift is kb's _schema_drift: the types the shipped ontology declares
// that the workspace's resolved schema does not, in the preset's declaration
// order. Reported, never merged — the copy is the workspace's, and guessing at
// a three-way merge of someone's ontology is a worse failure than telling
// them.
func schemaDrift(merged *flattened, resolved *schema.ResolvedSchema) []string {
	drift := []string{}
	for _, name := range schema.DeclaredTypes(merged.Ontology) {
		if _, declared := resolved.Types.Get(name); !declared {
			drift = append(drift, name)
		}
	}
	return drift
}
