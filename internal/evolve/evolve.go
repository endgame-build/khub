// Package evolve answers what a schema change means for the entities on disk:
// which types, fields and relations one schema declares and another does not,
// and which entities hold them. `khub upgrade` refuses on its answer, and
// `khub schema diff --against` rates changes with it.
package evolve

import (
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// The kinds of schema element an entity can hold.
const (
	KindType     = "type"
	KindField    = "field"
	KindRelation = "relation"
)

// Element is one named part of a schema. Path is nil for a type, one name for
// a field or a relation, and longer for a key inside an object field.
type Element struct {
	Kind string
	Type string
	Path []string
}

// Dropped lists what old declares and next does not, in old's declaration
// order. A dropped type stands for everything it declared. Both schemas are
// resolved, so a field the base block still supplies is not dropped, and a
// field that became a relation, or the reverse, is still declared.
func Dropped(old, next *schema.ResolvedSchema) []Element {
	var out []Element
	for _, name := range old.Types.Keys() {
		ot, _ := old.Types.Get(name)
		nt, kept := next.Types.Get(name)
		if !kept {
			out = append(out, Element{Kind: KindType, Type: name})
			continue
		}
		for _, key := range ot.Attributes.Keys() {
			oa, _ := ot.Attributes.Get(key)
			na, isAttr := nt.Attributes.Get(key)
			switch {
			case isAttr:
				out = append(out, droppedKeys(name, []string{key}, oa, na)...)
			case !nt.Relations.Has(key):
				out = append(out, Element{KindField, name, []string{key}})
			}
		}
		for _, key := range ot.Relations.Keys() {
			if !nt.Declares(key) {
				out = append(out, Element{KindRelation, name, []string{key}})
			}
		}
	}
	return out
}

// droppedKeys compares the keys two versions of one object field declare. An
// object that declares no keys takes any, so nothing is dropped against it.
func droppedKeys(typeName string, path []string, old, next *schema.ResolvedAttribute) []Element {
	of, nf := ObjectFields(old), ObjectFields(next)
	if of == nil || nf == nil {
		return nil
	}
	var out []Element
	for _, key := range of.Keys() {
		at := append(append([]string{}, path...), key)
		oa, _ := of.Get(key)
		if na, has := nf.Get(key); has {
			out = append(out, droppedKeys(typeName, at, oa, na)...)
		} else {
			out = append(out, Element{KindField, typeName, at})
		}
	}
	return out
}

// ObjectFields are the keys an object field declares, or those of a list's
// object items. nil means the field holds no object or declares no keys.
func ObjectFields(a *schema.ResolvedAttribute) *schema.Ordered[*schema.ResolvedAttribute] {
	for a != nil && a.BaseType == "list" {
		a = a.Items
	}
	if a == nil {
		return nil
	}
	return a.Fields
}

// Holds reports whether v has a value at path. A list is searched item by
// item, and a null or an empty value holds nothing.
func Holds(v any, path []string) bool {
	if len(path) == 0 {
		return values.Present(v)
	}
	switch x := v.(type) {
	case *omap.Map:
		if x == nil {
			return false
		}
		next, has := x.Get(path[0])
		return has && Holds(next, path[1:])
	case []any:
		for _, item := range x {
			if Holds(item, path) {
				return true
			}
		}
	}
	return false
}

// Holders lists the entities of e's type that hold e, in scan order. idx is a
// scan under a schema that declares the type, without its strays.
func Holders(idx *index.Index, e Element) []index.Node {
	var out []index.Node
	for _, n := range idx.Order {
		if n.Type == e.Type && (e.Kind == KindType || Holds(idx.Meta[n], e.Path)) {
			out = append(out, n)
		}
	}
	return out
}

// Losses counts the entities the workspace at root holds under each element
// next drops from old. The files are read as they are now, so a key that a
// migration already converted is not counted.
func Losses(root string, old, next *schema.ResolvedSchema) ([]errs.Loss, error) {
	dropped := Dropped(old, next)
	if len(dropped) == 0 {
		return nil, nil
	}
	idx, err := index.Build(root, old)
	if err != nil {
		return nil, err
	}
	idx = index.Filter(idx, index.StrayNodes(idx))
	var out []errs.Loss
	for _, e := range dropped {
		if n := len(Holders(idx, e)); n > 0 {
			out = append(out, errs.Loss{Kind: e.Kind, Type: e.Type, Name: strings.Join(e.Path, "."), Entities: n})
		}
	}
	return out, nil
}

// Undeclared lists the keys of meta its type does not declare, in the order
// written, as paths. It looks inside an object field that declares its keys.
// An `x-` key is an OKF extension and is never listed.
func Undeclared(t *schema.ResolvedType, meta *omap.Map) [][]string {
	var out [][]string
	for _, key := range meta.Keys() {
		if strings.HasPrefix(key, "x-") {
			continue
		}
		attr, isAttr := t.Attributes.Get(key)
		if !isAttr {
			if !t.Relations.Has(key) {
				out = append(out, []string{key})
			}
			continue
		}
		v, _ := meta.Get(key)
		out = append(out, undeclaredIn(ObjectFields(attr), []string{key}, v)...)
	}
	return out
}

func undeclaredIn(fields *schema.Ordered[*schema.ResolvedAttribute], path []string, v any) [][]string {
	if fields == nil {
		return nil
	}
	var out [][]string
	add := func(p []string) {
		if !slices.ContainsFunc(out, func(q []string) bool { return slices.Equal(p, q) }) {
			out = append(out, p)
		}
	}
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			for _, p := range undeclaredIn(fields, path, item) {
				add(p)
			}
		}
	case *omap.Map:
		for _, key := range x.Keys() {
			if strings.HasPrefix(key, "x-") {
				continue
			}
			at := append(append([]string{}, path...), key)
			attr, has := fields.Get(key)
			if !has {
				add(at)
				continue
			}
			inner, _ := x.Get(key)
			for _, p := range undeclaredIn(ObjectFields(attr), at, inner) {
				add(p)
			}
		}
	}
	return out
}
