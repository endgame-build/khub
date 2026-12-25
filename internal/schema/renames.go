package schema

// renames.go holds the declared renames: the former names of a field or a
// relation (`renamed_from`) and of an enum's values (`renamed_values`). They
// say which data on disk is written under a name the schema has replaced.

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/values"
)

// The two keys, spelled alike in khub's annotation and in its own vocabulary.
const (
	keyRenamedFrom   = "renamed_from"
	keyRenamedValues = "renamed_values"
)

// ValueRename maps one former enum value straight to a current one.
type ValueRename struct{ Old, New string }

// RenamedTo is the field or relation that declares old as a former name.
func (t *ResolvedType) RenamedTo(old string) (string, bool) {
	for _, name := range t.Attributes.Keys() {
		if a, _ := t.Attributes.Get(name); slices.Contains(a.RenamedFrom, old) {
			return name, true
		}
	}
	for _, name := range t.Relations.Keys() {
		if r, _ := t.Relations.Get(name); slices.Contains(r.RenamedFrom, old) {
			return name, true
		}
	}
	return "", false
}

// FormerNames are the names the field or relation name replaced.
func (t *ResolvedType) FormerNames(name string) []string {
	if a, isAttr := t.Attributes.Get(name); isAttr {
		return a.RenamedFrom
	}
	if r, isRel := t.Relations.Get(name); isRel {
		return r.RenamedFrom
	}
	return nil
}

// Copy is a with its own fields to change. What they point to is shared.
func (a *ResolvedAttribute) Copy() *ResolvedAttribute {
	return &ResolvedAttribute{
		Name: a.Name, BaseType: a.BaseType, Required: a.Required, Pattern: a.Pattern, Enum: a.Enum, Default: a.Default,
		OverriddenFromBase: a.OverriddenFromBase, Fields: a.Fields, Items: a.Items,
		RenamedFrom: a.RenamedFrom, RenamedValues: a.RenamedValues,
	}
}

// EnumHolder is the part of the attribute that declares its enum: the
// attribute, or the element of its list. nil means neither does.
func (a *ResolvedAttribute) EnumHolder() *ResolvedAttribute {
	switch {
	case len(a.Enum) > 0:
		return a
	case a.Items != nil && len(a.Items.Enum) > 0:
		return a.Items
	}
	return nil
}

// ValueRenames are the former values of the attribute's enum.
func (a *ResolvedAttribute) ValueRenames() []ValueRename {
	if h := a.EnumHolder(); h != nil {
		return h.RenamedValues
	}
	return nil
}

// takeRenamedFrom reads the optional list of former names.
func takeRenamedFrom(m *omap.Map, loc []string, c *vocabCollector) []string {
	v, has := m.Get(keyRenamedFrom)
	if !has || v == nil {
		return nil
	}
	return takeStrList(v, at(loc, keyRenamedFrom), c)
}

// takeRenamedValues reads the optional mapping of a former value to a current
// one, in the order written.
func takeRenamedValues(m *omap.Map, loc []string, c *vocabCollector) []ValueRename {
	v, has := m.Get(keyRenamedValues)
	if !has || v == nil {
		return nil
	}
	vloc := at(loc, keyRenamedValues)
	vm, ok := v.(*omap.Map)
	if !ok {
		c.add("dict_type", vloc, msgDict)
		return nil
	}
	var out []ValueRename
	for _, old := range vm.Keys() {
		nv, _ := vm.Get(old)
		if s, isStr := nv.(string); isStr {
			out = append(out, ValueRename{old, s})
		} else {
			c.add("string_type", at(vloc, old), msgString)
		}
	}
	return out
}

// setRenames writes both keys onto m, a declaration or a khub annotation.
func setRenames(m *omap.Map, from []string, renamed []ValueRename) {
	if len(from) > 0 {
		names := make([]any, len(from))
		for i, n := range from {
			names[i] = n
		}
		m.Set(keyRenamedFrom, names)
	}
	if len(renamed) > 0 {
		m.Set(keyRenamedValues, RenamedValuesMap(renamed))
	}
}

// RenamedValuesMap is the mapping of former values as a schema declares it.
func RenamedValuesMap(renamed []ValueRename) *omap.Map {
	out := omap.New()
	for _, r := range renamed {
		out.Set(r.Old, r.New)
	}
	return out
}

