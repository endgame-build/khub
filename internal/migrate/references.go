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
// that stays as written, because what the name stands for there is not certain
// or its text cannot be spliced; Changes is then what the author may want.
type Reference struct {
	Name, Type string
	Rewritten  bool
	Changes    []Change
}

// References lists the saved queries and templates under root that use a former
// name, and writes the ones it can rewrite. A file that does not parse is left
// to the command that reads it.
func References(root string, resolved *schema.ResolvedSchema, write Writer) (queries, templates []Reference, err error) {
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
			ref, edits := queryEdits(resolved, name, def)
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
// query that states no type may mean another type's field, so it is only
// listed. `via` walks every type that has the relation, so it is rewritten only
// when the new name walks the edges the former one did.
func queryEdits(resolved *schema.ResolvedSchema, name string, def *omap.Map) (Reference, *tokenEdits) {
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
	for _, key := range def.Keys() {
		at := []string{name, key}
		v := def.Value(key)
		switch {
		case key == "via":
			old, _ := v.(string)
			still, targets := walks(resolved, old, ""), 0
			for _, t := range all {
				to, former := t.RenamedTo(old)
				if !former || !t.Relations.Has(to) && still {
					continue
				}
				if change(Change{OpMapValue, key, old, to}) {
					edits.value(at, old, to)
					targets++
				}
				edits.uncertain = edits.uncertain || still || targets > 1 || !t.Relations.Has(to) || walks(resolved, to, old)
			}
		case key == "has" || key == "missing":
			old, _ := v.(string)
			for _, t := range types {
				if to, former := t.RenamedTo(old); former && change(Change{OpMapValue, key, old, to}) {
					edits.value(at, old, to)
				}
			}
		case key == "count":
			items, _ := v.([]any)
			for i, item := range items {
				expr, _ := item.(string)
				cut := max(strings.IndexAny(expr, "=!<>"), 0)
				for _, t := range types {
					if to, former := t.RenamedTo(expr[:cut]); former {
						change(Change{OpMapValue, key, expr, to + expr[cut:]})
						edits.uncertain = edits.uncertain || !t.Relations.Has(to)
						edits.value(append(slices.Clone(at), strconv.Itoa(i)), expr, to+expr[cut:])
					}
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
					edits.uncertain = edits.uncertain || both || slices.Contains(QueryOptions, to)
				}
				if to, former := currentValue(t, field, v); former && change(Change{OpMapValue, field, v, to}) {
					edits.value(at, v.(string), to)
				}
			}
		}
	}
	return ref, edits
}

// walks reports whether `via: name` walks an edge of the schema, by a relation or
// a declared inverse, besides the relations that replaced former.
func walks(resolved *schema.ResolvedSchema, name, former string) bool {
	return slices.ContainsFunc(resolved.Types.Keys(), func(n string) bool {
		t, _ := resolved.Types.Get(n)
		return slices.ContainsFunc(t.Relations.Keys(), func(predicate string) bool {
			r, _ := t.Relations.Get(predicate)
			return predicate == name && !slices.Contains(r.RenamedFrom, former) || r.Inverse != nil && *r.Inverse == name
		})
	})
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
