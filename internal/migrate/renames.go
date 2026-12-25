package migrate

// renames.go moves an entity from the names and enum values a schema declares
// as former (`renamed_from`, `renamed_values`) to the current ones. An entity
// whose data has two readings is a conflict, and a conflict stops the run.

import (
	"fmt"
	"slices"
	"strconv"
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
			p.mapValues(prefix, rtype, rel, a, pl.allowed(rtype.Name, a))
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
			p.lists = append(p.lists, listEdit{path: at(prefix, old)})
			p.meta.Delete(old)
			p.change(OpDeleteKey, old, v, nil)
		case !evolve.Holds(cur, nil):
			p.lists = append(p.lists, listEdit{path: at(prefix, old), into: name})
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
	enum := oldEnum(pl.was, typeName, a)
	return func(value string) bool { return enum != nil && slices.Contains(enum.Enum, value) }
}

// typeIn is the type name of was, nil when was is not known or has none.
func typeIn(was *schema.ResolvedSchema, name string) *schema.ResolvedType {
	if was == nil {
		return nil
	}
	t, _ := was.Types.Get(name)
	return t
}

// oldEnum is the enum a, a field of the type name, had in was, under its name or
// a former one. It is nil when a had none there. Several fields that became one
// add up.
func oldEnum(was *schema.ResolvedSchema, typeName string, a *schema.ResolvedAttribute) *schema.ResolvedAttribute {
	t := typeIn(was, typeName)
	if t == nil {
		return nil
	}
	var sum *schema.ResolvedAttribute
	for _, name := range append([]string{a.Name}, a.RenamedFrom...) {
		oa, isAttr := t.Attributes.Get(name)
		if !isAttr || oa.EnumHolder() == nil {
			continue
		}
		if sum == nil {
			sum = &schema.ResolvedAttribute{}
		}
		sum.Enum = append(sum.Enum, oa.EnumHolder().Enum...)
		sum.RenamedValues = append(sum.RenamedValues, oa.EnumHolder().RenamedValues...)
	}
	return sum
}

// mapValues replaces each former value of a's enum. A value the old schema
// allowed, the enum does not hold and no rename maps is a conflict, and so is a
// value that places the entity's file. Any other value the enum does not hold
// was invalid before the change, so it stays for validate to report.
func (p *plan) mapValues(prefix []string, rtype *schema.ResolvedType, rel string, a *schema.ResolvedAttribute, allowed func(value string) bool) {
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
	edit := listEdit{path: p.written(prefix, a.Name)}
	out, changed := make([]any, 0, len(list)), false
	for i, item := range list {
		to, moved := single(item)
		changed = changed || moved
		if !moved || !slices.Contains(list, to) && !slices.Contains(out, to) {
			out = append(out, to)
		}
		if moved {
			edit.items = append(edit.items, canon.ItemEdit{Path: at(edit.path, strconv.Itoa(i)), Value: values.Str(to)})
		}
	}
	if !changed {
		return
	}
	p.meta.Set(a.Name, out)
	if len(out) < len(list) {
		edit.items = nil
	}
	if edit.path != nil {
		p.lists = append(p.lists, edit)
	}
}

// listEdit is what a rewrite does to one value, addressed in the text as it
// stands. With no items the value is written again whole, or its key goes, and
// the comments inside it go too. into is the empty key its value moves under.
type listEdit struct {
	path  []string
	into  string
	items []canon.ItemEdit
}

// at is the path of key under prefix.
func at(prefix []string, key string) []string { return append(slices.Clone(prefix), key) }

// written is the path the value of name has in the text, nil when an earlier
// edit already moves it there from another key.
func (p *plan) written(prefix []string, name string) []string {
	if slices.ContainsFunc(p.lists, func(l listEdit) bool { return l.into == name }) {
		return nil
	}
	for _, r := range p.renames {
		if r.To == name {
			return r.Path
		}
	}
	return at(prefix, name)
}

// editLists applies the list items the plans change to text, and reports for
// each plan whether comments inside a list are lost, because the splice has to
// write that list again.
func editLists(text, format string, plans []*plan) (string, []bool) {
	lost := make([]bool, len(plans))
	if format != "md" && format != "yaml" {
		return text, lost // json and jsonl carry no comments
	}
	var lists []listEdit
	var owner []int
	for i, p := range plans {
		for _, l := range p.lists {
			lists, owner = append(lists, l), append(owner, i)
		}
	}
	// Half by half, so one item that cannot be edited costs its own list only.
	whole := [][]string{}
	from := []int{}
	var apply func(lo, hi int)
	apply = func(lo, hi int) {
		var items []canon.ItemEdit
		for _, l := range lists[lo:hi] {
			items = append(items, l.items...)
		}
		if len(items) > 0 {
			if out, err := canon.SetItems(text, format, items); err == nil {
				text = out
			} else if hi-lo > 1 {
				apply(lo, (lo+hi)/2)
				apply((lo+hi)/2, hi)
				return
			} else {
				lists[lo].items = nil
			}
		}
		for i := lo; i < hi; i++ {
			if lists[i].items == nil {
				whole, from = append(whole, lists[i].path), append(from, owner[i])
			}
		}
	}
	apply(0, len(lists))
	if len(whole) > 0 {
		for i, held := range canon.CommentsBelow(text, format, whole) {
			lost[from[i]] = lost[from[i]] || held
		}
	}
	return text, lost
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

// DroppedValue is a value was allowed and the schema does not, with no rename
// that maps it, and the number of entities that hold it.
type DroppedValue struct {
	Type, Field, Value string
	Entities           int
}

// Dropped lists the values the entities of idx hold that was allowed and
// resolved no longer does, in the schema's order and then in the entities'. The
// renames have to be applied already.
func Dropped(was, resolved *schema.ResolvedSchema, idx *index.Index) []DroppedValue {
	out := []DroppedValue{}
	for _, typeName := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(typeName)
		old := typeIn(was, typeName)
		if old == nil {
			continue
		}
		for _, name := range rtype.Attributes.Keys() {
			a, _ := rtype.Attributes.Get(name)
			had := slices.ContainsFunc(at(a.RenamedFrom, name), old.Attributes.Has)
			if a.EnumHolder() == nil || !had {
				continue
			}
			before, now, first := oldEnum(was, typeName, a), a.EnumHolder().Enum, len(out)
			for _, n := range idx.Order {
				if n.Type != typeName {
					continue
				}
				seen := map[string]bool{}
				for _, item := range values.Items(idx.Meta[n].Value(name)) {
					value := values.Str(item)
					if !values.Present(item) || seen[value] || slices.Contains(now, value) || before != nil && !slices.Contains(before.Enum, value) {
						continue
					}
					seen[value] = true
					i := slices.IndexFunc(out[first:], func(d DroppedValue) bool { return d.Value == value })
					if i < 0 {
						i = len(out) - first
						out = append(out, DroppedValue{typeName, name, value, 0})
					}
					out[first+i].Entities++
				}
			}
		}
	}
	return out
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
