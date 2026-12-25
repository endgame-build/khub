package migrate

// renames.go moves an entity from the names and enum values a schema declares
// as former (`renamed_from`, `renamed_values`) to the current ones. An entity
// whose data has two readings is a conflict, and a conflict stops the run.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// The codes of the conflicts that stop a run.
const (
	CodeRenameConflict = "rename_conflict"
	CodeValueUnmapped  = "value_unmapped"
)

// Renames moves the entities under root to the current names of resolved, and
// makes no other change. It opens only the files that need one. was is the
// schema the entities were written under, nil when it is not known.
func Renames(root string, was, resolved *schema.ResolvedSchema, write Writer) (*Result, error) {
	r, err := newRunner(root, resolved, planner{was: was, only: true}, write)
	if err != nil {
		return nil, err
	}
	return r.res, r.run()
}

// ApplyRenames brings the frontmatter idx has read to the current names of
// resolved, as Renames writes it, and changes no file. An entity with a conflict
// keeps what it holds.
func ApplyRenames(idx *index.Index, was, resolved *schema.ResolvedSchema) {
	pl := planner{was: was, only: true}
	for _, n := range idx.Order {
		rtype, kept := resolved.Types.Get(n.Type)
		if !kept {
			continue
		}
		if p := pl.renames(rtype, idx.Paths[n], idx.Meta[n], idx.Meta[n], nil); len(p.changes) > 0 && len(p.conflicts) == 0 {
			idx.Meta[n] = p.meta
		}
	}
}

// Blocking are the conflicts of a run that stop it.
func Blocking(conflicts []Conflict) []Conflict {
	return slices.DeleteFunc(slices.Clone(conflicts), func(c Conflict) bool { return c.Code == "" })
}

// blocked gives c the code that stops the run when the entity it leaves as
// written still holds a former name or value.
func (pl planner) blocked(c Conflict, rtype *schema.ResolvedType, rel string, scan *omap.Map) Conflict {
	if !pl.renames(rtype, rel, scan, scan, nil).idle() {
		c.Code = CodeRenameConflict
	}
	return c
}

// renames is the plan that applies rtype's declared renames. A stray is no
// entity of the type, so it stays as written.
func (pl planner) renames(rtype *schema.ResolvedType, rel string, meta, scan *omap.Map, prefix []string) *plan {
	p := &plan{meta: renamed(meta, "", "")}
	if scan.Value("type") != rtype.Name {
		return p
	}
	for _, name := range rtype.Attributes.Keys() {
		a, _ := rtype.Attributes.Get(name)
		if len(a.RenamedFrom) > 0 || len(a.ValueRenames()) > 0 {
			p.takeFormer(prefix, rtype, name, a.RenamedFrom, a)
			p.mapValues(rtype, rel, a, pl.allowed(rtype.Name, a))
		}
	}
	for _, name := range rtype.Relations.Keys() {
		r, _ := rtype.Relations.Get(name)
		p.takeFormer(prefix, rtype, name, r.RenamedFrom, nil)
	}
	return p
}

// takeFormer moves the value under each former key to name. A key that holds
// nothing, or what name holds already, goes. Two values that differ are a
// conflict. a is the field, nil for a relation.
func (p *plan) takeFormer(prefix []string, rtype *schema.ResolvedType, name string, former []string, a *schema.ResolvedAttribute) {
	for _, old := range former {
		v, has := p.meta.Get(old)
		if !has {
			continue
		}
		cur, taken := p.meta.Get(name)
		switch {
		case !taken:
			p.rename(prefix, old, name)
		case !evolve.Holds(v, nil) || sameValue(a, v, cur):
			p.meta.Delete(old)
			p.change(OpDeleteKey, old, v, nil)
		case !evolve.Holds(cur, nil):
			p.meta.Set(name, v)
			p.meta.Delete(old)
			p.change(OpRenameKey, old, old, name)
		default:
			p.stop(CodeRenameConflict, name, fmt.Sprintf("holds '%s' (%s) and its former name '%s' (%s)",
				name, showValue(cur), old, showValue(v)))
		}
	}
}

func (p *plan) stop(code, field, reason string) {
	p.conflicts = append(p.conflicts, Conflict{Code: code, Field: field, Reason: reason})
}

// allowed reports which values a, a field of the type name, could hold under
// the old schema. Every value counts when there is no old schema to ask.
func (pl planner) allowed(typeName string, a *schema.ResolvedAttribute) func(value string) bool {
	if pl.was == nil {
		return func(string) bool { return true }
	}
	var enum []string
	if old, had := pl.was.Types.Get(typeName); had {
		for _, name := range append([]string{a.Name}, a.RenamedFrom...) {
			if oa, isAttr := old.Attributes.Get(name); isAttr && oa.EnumHolder() != nil {
				enum = append(enum, oa.EnumHolder().Enum...)
			}
		}
	}
	return func(value string) bool { return slices.Contains(enum, value) }
}

