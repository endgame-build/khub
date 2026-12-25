package migrate

// references.go rewrites what names a field, a relation or an enum value
// outside the entities: saved queries and the `when` of a template's lenses.
// Only the tokens that change are written.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
)

// QueriesFile is the store of saved queries (package savedquery), by
// workspace-relative path.
const QueriesFile = ".khub/queries.yaml"

// QueryOptions are the keys of a saved query that are no field filter, in the
// order a save writes them.
var QueryOptions = []string{
	"type", "tag", "has", "missing", "under", "via", "count", "in-count", "out-count",
	"orphan", "stale", "draft", "active", "trust", "limit",
}

// Reference is one saved query or template that uses a former name or value.
// Name is the query's name or the template's workspace-relative path, and Type
// the type it is about, "" when a query states none. Rewritten is false for one
// that stays as written, because the current name may give another answer there
// or its text cannot be spliced; Changes is then what the author may want.
type Reference struct {
	Name, Type string
	Rewritten  bool
	Changes    []Change
}

// References lists the saved queries and templates under root that use a former
// name, and writes the ones it can rewrite. A file that does not parse is left
// to the command that reads it. was is the schema they were written under, nil
// when it is not known.
func References(root string, was, resolved *schema.ResolvedSchema, write Writer) (queries, templates []Reference, err error) {
	queries, templates = []Reference{}, []Reference{}
	if !renamesAnything(resolved) {
		return queries, templates, nil
	}
	err = rewriteFile(root, QueriesFile, write, func(text string, doc *omap.Map) string {
		for _, name := range doc.Keys() {
			def, isMap := doc.Value(name).(*omap.Map)
			if !isMap {
				continue
			}
			ref, edits := queryEdits(was, resolved, name, def)
			if len(ref.Changes) == 0 {
				continue
			}
			text, ref.Rewritten = edits.apply(text)
			queries = append(queries, ref)
		}
		return text
	})
	if err != nil {
		return nil, nil, err
	}
	stems, owners := []string{}, map[string][]*schema.ResolvedType{}
	for _, name := range resolved.Types.Keys() {
		t, _ := resolved.Types.Get(name)
		stem := t.TemplateName()
		if !t.ReadsTemplate() || stem == "" {
			continue
		}
		if len(owners[stem]) == 0 {
			stems = append(stems, stem)
		}
		owners[stem] = append(owners[stem], t)
	}
	for _, stem := range stems {
		rel := template.TemplatesDir + "/" + stem + ".yaml"
		err := rewriteFile(root, rel, write, func(text string, doc *omap.Map) string {
			ref, edits := lensEdits(owners[stem], doc)
			if len(ref.Changes) == 0 {
				return text
			}
			ref.Name = rel
			text, ref.Rewritten = edits.apply(text)
			templates = append(templates, ref)
			return text
		})
		if err != nil {
			return nil, nil, err
		}
	}
	return queries, templates, nil
}

func renamesAnything(resolved *schema.ResolvedSchema) bool {
	return slices.ContainsFunc(resolved.Types.Keys(), func(name string) bool {
		t, _ := resolved.Types.Get(name)
		return slices.ContainsFunc(t.Attributes.Keys(), func(k string) bool {
			a, _ := t.Attributes.Get(k)
			return len(a.RenamedFrom) > 0 || len(a.ValueRenames()) > 0
		}) || slices.ContainsFunc(t.Relations.Keys(), func(k string) bool {
			r, _ := t.Relations.Get(k)
			return len(r.RenamedFrom) > 0
		})
	})
}