// checkRenames refuses a rename that could be read two ways: a former name or
// value the type declares, and one that two elements claim. A key khub reads
// itself is no former name either.
func checkRenames(typeName string, decl *TypeDecl, base *BaseBlock, attributes *Ordered[*ResolvedAttribute], relations *Ordered[*ResolvedRelation]) error {
	claimed := map[string]string{}
	names := func(name string, former []string) error {
		for _, old := range former {
			at := typeName + "." + name
			switch {
			case strings.TrimSpace(old) == "":
				return errs.New("invalid_schema", at+" is renamed from an empty name")
			case declHas(base.Attributes, old) || declHas(base.Relations, old):
				return errs.New("schema_error", fmt.Sprintf(
					"%s is renamed from '%s', which khub declares on every type; remove the rename and move the values by hand",
					at, old))
			case attributes.Has(old) || relations.Has(old):
				return errs.New("schema_error", fmt.Sprintf(
					"%s is renamed from '%s', which %s declares again; remove the rename once no entity and no branch uses the old name",
					at, old, typeName))
			case old == "slug" && decl.Layout == LayoutCollection, old == "body" && decl.Format != "md":
				return errs.New("schema_error", fmt.Sprintf(
					"%s is renamed from '%s', a key khub reads itself where %s is stored", at, old, typeName))
			case claimed[old] == name:
				return errs.New("schema_error", fmt.Sprintf("%s lists the former name '%s' twice", at, old))
			case claimed[old] != "":
				return errs.New("schema_error", fmt.Sprintf(
					"%s.%s and %s are both renamed from '%s'", typeName, claimed[old], at, old))
			}
			claimed[old] = name
		}
		return nil
	}
	for _, name := range attributes.Keys() {
		a, _ := attributes.Get(name)
		if err := names(name, a.RenamedFrom); err != nil {
			return err
		}
		if err := checkRenamedValues(typeName+"."+name, a); err != nil {
			return err
		}
	}
	for _, name := range relations.Keys() {
		r, _ := relations.Get(name)
		if err := names(name, r.RenamedFrom); err != nil {
			return err
		}
	}
	return nil
}

// checkCurrentNames refuses a type that places its files by a former name, or
// whose field has a former value as its default. No command could fill that
// placeholder, and a lens would read a value the enum lacks. storedIn is the
// file that holds the type's storage entry.
func checkCurrentNames(t *ResolvedType, storedIn string) error {
	for _, tp := range t.Storage.Templates {
		for _, name := range tp.Fields() {
			to, former := t.RenamedTo(name)
			if !former {
				continue
			}
			var same []string
			for _, other := range tp.Fields() {
				if cur, _ := t.RenamedTo(other); other == to || cur == to {
					same = append(same, "{"+other+"}")
				}
			}
			if len(same) > 1 {
				return errs.New("schema_error", fmt.Sprintf(
					"%s.path in .khub/%s names the placeholders %s, which are one field now, '%s'; keep one placeholder and move the files to match",
					t.Name, path.Base(storedIn), strings.Join(same, " and "), to))
			}
			return errs.New("schema_error", fmt.Sprintf(
				"%s.path in .khub/%s names the placeholder {%s}, a former name of '%s'; write {%s}",
				t.Name, path.Base(storedIn), name, to, to))
		}
	}
	for _, name := range t.Attributes.Keys() {
		a, _ := t.Attributes.Get(name)
		h := a.EnumHolder()
		if h == nil {
			continue
		}
		for _, v := range values.Items(a.Default) {
			if to, former := h.CurrentValue(values.Str(v)); former {
				return errs.New("schema_error", fmt.Sprintf(
					"%s.%s has the default '%s', a former value; write '%s'", t.Name, name, values.Str(v), to))
			}
		}
	}
	return nil
}

// checkRenamedValues holds an attribute's former values against its enum, and
// refuses a rename on a key inside an object.
func checkRenamedValues(at string, a *ResolvedAttribute) error {
	for _, part := range []*ResolvedAttribute{a, a.Items} {
		if part == nil || len(part.RenamedValues) == 0 {
			continue
		}
		if len(part.Enum) == 0 {
			return errs.New("schema_error", at+" renames values and declares no enum")
		}
		for _, r := range part.RenamedValues {
			if slices.Contains(part.Enum, r.Old) {
				return errs.New("schema_error", fmt.Sprintf(
					"%s renames the value '%s', which its enum holds again; remove the rename once no entity and no branch uses the old value", at, r.Old))
			}
			if !slices.Contains(part.Enum, r.New) {
				return errs.New("schema_error", fmt.Sprintf(
					"%s renames '%s' to '%s', which its enum does not hold (%s)", at, r.Old, r.New, strings.Join(part.Enum, ", ")))
			}
		}
	}
	if inner := renameInside(a); inner != "" {
		return errs.New("schema_error", fmt.Sprintf(
			"%s%s declares a rename, and khub renames only the fields and relations of a type", at, inner))
	}
	return nil
}

// renameInside is the path below a of the first key that declares a rename
// where khub does not read one: a key of an object, a list element's name, or
// a list inside a list.
func renameInside(a *ResolvedAttribute) string {
	if a.Items != nil {
		if len(a.Items.RenamedFrom) > 0 || a.Items.Items != nil && len(a.Items.Items.RenamedValues) > 0 {
			return "[]"
		}
		if inner := renameInside(a.Items); inner != "" {
			return inner
		}
	}
	if a.Fields == nil {
		return ""
	}
	for _, key := range a.Fields.Keys() {
		f, _ := a.Fields.Get(key)
		if len(f.RenamedFrom) > 0 || len(f.RenamedValues) > 0 || f.Items != nil && len(f.Items.RenamedValues) > 0 {
			return "." + key
		}
		if inner := renameInside(f); inner != "" {
			return "." + key + inner
		}
	}
	return ""
}

// CurrentValue is the value a former value of the enum declared here became.
func (a *ResolvedAttribute) CurrentValue(old string) (string, bool) {
	for _, r := range a.RenamedValues {
		if r.Old == old {
			return r.New, true
		}
	}
	return "", false
}
