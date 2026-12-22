package workspace

import (
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/values"
)

// ActionRenamed is the ConfigChange action for a file in which upgrade
// renamed a type's own `status` to StatusRename.
const ActionRenamed = "renamed"

// StatusRename is the name a type's own `status` attribute takes when upgrade
// keeps the workspace's ontology. The base `status` holds the OKF lifecycle
// only (§5.4); the migration then moves each value the base enum lacks into
// the renamed field, whose enum holds it.
const StatusRename = "state"

// statusWord finds `status` as a word in a verbalization. A hyphen or an
// underscore joins it into another word (`status-code`), which is not it.
var statusWord = regexp.MustCompile(`(^|[^\w-])status($|[^\w-])`)

// renameStatus renames every `status` the resolver refuses as a type's own
// (errs.IsStatusRedeclared) to StatusRename and reports each file it changed,
// the renamed types in Types. It asks the resolver which type to rename, so
// the rule keys on the attribute's facets and never on a type name. The
// rename follows the attribute wherever the workspace names it: the ontology
// in either vocabulary, a storage path template or by-value id prefix, and a
// lens `when` in the type's template that reads a value the base status
// lacks. Each edit rewrites only the tokens it renames (canon.EditTokens), so
// every other byte stays. Each changed file's original is its .bak, which
// replaces an earlier .bak as every upgrade backup does. A type that already
// declares StatusRename, or a lens `when` that mixes lifecycle values with
// the type's own, is refused: the name or the reading is the author's call.
func renameStatus(target, khubDir string) ([]ConfigChange, error) {
	originals := map[string][]byte{}
	var files []string // in the order first changed
	types := map[string][]string{}
	for {
		_, rerr := introspect.LoadSchemaAnyVocabulary(osPath(target))
		if !errs.IsStatusRedeclared(rerr) {
			break
		}
		var refused *errs.Located
		errors.As(rerr, &refused)
		tn := refused.Type
		plan, err := planStatusRename(target, khubDir, tn)
		if err != nil {
			return nil, err
		}
		if plan == nil {
			return nil, rerr // the ontology does not spell the type as the resolver read it
		}
		for _, f := range plan {
			if _, seen := originals[f.path]; !seen {
				originals[f.path] = f.before
				files = append(files, f.path)
			}
			if err := fsio.AtomicWriteIn(osPath(target), osPath(f.path), []byte(f.after)); err != nil {
				return nil, err
			}
			types[f.path] = append(types[f.path], tn)
		}
	}
	changes := []ConfigChange{}
	for _, p := range files {
		backup := p + ".bak"
		if err := fsio.AtomicWriteIn(osPath(target), osPath(backup), originals[p]); err != nil {
			return nil, err
		}
		changes = append(changes, ConfigChange{
			Name: relTo(target, p), Action: ActionRenamed, Backup: relTo(target, backup), Types: types[p],
		})
	}
	return changes, nil
}

// fileEdit is one file a rename rewrites: its bytes before and after.
type fileEdit struct {
	path   string
	before []byte
	after  string
}