func rewriteFile(root, rel string, write Writer, edit func(text string, doc *omap.Map) string) error {
	path := filepath.Join(root, filepath.FromSlash(rel))
	text, err := canon.ReadTextIn(root, path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	doc, nonMap, err := canon.LoadDocMap(text)
	if err != nil || nonMap != nil || doc == nil {
		return nil
	}
	if out := edit(text, doc); out != text {
		return write(root, path, []byte(out))
	}
	return nil
}

// tokenEdits are the edits of one reference. uncertain says that one of them
// may not be what the author means, so none is made. Values come before keys,
// because a value is found under the key as written.
type tokenEdits struct {
	values, keys []canon.TokenEdit
	uncertain    bool
}

func (e *tokenEdits) key(path []string, old, new string) {
	e.keys = append(e.keys, canon.TokenEdit{Path: path, Key: true, Old: old, New: new, Want: new})
}

func (e *tokenEdits) value(path []string, old, new string) {
	e.values = append(e.values, canon.TokenEdit{Path: path, Old: old, New: new, Want: new})
}

func (e *tokenEdits) apply(text string) (string, bool) {
	if e.uncertain {
		return text, false
	}
	out, err := canon.EditTokens(text, e.values)
	if err == nil {
		out, err = canon.EditTokens(out, e.keys)
	}
	if err != nil {
		return text, false
	}
	return out, true
}

// queryEdits are the edits that bring one saved query to the current names. A
// query is only listed when it states no type, because the name may be another
// type's, when it uses `count` or `via`, which walk relations of every type, and
// when the current name or value answers for more than the former one did.
func queryEdits(was, resolved *schema.ResolvedSchema, name string, def *omap.Map) (Reference, *tokenEdits) {
	ref, edits := Reference{Name: name}, &tokenEdits{}
	var all []*schema.ResolvedType
	for _, n := range resolved.Types.Keys() {
		t, _ := resolved.Types.Get(n)
		all = append(all, t)
	}
	types := all
	stated, _ := def.Value("type").(string)
	if t, declared := resolved.Types.Get(stated); declared {
		ref.Type, types = stated, []*schema.ResolvedType{t}
	} else {
		edits.uncertain = true
	}
	change := func(c Change) bool {
		seen := slices.Contains(ref.Changes, c)
		if !seen {
			ref.Changes = append(ref.Changes, c)
		}
		return !seen
	}
	listed := func(key, written, name string, among []*schema.ResolvedType) {
		for _, t := range among {
			if to, former := t.RenamedTo(name); former {
				change(Change{OpMapValue, key, written, to + written[len(name):]})
				edits.uncertain = true
			}
		}
	}
	for _, key := range def.Keys() {
		at := []string{name, key}
		v := def.Value(key)
		switch {
		case key == "via":
			old, _ := v.(string)
			listed(key, old, old, all)
		case key == "count":
			items, _ := v.([]any)
			for _, item := range items {
				expr, _ := item.(string)
				listed(key, expr, expr[:max(strings.IndexAny(expr, "=!<>"), 0)], types)
			}
		case key == "has" || key == "missing":
			old, _ := v.(string)
			for _, t := range types {
				if to, former := t.RenamedTo(old); former && change(Change{OpMapValue, key, old, to}) {
					edits.value(at, old, to)
					edits.uncertain = edits.uncertain || mergedName(was, t, old, to)
				}
			}
		case !slices.Contains(QueryOptions, key):
			for _, t := range types {
				field := key
				if to, former := t.RenamedTo(key); former {
					field = to
					if change(Change{OpRenameKey, key, key, to}) {
						edits.key(at, key, to)
					}
					_, both := def.Get(to)
					// A key named like an option is the option, never a field.
					edits.uncertain = edits.uncertain || both || slices.Contains(QueryOptions, to) || mergedName(was, t, key, to)
				}
				if to, former := currentValue(t, field, v); former && change(Change{OpMapValue, field, v, to}) {
					edits.value(at, v.(string), to)
					edits.uncertain = edits.uncertain || mergedValue(was, t, field, v.(string), to)
				}
			}
		}
	}
	return ref, edits
}

// mergedName reports whether to, the current name of t's former name old,
// answers for more than old did: was had the name to already, or t replaced
// several of its names by it.
func mergedName(was *schema.ResolvedSchema, t *schema.ResolvedType, old, to string) bool {
	former := t.FormerNames(to)
	ot := typeIn(was, t.Name)
	if ot == nil || slices.Contains(ot.FormerNames(to), old) {
		return len(former) > 1 // was cannot say which of them it held
	}
	return merged(former, to, ot.Declares)
}

// mergedValue is mergedName for a value of t's field.
func mergedValue(was *schema.ResolvedSchema, t *schema.ResolvedType, field, old, to string) bool {
	a, _ := t.Attributes.Get(field)
	var former []string
	for _, r := range a.ValueRenames() {
		if r.New == to {
			former = append(former, r.Old)
		}
	}
	enum := oldEnum(was, t.Name, a)
	if enum == nil || slices.ContainsFunc(enum.RenamedValues, func(r schema.ValueRename) bool { return r.Old == old && r.New == to }) {
		return len(former) > 1
	}
	return merged(former, to, func(value string) bool { return slices.Contains(enum.Enum, value) })
}

func merged(former []string, to string, held func(string) bool) bool {
	n := 0
	for _, name := range former {
		if held(name) {
			n++
		}
	}
	return held(to) || n > 1
}

// currentValue is what a former value of t's field became.
func currentValue(t *schema.ResolvedType, field string, v any) (string, bool) {
	a, isAttr := t.Attributes.Get(field)
	s, isStr := v.(string)
	if !isAttr || !isStr || a.EnumHolder() == nil {
		return "", false
	}
	return a.EnumHolder().CurrentValue(s)
}

// lensEdits are the edits that bring the lenses of a template to the current
// names of the types that share it. Types that disagree leave it as written.
func lensEdits(owners []*schema.ResolvedType, doc *omap.Map) (Reference, *tokenEdits) {
	ref, edits := Reference{Type: owners[0].Name}, &tokenEdits{}
	// agreed is the current spelling of was, as the first type that renames it
	// has it.
	agreed := func(was string, current func(*schema.ResolvedType) (string, bool)) (string, bool) {
		out, renamed := was, false
		for _, t := range owners {
			if to, former := current(t); former && !renamed {
				out, renamed = to, true
			}
		}
		for _, t := range owners {
			to, former := current(t)
			edits.uncertain = edits.uncertain || renamed && (!former || to != out)
		}
		return out, renamed
	}
	lenses, _ := doc.Value("lenses").([]any)
	for i, l := range lenses {
		lens, _ := l.(*omap.Map)
		if lens == nil {
			continue
		}
		when, _ := lens.Value("when").(*omap.Map)
		if when == nil {
			continue
		}
		for _, key := range when.Keys() {
			at := []string{"lenses", strconv.Itoa(i), "when", key}
			field, renamed := agreed(key, func(t *schema.ResolvedType) (string, bool) { return t.RenamedTo(key) })
			if renamed {
				ref.Changes = append(ref.Changes, Change{OpRenameKey, key, key, field})
				edits.key(at, key, field)
				_, both := when.Get(field)
				edits.uncertain = edits.uncertain || both
			}
			value := func(path []string, v any) {
				was, isStr := v.(string)
				if !isStr {
					return
				}
				to, renamed := agreed(was, func(t *schema.ResolvedType) (string, bool) { return currentValue(t, field, v) })
				if renamed {
					ref.Changes = append(ref.Changes, Change{OpMapValue, field, was, to})
					edits.value(path, was, to)
				}
			}
			if list, isList := when.Value(key).([]any); isList {
				for j, v := range list {
					value(append(slices.Clone(at), strconv.Itoa(j)), v)
				}
			} else {
				value(at, when.Value(key))
			}
		}
	}
	return ref, edits
}
