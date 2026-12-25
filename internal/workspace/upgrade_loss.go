package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// compareSchemas holds the schema the workspace had against next, the one the
// upgrade gives it. It fills RemovedTypes, SchemaChanges, Losses
// and DroppedValues, and refuses while a loss is not accepted by name. The candidate's entities are
// counted, already migrated.
//
// old is nil when the schema did not resolve, for oldErr. What its ontology and
// storage declare is then compared alone. When that does not resolve either,
// nobody can say what the upgrade hides, so it refuses unless opt accepts
// errs.UnreadableSchema or keeps the schema. NotCompared then says why there
// is no answer.
func compareSchemas(candidate, root string, old *schema.ResolvedSchema, oldErr error, next *schema.ResolvedSchema, opt UpgradeOptions, result *UpgradeResult) error {
	result.RemovedTypes = []string{}
	result.SchemaChanges = []introspect.Change{}
	result.Losses = []errs.Loss{}
	result.DroppedValues = []migrate.DroppedValue{}
	partial := old == nil
	var statuses map[string][]string
	if partial {
		// Without its storage every type would be read in its default place. That
		// is where the entities are only when the new schema places none either.
		raw, err := fsio.ReadFile(candidate, filepath.Join(candidate, ".khub", presets.StorageFile))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		own, cause, err := declaredSchema(root, declaresStorage(presets.StorageFile, string(raw)), oldErr)
		if err != nil {
			return err
		}
		if own == nil {
			reason, _, _ := strings.Cut(cause.Error(), "\n")
			if !opt.NoSchema && !slices.Contains(opt.AcceptLoss, errs.UnreadableSchema) {
				interrupted := ""
				if left := Leftovers(root); len(left) > 0 {
					interrupted = left[len(left)-1].Report()
				}
				return errs.UpgradeLossUnknown(reason, interrupted)
			}
			result.NotCompared = reason
			return nil
		}
		old, statuses = own.schema, own.statuses
		old.Ignore = next.Ignore
	}
	for _, name := range old.Types.Keys() {
		if !next.Types.Has(name) {
			result.RemovedTypes = append(result.RemovedTypes, name)
		}
	}
	changes, err := CompareSchemas(old, next)
	if err != nil {
		return err
	}
	for _, c := range changes {
		// A removed type is in RemovedTypes. Without the policy a changed value
		// may be the policy's, so only a removal and a declared rename are certain.
		if (c.Op == "removed" && len(c.Path) > 2) || c.Op == introspect.OpRenamed || (c.Op == "changed" && !partial) {
			result.SchemaChanges = append(result.SchemaChanges, c)
		}
	}
	losses, err := evolve.Losses(candidate, root, old, next)
	if err != nil {
		return err
	}
	if len(statuses) > 0 && !opt.NoSchema {
		unplaced, err := statusLosses(candidate, statuses, next)
		if err != nil {
			return err
		}
		losses = append(losses, unplaced...)
	}
	if slices.ContainsFunc(losses, func(l errs.Loss) bool { return !slices.Contains(opt.AcceptLoss, l.ID()) }) {
		return errs.UpgradeDataLoss(losses)
	}
	is, err := index.Build(candidate, next)
	if err != nil {
		return err
	}
	unseen, err := evolve.Unseen(candidate, old, is)
	if err != nil {
		return err
	}
	accepted, stops := AcceptUnseen(opt.AcceptLoss, unseen)
	if len(stops) > 0 {
		return errs.UpgradeUnseen(stops)
	}
	losses = append(losses, accepted...)
	result.Losses = append(result.Losses, losses...)
	result.DroppedValues, result.Unjudged = migrate.Unlisted(old, next, index.Filter(is, index.StrayNodes(is)))
	result.Unmatched = UnmatchedLosses(opt.AcceptLoss, losses)
	return nil
}

// schemaFirst is err with the repair its advice needs, when err names commands
// that keep a schema which does not resolve. oldErr is why it does not. A type's
// own `status` is no reason, because those commands rename it.
func schemaFirst(root string, err, oldErr error) error {
	var refused *errs.Located
	if oldErr == nil || errs.IsStatusRedeclared(oldErr) || !errors.As(err, &refused) ||
		refused.Code != "location_conflict" && refused.Code != "upgrade_data_loss" {
		return err
	}
	own, _, readErr := declaredSchema(root, false, oldErr)
	if readErr != nil {
		return err
	}
	part := "schema"
	if own != nil {
		part = "policy"
	}
	reason, _, _ := strings.Cut(oldErr.Error(), "\n")
	return errs.SchemaFirst(refused, part, reason)
}

// UnmatchedLosses lists the accepted names that name none of losses, each once.
func UnmatchedLosses(accepted []string, losses []errs.Loss) []string {
	var out []string
	for _, name := range accepted {
		if !slices.Contains(out, name) && !slices.ContainsFunc(losses, func(l errs.Loss) bool { return l.ID() == name }) {
			out = append(out, name)
		}
	}
	return out
}

