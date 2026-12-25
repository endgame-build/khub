// Package evolve answers what a schema change means for the entities on disk:
// which types, fields and relations one schema declares and another does not,
// and which entities hold them. `khub upgrade` refuses on its answer, and
// `khub schema diff --against` rates changes with it.
package evolve

import (
	"fmt"
	"path/filepath"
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
//
// With Declared set it stands for the keys of the object field at Path beyond
// these. The field took any key before, and now takes these alone.
type Element struct {
	Kind     string
	Type     string
	Path     []string
	Declared *schema.Ordered[*schema.ResolvedAttribute]
}

// Dropped lists what old declares and next does not, in old's declaration
// order. A dropped type stands for everything it declared. Both schemas are
// resolved, so a field the base block still supplies is not dropped, and a
// field that became a relation, or the reverse, is still declared. An object
// field that starts to declare its keys drops every other key. A former name
// that old declares and next neither declares nor renames is dropped too.
func Dropped(old, next *schema.ResolvedSchema) []Element {
	var out []Element
	for _, name := range old.Types.Keys() {
		ot, _ := old.Types.Get(name)
		nt, kept := next.Types.Get(name)
		if !kept {
			out = append(out, Element{Kind: KindType, Type: name})
			continue
		}
		former := func(kind string, was []string) {
			for _, key := range was {
				if _, renamed := nt.RenamedTo(key); !renamed && !nt.Declares(key) {
					out = append(out, Element{Kind: kind, Type: name, Path: []string{key}})
				}
			}
		}
		for _, key := range ot.Attributes.Keys() {
			oa, _ := ot.Attributes.Get(key)
			former(KindField, oa.RenamedFrom)
			na, isAttr := nt.Attributes.Get(key)
			switch {
			case isAttr:
				out = append(out, droppedKeys(name, []string{key}, oa, na)...)
			case !nt.Relations.Has(key):
				out = append(out, Element{Kind: KindField, Type: name, Path: []string{key}})
			}
		}
		for _, key := range ot.Relations.Keys() {
			or, _ := ot.Relations.Get(key)
			former(KindRelation, or.RenamedFrom)
			if !nt.Declares(key) {
				out = append(out, Element{Kind: KindRelation, Type: name, Path: []string{key}})
			}
		}
	}
	return out
}

// droppedKeys compares the keys two versions of one field declare. An object
// that declares no keys takes any, so nothing is dropped against it.
func droppedKeys(typeName string, path []string, old, next *schema.ResolvedAttribute) []Element {
	of, nf := ObjectFields(old), ObjectFields(next)
	switch {
	case nf == nil:
		return nil
	case of == nil:
		return []Element{{Kind: KindField, Type: typeName, Path: path, Declared: nf}}
	}
	var out []Element
	for _, key := range of.Keys() {
		at := append(append([]string{}, path...), key)
		oa, _ := of.Get(key)
		if na, has := nf.Get(key); has {
			out = append(out, droppedKeys(typeName, at, oa, na)...)
		} else {
			out = append(out, Element{Kind: KindField, Type: typeName, Path: at})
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
	if a == nil || a.Fields == nil || a.Fields.Len() == 0 {
		return nil
	}
	return a.Fields
}

// Holds reports whether v has a value at path. A list is searched item by
// item. A null, an empty value, and a list or an object of nothing else hold
// nothing.
func Holds(v any, path []string) bool {
	return slices.ContainsFunc(at(v, path), holds)
}

func holds(v any) bool {
	switch x := v.(type) {
	case *omap.Map:
		return slices.ContainsFunc(x.Keys(), func(key string) bool {
			inner, _ := x.Get(key)
			return holds(inner)
		})
	case []any:
		return slices.ContainsFunc(x, holds)
	}
	return values.Present(v)
}

// at lists the values v has at path, one for each list item on the way.
func at(v any, path []string) []any {
	if len(path) == 0 {
		return []any{v}
	}
	var out []any
	switch x := v.(type) {
	case *omap.Map:
		if next, has := x.Get(path[0]); has {
			out = at(next, path[1:])
		}
	case []any:
		for _, item := range x {
			out = append(out, at(item, path)...)
		}
	}
	return out
}

// beyond lists the keys that meta holds under e's field and e.Declared lacks,
// as paths in the order written.
func beyond(meta *omap.Map, e Element) [][]string {
	var out [][]string
	for _, v := range at(meta, e.Path) {
		for _, p := range undeclaredIn(e.Declared, e.Path, v) {
			if Holds(v, p[len(e.Path):]) && !slices.ContainsFunc(out, func(q []string) bool { return slices.Equal(p, q) }) {
				out = append(out, p)
			}
		}
	}
	return out
}

// Holders lists the entities of e's type that hold e, in scan order. idx is a
// scan under a schema that declares the type, without its strays.
func Holders(idx *index.Index, e Element) []index.Node {
	holds := func(n index.Node) bool {
		switch {
		case e.Kind == KindType:
			return true
		case e.Declared != nil:
			return len(beyond(idx.Meta[n], e)) > 0
		}
		return Holds(idx.Meta[n], e.Path)
	}
	var out []index.Node
	for _, n := range idx.Order {
		if n.Type == e.Type && holds(n) {
			out = append(out, n)
		}
	}
	return out
}

// Scan reads the workspace at root under old for what next leaves unread. A
// type next lacks never stops it, and what khub cannot read there is in the
// index's Unread. Strays are left out.
func Scan(root string, old, next *schema.ResolvedSchema) (*index.Index, error) {
	idx, err := index.BuildPast(root, old, func(typeName string) bool { return !next.Types.Has(typeName) })
	if err != nil {
		return nil, err
	}
	return index.Filter(idx, index.StrayNodes(idx)), nil
}

// Unseen lists the entities of the types next keeps that old reads in the
// workspace at root and is, a scan of the same files under next, does not. A
// stray is no entity of its type. What `.khub/ignore` excludes now is left out.
func Unseen(root string, old *schema.ResolvedSchema, is *index.Index) ([]errs.Unseen, error) {
	next := is.Resolved
	kept := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType](), Ignore: next.Ignore}
	for _, name := range old.Types.Keys() {
		if next.Types.Has(name) {
			t, _ := old.Types.Get(name)
			kept.Types.Set(name, t)
		}
	}
	was, err := index.BuildPast(root, kept, func(string) bool { return true })
	if err != nil {
		return nil, err
	}
	strays := index.StrayNodes(was)
	var out []errs.Unseen
	for _, n := range was.Order {
		if !strays[n] && (!is.Nodes[n] || is.Paths[n] != was.Paths[n]) {
			t, _ := kept.Types.Get(n.Type)
			path := was.Paths[n]
			if path == "" {
				path = t.StorageRelpath()
			}
			out = append(out, errs.Unseen{Type: n.Type, ID: n.ID(), Path: filepath.ToSlash(path)})
		}
	}
	return out, nil
}

// Unread lists what khub cannot read in a removed type's storage. A path that
// a type of the current schema scans too is in current, and `check` keeps
// reporting it, so it is left out.
func Unread(idx *index.Index, typeName string, current []string) []string {
	var out []string
	for _, rel := range idx.Unread[typeName] {
		if !slices.Contains(current, rel) {
			out = append(out, rel)
		}
	}
	return out
}

// Losses counts the entities that hold what next drops from old. What next
// renames is not dropped, and the names in the answer are next's. candidate is
// the workspace as next will read it, so a key a migration already converted is
// not counted. A removed type is read at root, where a link is still what it is
// in the workspace.
func Losses(candidate, root string, old, next *schema.ResolvedSchema) ([]errs.Loss, error) {
	old = Renamed(old, next)
	dropped := Dropped(old, next)
	if len(dropped) == 0 {
		return nil, nil
	}
	kept := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType](), Ignore: old.Ignore}
	gone := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType](), Ignore: old.Ignore}
	for _, name := range old.Types.Keys() {
		t, _ := old.Types.Get(name)
		if next.Types.Has(name) {
			kept.Types.Set(name, t)
		} else {
			gone.Types.Set(name, t)
		}
	}
	stays, err := Scan(candidate, kept, next)
	if err != nil {
		return nil, err
	}
	left, err := Scan(root, gone, next)
	if err != nil {
		return nil, err
	}
	var current []string
	if len(left.Unread) > 0 {
		idx, err := index.Build(candidate, next)
		if err != nil {
			return nil, err
		}
		current = idx.Malformed
	}
	var out []errs.Loss
	for _, e := range dropped {
		switch {
		case e.Kind == KindType:
			l := errs.Loss{Kind: e.Kind, Type: e.Type, Entities: len(Holders(left, e)), Unreadable: Unread(left, e.Type, current)}
			if l.Entities > 0 || len(l.Unreadable) > 0 {
				out = append(out, l)
			}
		case e.Declared != nil:
			out = append(out, beyondLosses(stays, e)...)
		default:
			if n := len(Holders(stays, e)); n > 0 {
				out = append(out, errs.Loss{Kind: e.Kind, Type: e.Type, Name: strings.Join(e.Path, "."), Entities: n})
			}
		}
	}
	return out, nil
}

