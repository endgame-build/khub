package integrity

import (
	"fmt"
	"sort"
	"strings"

	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/schema"
)

// maxLeftoverNames bounds the ids or paths one leftover row lists. The row's
// count is exact.
const maxLeftoverNames = 10

// UndeclaredKey is one key entities of a type hold and the schema does not
// declare. Key is dotted for a key inside an object field.
type UndeclaredKey struct {
	Type     string
	Key      string
	Entities int
	IDs      []string // the first maxLeftoverNames, sorted
}

// UnknownType is one `type` value the schema does not declare, with the
// Markdown files and collection rows that name it.
type UnknownType struct {
	Type  string
	Files int
	Paths []string // the first maxLeftoverNames, sorted
}

// UndeclaredKeys is the `undeclared_keys` bucket of check over an index the
// caller has scanned and stripped of strays.
func UndeclaredKeys(resolved *schema.ResolvedSchema, valid *index.Index) []UndeclaredKey {
	return undeclaredKeys(resolved, valid, sortedNodes(valid))
}

// undeclaredKeys groups the undeclared keys of nodes, by type and then by key.
func undeclaredKeys(resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node) []UndeclaredKey {
	type key struct{ typ, name string }
	at := map[key]int{}
	out := []UndeclaredKey{}
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		// `a.b` may be one key or a key inside `a`. The entity counts once.
		held := map[string]bool{}
		for _, path := range evolve.Undeclared(rtype, idx.Meta[n]) {
			k := key{n.Type, strings.Join(path, ".")}
			if held[k.name] {
				continue
			}
			held[k.name] = true
			i, seen := at[k]
			if !seen {
				i = len(out)
				at[k] = i
				out = append(out, UndeclaredKey{Type: k.typ, Key: k.name})
			}
			if out[i].Entities++; len(out[i].IDs) < maxLeftoverNames {
				out[i].IDs = append(out[i].IDs, n.ID())
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// unknownTypes groups files by the type they name. outside maps the Markdown
// files no layout holds to that type; a stray in a layout is addressed as the
// `strays` bucket addresses it.
func unknownTypes(root string, resolved *schema.ResolvedSchema, scanned *index.Index, strays map[index.Node]bool, outside map[string]string) []UnknownType {
	paths := map[string][]string{}
	for path, name := range outside {
		paths[name] = append(paths[name], path)
	}
	for n := range strays {
		if name, _ := metaGet(scanned.Meta[n], "type").(string); name != "" && !resolved.Types.Has(name) {
			paths[name] = append(paths[name], strayLocator(root, scanned, n))
		}
	}
	out := make([]UnknownType, 0, len(paths))
	for name, at := range paths {
		sort.Strings(at)
		out = append(out, UnknownType{Type: name, Files: len(at), Paths: at[:min(len(at), maxLeftoverNames)]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Type < out[j].Type })
	return out
}

// Line is the row as text. A key and a path are workspace text, so their
// control characters are escaped.
func (k UndeclaredKey) Line() string {
	return "undeclared key " + escapeControls(k.Type+"."+k.Key) + " on " + count(k.Entities, "entity", "entities") +
		": " + named(k.IDs, k.Entities)
}

// Line is the row as text, escaped as UndeclaredKey.Line is.
func (u UnknownType) Line() string {
	return "unknown type '" + escapeControls(u.Type) + "' in " + count(u.Files, "place", "places") +
		": " + named(u.Paths, u.Files)
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func named(names []string, total int) string {
	text := escapeControls(strings.Join(names, ", "))
	if more := total - len(names); more > 0 {
		text += fmt.Sprintf(" and %d more", more)
	}
	return text
}
