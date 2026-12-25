package rename

import (
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/schema"
)

// withMoves are two copies of resolved in which each move, spelled
// `type.old=new`, declares old as a former name of new. entities holds every
// move. references leaves out the old names their type still declares, because
// a query or a template that uses one means the field as it is now.
func withMoves(resolved *schema.ResolvedSchema, moves []string) (entities, references *schema.ResolvedSchema, err error) {
	entities, references = resolved, resolved
	for _, move := range moves {
		names, to, _ := strings.Cut(move, "=")
		typeName, old, _ := strings.Cut(names, ".")
		if typeName == "" || old == "" || to == "" {
			return nil, nil, errs.MoveInvalid(move, "it is not spelled <type>.<old>=<new>")
		}
		t, declared := entities.Types.Get(typeName)
		switch {
		case !declared:
			return nil, nil, errs.MoveInvalid(move, "no type '"+typeName+"' is declared")
		case !t.Declares(to):
			return nil, nil, errs.MoveInvalid(move, "type '"+typeName+"' declares no '"+to+"'")
		case old == to:
			return nil, nil, errs.MoveInvalid(move, "both names are the same")
		case old == "type" || old == "body" && t.Storage.Fmt != "md":
			return nil, nil, errs.MoveInvalid(move, "'"+old+"' is a key khub reads itself")
		case strings.Contains(old, "."):
			return nil, nil, errs.MoveInvalid(move, "khub renames only the fields and relations of a type")
		}
		if current, renamed := t.RenamedTo(old); renamed {
			return nil, nil, errs.MoveInvalid(move, "'"+old+"' is a former name of '"+current+"' already")
		}
		for _, tp := range t.Storage.Templates {
			for _, name := range []string{old, to} {
				if slices.Contains(tp.Fields(), name) {
					return nil, nil, errs.MoveInvalid(move, name+" places the files of '"+typeName+"', which would have to move")
				}
			}
		}
		entities = withFormer(entities, t, to, old)
		if !t.Declares(old) {
			rt, _ := references.Types.Get(typeName)
			references = withFormer(references, rt, to, old)
		}
	}
	return entities, references, nil
}

// withFormer is s with old as one more former name of name on t. s stays as it
// is.
func withFormer(s *schema.ResolvedSchema, t *schema.ResolvedType, name, old string) *schema.ResolvedSchema {
	nt := *t
	if a, isAttr := t.Attributes.Get(name); isAttr {
		na := a.Copy()
		na.RenamedFrom = append(slices.Clone(a.RenamedFrom), old)
		nt.Attributes = replaced(t.Attributes, name, na)
	} else {
		r, _ := t.Relations.Get(name)
		nr := *r
		nr.RenamedFrom = append(slices.Clone(r.RenamedFrom), old)
		nt.Relations = replaced(t.Relations, name, &nr)
	}
	out := *s
	out.Types = replaced(s.Types, t.Name, &nt)
	return &out
}

// replaced is m with v under key, in m's order.
func replaced[T any](m *schema.Ordered[T], key string, v T) *schema.Ordered[T] {
	out := schema.NewOrdered[T]()
	for _, k := range m.Keys() {
		cur, _ := m.Get(k)
		if k == key {
			cur = v
		}
		out.Set(k, cur)
	}
	return out
}