// beyondLosses is one loss for each key that entities hold beyond the ones e
// declares, in the order found.
func beyondLosses(idx *index.Index, e Element) []errs.Loss {
	var out []errs.Loss
	for _, n := range Holders(idx, e) {
		counted := map[string]bool{}
		for _, p := range beyond(idx.Meta[n], e) {
			name := strings.Join(p, ".")
			if counted[name] {
				continue // a key that holds a dot reads as a longer path
			}
			counted[name] = true
			i := slices.IndexFunc(out, func(l errs.Loss) bool { return l.Name == name })
			if i < 0 {
				i, out = len(out), append(out, errs.Loss{Kind: e.Kind, Type: e.Type, Name: name})
			}
			out[i].Entities++
		}
	}
	return out
}

// Undeclared lists the keys of meta its type does not declare, in the order
// written, as paths. It looks inside an object field that declares its keys.
// An `x-` key is an OKF extension (§4.1) and is never listed, and
// neither is a former name the type declares, which validate reports with the
// current one. `--strict` on
// validate, add and edit rejects these keys, and check's `undeclared_keys`
// lists them.
func Undeclared(t *schema.ResolvedType, meta *omap.Map) [][]string {
	var out [][]string
	for _, key := range meta.Keys() {
		if strings.HasPrefix(key, "x-") {
			continue
		}
		attr, isAttr := t.Attributes.Get(key)
		if !isAttr {
			if _, renamed := t.RenamedTo(key); !renamed && !t.Relations.Has(key) {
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
	seen := map[string]bool{}
	add := func(p []string) {
		if k := fmt.Sprintf("%q", p); !seen[k] {
			seen[k] = true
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