// AcceptUnseen splits the entities a new schema no longer reads by the types
// given up in accepted: one loss for each such type, and the entities of every
// other.
func AcceptUnseen(accepted []string, unseen []errs.Unseen) (losses []errs.Loss, stops []errs.Unseen) {
	for _, u := range unseen {
		if !slices.Contains(accepted, u.Type) {
			stops = append(stops, u)
			continue
		}
		i := slices.IndexFunc(losses, func(l errs.Loss) bool { return l.Type == u.Type })
		if i < 0 {
			i = len(losses)
			losses = append(losses, errs.Loss{Kind: evolve.KindType, Type: u.Type})
		}
		losses[i].Entities++
	}
	return losses, stops
}

// statusLosses counts the values of a type's own `status` that the entity
// migration has no place for. statuses holds the enum of each such type, nil for
// one that took any value. A value the type never accepted is no loss, and a
// lifecycle value still means what it says.
func statusLosses(candidate string, statuses map[string][]string, next *schema.ResolvedSchema) ([]errs.Loss, error) {
	idx, err := index.Build(candidate, next)
	if err != nil {
		return nil, err
	}
	idx = index.Filter(idx, index.StrayNodes(idx))
	counts := map[string]int{}
	for _, n := range idx.Order {
		enum, own := statuses[n.Type]
		value, _ := idx.Meta[n].Get("status")
		if !own || !values.Present(value) {
			continue
		}
		if s, isStr := value.(string); isStr {
			rt, _ := next.Types.Get(n.Type)
			homes, to := migrate.LegacyStatus(rt, s)
			if values.IsLifecycle(s) || len(homes) > 0 || to != "" || enum != nil && !slices.Contains(enum, s) {
				continue
			}
		}
		counts[n.Type]++
	}
	var out []errs.Loss
	for _, name := range next.Types.Keys() {
		if counts[name] > 0 {
			out = append(out, errs.Loss{Kind: evolve.KindField, Type: name, Name: "status", Entities: counts[name]})
		}
	}
	return out, nil
}

// declarations is what a schema that does not resolve still declares. statuses
// holds the enum of each type that declares a `status` of its own.
type declarations struct {
	schema   *schema.ResolvedSchema
	statuses map[string][]string
}

// declaredSchema resolves what a schema that does not resolve still declares:
// its ontology and storage without the policy, which declares no type, field
// or relation. Any layer file may hold any of the three blocks. A type's own
// `status` (errs.IsStatusRedeclared) is renamed first, as upgrade renames it,
// and the renamed field is left out, because no entity holds it yet and the
// entity migration places its values. placed says that a schema without a
// storage block does not count. The answer is nil when nothing helps, and
// unread says why; oldErr is why the whole schema did not resolve.
func declaredSchema(root string, placed bool, oldErr error) (own *declarations, unread, err error) {
	dir, err := os.MkdirTemp("", "khub-schema-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, ".khub"), 0o777); err != nil {
		return nil, nil, err
	}
	places := false
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		rel := filepath.Join(".khub", name)
		raw, err := fsio.ReadFile(root, filepath.Join(root, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, oldErr, nil
		}
		text, err := withoutPolicy(rel, string(raw))
		if err != nil {
			return nil, oldErr, nil
		}
		if text == "" {
			continue
		}
		places = places || declaresStorage(rel, text)
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o666); err != nil {
			return nil, nil, err
		}
	}
	target := pyPath(filepath.ToSlash(dir))
	renames, err := renameStatus(target, pyJoin(target, ".khub"))
	if err != nil {
		return nil, oldErr, nil
	}
	resolved, err := introspect.LoadSchemaAnyVocabulary(dir)
	if err != nil {
		return nil, oldErr, nil
	}
	if placed && !places {
		return nil, errors.New("no file in .khub/ holds the `storage` block that says where the entities are"), nil
	}
	statuses := map[string][]string{}
	for _, r := range renames {
		if r.Name != ".khub/"+presets.OntologyFile {
			continue
		}
		for _, name := range r.Types {
			t, _ := resolved.Types.Get(name)
			kept := schema.NewOrdered[*schema.ResolvedAttribute]()
			for _, k := range t.Attributes.Keys() {
				a, _ := t.Attributes.Get(k)
				if k == StatusRename {
					statuses[name] = a.Enum
				} else {
					kept.Set(k, a)
				}
			}
			t.Attributes = kept
		}
	}
	return &declarations{resolved, statuses}, nil, nil
}

// declaresStorage reports whether a layer file places at least one type.
func declaresStorage(rel, text string) bool {
	doc, err := schema.ParseDoc(rel, text)
	if err != nil {
		return false
	}
	storage, has := mapAt(doc, "storage")
	return has && storage.Len() > 0
}

// withoutPolicy is a layer file's text without its policy block, and "" when
// nothing else is in it. A file with no such block keeps its bytes. A
// policy.yaml that does not parse holds nothing else unless it names another
// block, or holds a backslash, which can spell a name in escapes.
func withoutPolicy(rel, text string) (string, error) {
	doc, err := schema.ParseDoc(rel, text)
	if err != nil {
		if filepath.Base(rel) == presets.PolicyFile && !strings.Contains(text, "storage") && !strings.Contains(text, "ontology") && !strings.Contains(text, `\`) {
			return "", nil
		}
		return "", err
	}
	if _, has := doc.Get("policy"); !has {
		return text, nil
	}
	doc.Delete("policy")
	if doc.Len() == 0 {
		return "", nil
	}
	return canon.DumpWide(doc)
}