// mapValues replaces each former value of a's enum. A value the old schema
// allowed, the enum does not hold and no rename maps is a conflict, and so is a
// value that places the entity's file. Any other value the enum does not hold
// was invalid before the change, so it stays for validate to report.
func (p *plan) mapValues(rtype *schema.ResolvedType, rel string, a *schema.ResolvedAttribute, allowed func(value string) bool) {
	enum := a.EnumHolder()
	v, _ := p.meta.Get(a.Name)
	if enum == nil || !evolve.Holds(v, nil) {
		return
	}
	single := func(item any) (any, bool) {
		if !values.Present(item) {
			return item, false
		}
		text := values.Str(item)
		if slices.Contains(enum.Enum, text) {
			return item, false
		}
		to, mapped := enum.CurrentValue(text)
		if !mapped {
			if allowed(text) {
				p.stop(CodeValueUnmapped, a.Name, fmt.Sprintf("'%s' is not a value of %s (%s), and no rename maps it",
					text, a.Name, strings.Join(enum.Enum, ", ")))
			}
			return item, false
		}
		p.change(OpMapValue, a.Name, item, to)
		return to, true
	}
	list, isList := v.([]any)
	if !isList || enum == a {
		to, moved := single(v)
		if !moved {
			return
		}
		if t, caps, ok := rtype.MatchTemplate(rel); ok && slices.Contains(t.Fields(), a.Name) {
			p.stop(CodeRenameConflict, a.Name, fmt.Sprintf("'%s' is now '%s', and %s places the file by it (%s); "+
				"write the new value and move the file by hand", values.Str(v), to, a.Name, caps[a.Name]))
			return
		}
		p.meta.Set(a.Name, to)
		return
	}
	out, changed := make([]any, 0, len(list)), false
	for _, item := range list {
		to, moved := single(item)
		changed = changed || moved
		if !moved || !slices.Contains(list, to) && !slices.Contains(out, to) {
			out = append(out, to)
		}
	}
	if changed {
		p.meta.Set(a.Name, out)
	}
}

// sameValue reports whether two values of one element say the same. A scalar
// is a list of one, and a former enum value is its current one.
func sameValue(a *schema.ResolvedAttribute, x, y any) bool {
	current := func(v any) []any {
		out := slices.Clone(values.Items(v))
		if a == nil || a.EnumHolder() == nil {
			return out
		}
		for i, item := range out {
			if to, mapped := a.EnumHolder().CurrentValue(values.Str(item)); mapped {
				out[i] = to
			}
		}
		return out
	}
	return canon.EqualValues(current(x), current(y))
}

// maxShown bounds a value a conflict repeats.
const maxShown = 80

func showValue(v any) string {
	text, err := canon.EncodeCLI(v)
	if err != nil {
		text = values.Str(v)
	}
	if s, isStr := v.(string); isStr {
		text = s
	}
	if r := []rune(text); len(r) > maxShown {
		text = string(r[:maxShown]) + "…"
	}
	return text
}

// RenameUse is a declared rename of a field or a relation, with the number of
// entities that still hold the former name.
type RenameUse struct {
	Kind, Type, From, To string
	Entities             int
}

// ValueUse is a declared rename of an enum value, with the number of entities
// that still hold the former value.
type ValueUse struct {
	Type, Field, From, To string
	Entities              int
}

// Uses counts what the entities of idx still hold under a former name, in the
// schema's order. A rename nothing needs is left out. idx is without strays.
func Uses(resolved *schema.ResolvedSchema, idx *index.Index) ([]RenameUse, []ValueUse) {
	byType := map[string][]index.Node{}
	for _, n := range idx.Order {
		byType[n.Type] = append(byType[n.Type], n)
	}
	names, vals := []RenameUse{}, []ValueUse{}
	for _, typeName := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(typeName)
		holding := func(holds func(meta *omap.Map) bool) int {
			n := 0
			for _, node := range byType[typeName] {
				if holds(idx.Meta[node]) {
					n++
				}
			}
			return n
		}
		former := func(kind, name string, was []string) {
			for _, old := range was {
				if n := holding(func(meta *omap.Map) bool { _, has := meta.Get(old); return has }); n > 0 {
					names = append(names, RenameUse{kind, typeName, old, name, n})
				}
			}
		}
		for _, name := range rtype.Attributes.Keys() {
			a, _ := rtype.Attributes.Get(name)
			former(evolve.KindField, name, a.RenamedFrom)
			for _, r := range a.ValueRenames() {
				n := holding(func(meta *omap.Map) bool { return HoldsValue(rtype, name, meta, []string{r.Old}) })
				if n > 0 {
					vals = append(vals, ValueUse{typeName, name, r.Old, r.New, n})
				}
			}
		}
		for _, name := range rtype.Relations.Keys() {
			r, _ := rtype.Relations.Get(name)
			former(evolve.KindRelation, name, r.RenamedFrom)
		}
	}
	return names, vals
}

// HoldsValue reports whether meta holds one of olds in the field name, or
// under a former name of it.
func HoldsValue(rtype *schema.ResolvedType, name string, meta *omap.Map, olds []string) bool {
	return slices.ContainsFunc(append([]string{name}, rtype.FormerNames(name)...), func(key string) bool {
		return slices.ContainsFunc(values.Items(meta.Value(key)), func(item any) bool {
			return values.Present(item) && slices.Contains(olds, values.Str(item))
		})
	})
}