// planStatusRename plans the rename of type tn's `status` across the three
// layer files and tn's template. nil means the ontology declares no such
// attribute.
func planStatusRename(target, khubDir, tn string) ([]fileEdit, error) {
	var out []fileEdit
	edit := func(path string, plan func(doc *omap.Map) ([]canon.TokenEdit, error)) error {
		raw, err := fsio.ReadFile(osPath(target), osPath(path))
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		doc, nonMap, err := canon.LoadDocMap(string(raw), canon.Mode12)
		if err != nil || nonMap != nil || doc == nil {
			return nil // the resolver reports a layer that does not parse
		}
		edits, err := plan(doc)
		if err != nil || len(edits) == 0 {
			return err
		}
		text, err := canon.EditTokens(string(raw), edits)
		if err != nil {
			return errs.StatusRenameRefused(tn, relTo(target, path))
		}
		out = append(out, fileEdit{path, raw, text})
		return nil
	}

	stem, declared := tn, false
	for _, file := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		err := edit(pyJoin(khubDir, file), func(doc *omap.Map) ([]canon.TokenEdit, error) {
			stem = templateStem(doc, tn, stem)
			var edits []canon.TokenEdit
			if file == presets.OntologyFile {
				own, err := ontologyEdits(doc, tn)
				if err != nil || len(own) == 0 {
					return nil, err
				}
				declared, edits = true, own
			}
			// `storage:` merges on its top-level key, so any layer may hold it.
			return append(edits, storageEdits(doc, tn)...), nil
		})
		if err != nil || !declared {
			return nil, err
		}
	}
	if err := edit(pyJoin(khubDir, "templates", stem+".yaml"), func(doc *omap.Map) ([]canon.TokenEdit, error) {
		return templateEdits(doc, tn, ".khub/templates/"+stem+".yaml")
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// rename is the token edit that renames the last `status` in a scalar whose
// value is value.
func rename(path []string, key bool, value string) canon.TokenEdit {
	return canon.TokenEdit{Path: path, Key: key, Old: "status", New: StatusRename,
		Want: lastReplaced(value, "status", StatusRename)}
}

// ontologyEdits renames tn's `status` in an ontology document, khub's
// vocabulary or Ossie. A type that already declares StatusRename is refused.
func ontologyEdits(doc *omap.Map, tn string) ([]canon.TokenEdit, error) {
	switch ontology := doc.Value("ontology").(type) {
	case *omap.Map:
		attrs, found := mapAt(ontology, "entities", tn, "attributes")
		if !found {
			return nil, nil
		}
		if _, has := attrs.Get("status"); !has {
			return nil, nil
		}
		if _, has := attrs.Get(StatusRename); has {
			return nil, errs.StatusStateTaken(tn)
		}
		return []canon.TokenEdit{rename([]string{"ontology", "entities", tn, "attributes", "status"}, true, "status")}, nil
	case []any:
		for ci, item := range ontology {
			m, isMap := item.(*omap.Map)
			if !isMap || m.Value("type") != "EntityType" || m.Value("concept") != tn {
				continue
			}
			return conceptEdits(m, tn, []string{"ontology", strconv.Itoa(ci)})
		}
	}
	return nil, nil
}

// conceptEdits renames the `status` relationship of the Ossie concept m at
// path, and every place the concept names it: a presence rule (its subject
// spelled as written), the khub `optional` annotation, and a verbalization
// that names status once, as a word.
func conceptEdits(m *omap.Map, tn string, path []string) ([]canon.TokenEdit, error) {
	at := func(rest ...string) []string { return append(append([]string{}, path...), rest...) }
	rels, _ := m.Value("relationships").([]any)
	ri := -1
	for i, r := range rels {
		switch asMap(r).Value("name") {
		case StatusRename:
			return nil, errs.StatusStateTaken(tn)
		case "status":
			ri = i
		}
	}
	if ri < 0 {
		return nil, nil
	}
	rel := strconv.Itoa(ri)
	edits := []canon.TokenEdit{rename(at("relationships", rel, "name"), false, "status")}
	if verbs, isList := asMap(rels[ri]).Value("verbalizes").([]any); isList {
		for i, v := range verbs {
			if s, isStr := v.(string); isStr && strings.Count(s, "status") == 1 && statusWord.MatchString(s) {
				edits = append(edits, rename(at("relationships", rel, "verbalizes", strconv.Itoa(i)), false, s))
			}
		}
	}
	if rules, isList := m.Value("requires").([]any); isList {
		for i, v := range rules {
			s, isStr := v.(string)
			// The member is a presence rule's last segment, matched in any
			// case when unquoted, so its own text is what changes and the
			// subject keeps its spelling.
			if cl := ossie.Classify(s); isStr && cl.Kind == ossie.Presence && cl.Subject.Is(tn) && cl.Member.Is("status") {
				edits = append(edits, canon.TokenEdit{Path: at("requires", strconv.Itoa(i)),
					Old: cl.Member.Text, New: StatusRename, Want: lastReplaced(s, cl.Member.Text, StatusRename)})
			}
		}
	}
	if khub, found := mapAt(m, "annotations", "khub"); found {
		if opt, isList := khub.Value("optional").([]any); isList {
			for i, v := range opt {
				if v == "status" {
					edits = append(edits, rename(at("annotations", "khub", "optional", strconv.Itoa(i)), false, "status"))
				}
			}
		}
	}
	return edits, nil
}

// storageEdits renames `{status}` in tn's storage path templates and a
// by-value id prefix keyed on status.
func storageEdits(doc *omap.Map, tn string) []canon.TokenEdit {
	entry, found := mapAt(doc, "storage", tn)
	if !found {
		return nil
	}
	var edits []canon.TokenEdit
	placeholder := func(path []string, s string) {
		for range strings.Count(s, "{status}") {
			edits = append(edits, canon.TokenEdit{Path: path, Old: "{status}", New: "{" + StatusRename + "}",
				Want: strings.ReplaceAll(s, "{status}", "{"+StatusRename+"}")})
		}
	}
	switch p := entry.Value("path").(type) {
	case string:
		placeholder([]string{"storage", tn, "path"}, p)
	case []any:
		for i, v := range p {
			if s, isStr := v.(string); isStr {
				placeholder([]string{"storage", tn, "path", strconv.Itoa(i)}, s)
			}
		}
	}
	if prefix, found := mapAt(entry, "id_prefix"); found && prefix.Value("by") == "status" {
		edits = append(edits, rename([]string{"storage", tn, "id_prefix", "by"}, false, "status"))
	}
	return edits
}

// templateEdits renames `status` in each lens `when` of tn's template that
// reads only values the base status lacks: those values now live in
// StatusRename. A `when` on lifecycle values reads the base status and stays.
// One that mixes the two is refused.
func templateEdits(doc *omap.Map, tn, name string) ([]canon.TokenEdit, error) {
	lenses, _ := doc.Value("lenses").([]any)
	var edits []canon.TokenEdit
	for i, l := range lenses {
		when, found := mapAt(asMap(l), "when")
		if !found {
			continue
		}
		v, has := when.Get("status")
		if !has {
			continue
		}
		wanted, isList := v.([]any)
		if !isList {
			wanted = []any{v}
		}
		lifecycle := 0
		for _, w := range wanted {
			if s, isStr := w.(string); isStr && values.IsLifecycle(s) {
				lifecycle++
			}
		}
		switch lifecycle {
		case len(wanted):
		case 0:
			if _, taken := when.Get(StatusRename); taken {
				return nil, errs.StatusStateTaken(tn)
			}
			edits = append(edits, rename([]string{"lenses", strconv.Itoa(i), "when", "status"}, true, "status"))
		default:
			return nil, errs.StatusRenameRefused(tn, name)
		}
	}
	return edits, nil
}

// templateStem is tn's template name: storage's `template:` when doc sets
// one, else stem.
func templateStem(doc *omap.Map, tn, stem string) string {
	if entry, found := mapAt(doc, "storage", tn); found {
		if s, isStr := entry.Value("template").(string); isStr && s != "" {
			return s
		}
	}
	return stem
}

// asMap is v as a mapping, an empty one when it is none.
func asMap(v any) *omap.Map {
	if m, isMap := v.(*omap.Map); isMap {
		return m
	}
	return omap.New()
}

// lastReplaced replaces the last occurrence of old in s, as EditTokens does in
// the token's source.
func lastReplaced(s, old, new string) string {
	i := strings.LastIndex(s, old)
	if i < 0 {
		return s
	}
	return s[:i] + new + s[i+len(old):]
}
