package evolve

import (
	"slices"

	"github.com/endgame-build/khub/internal/schema"
)

// Renamed is old under the names next declares: each field, relation and enum
// value next renames has its current name, so what is left to compare is what
// the change does besides renaming. old stays as it is.
func Renamed(old, next *schema.ResolvedSchema) *schema.ResolvedSchema {
	out := *old
	out.Types = schema.NewOrdered[*schema.ResolvedType]()
	for _, name := range old.Types.Keys() {
		ot, _ := old.Types.Get(name)
		if nt, kept := next.Types.Get(name); kept {
			ot = renamedType(ot, nt)
		}
		out.Types.Set(name, ot)
	}
	return &out
}

// renamedType moves each element of old to the name next gives it. One that
// old already has under that name stays, and one that became a relation, or
// the reverse, is taken from next, because it shares no facet with what it was.
func renamedType(old, next *schema.ResolvedType) *schema.ResolvedType {
	t := *old
	t.Attributes = schema.NewOrdered[*schema.ResolvedAttribute]()
	t.Relations = schema.NewOrdered[*schema.ResolvedRelation]()
	place := func(name string, a *schema.ResolvedAttribute, r *schema.ResolvedRelation) {
		to, renamed := next.RenamedTo(name)
		if !renamed || next.Declares(name) {
			to = name
		} else if old.Declares(to) || t.Declares(to) {
			return
		}
		na, isAttr := next.Attributes.Get(to)
		nr, isRel := next.Relations.Get(to)
		switch {
		case a != nil && (isAttr || to == name):
			t.Attributes.Set(to, renamedAttribute(a, na, to))
		case r != nil && (isRel || to == name):
			rel := *r
			rel.Predicate = to
			t.Relations.Set(to, &rel)
		case isAttr:
			t.Attributes.Set(to, na)
		default:
			t.Relations.Set(to, nr)
		}
	}
	for _, name := range old.Attributes.Keys() {
		a, _ := old.Attributes.Get(name)
		place(name, a, nil)
	}
	for _, name := range old.Relations.Keys() {
		r, _ := old.Relations.Get(name)
		place(name, nil, r)
	}
	if old.Templated() {
		if p := old.Storage.Path; p != nil {
			first := next.CurrentPath(*p)
			t.Storage.Path = &first
		}
		t.Storage.Templates = nil
		for _, tp := range old.Storage.Templates {
			if renamed, err := schema.ParseTemplate(next.CurrentPath(tp.Raw), old.Storage.Fmt); err == nil {
				tp = renamed
			}
			t.Storage.Templates = append(t.Storage.Templates, tp)
		}
	}
	if p := old.IDPrefix; p != nil && p.By != nil {
		by := *p.By
		if to, renamed := next.RenamedTo(by); renamed {
			by = to
		}
		prefix := schema.IDPrefix{By: &by}
		a, _ := next.Attributes.Get(by)
		for _, m := range p.Members {
			m.Value = currentMember(a, m.Value)
			prefix.Members = append(prefix.Members, m)
		}
		t.IDPrefix = &prefix
	}
	return &t
}

// renamedAttribute is a under name, with the members of its enum, or of its
// items', as next names them. next is nil for a field next does not declare.
func renamedAttribute(a, next *schema.ResolvedAttribute, name string) *schema.ResolvedAttribute {
	out := a.Copy()
	out.Name = name
	if next == nil {
		return out
	}
	if a.Enum != nil {
		out.Enum = nil
		for _, m := range a.Enum {
			if to := currentMember(next, m); !slices.Contains(out.Enum, to) {
				out.Enum = append(out.Enum, to)
			}
		}
	}
	switch v := a.Default.(type) {
	case string:
		out.Default = currentMember(next.EnumHolder(), v)
	case []any:
		list := slices.Clone(v)
		for i, item := range list {
			if s, isStr := item.(string); isStr {
				list[i] = currentMember(next.EnumHolder(), s)
			}
		}
		out.Default = list
	}
	if a.Items != nil && next.Items != nil {
		out.Items = renamedAttribute(a.Items, next.Items, name)
	}
	return out
}

func currentMember(next *schema.ResolvedAttribute, value string) string {
	if next != nil {
		if to, renamed := next.CurrentValue(value); renamed {
			return to
		}
	}
	return value
}
