package canon

import (
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/token"
)

// TokenEdit rewrites one scalar token of a YAML document in place: the last
// occurrence of Old in its source bytes becomes New, and every other byte of
// the document stays. Path addresses the scalar by mapping key and, inside a
// sequence, by decimal index. With Key set the edit applies to the last
// path element's key token instead of its value. Want is the value the token
// must read as afterwards, so an edit that would land inside quoting or an
// escape refuses instead of changing the value some other way.
type TokenEdit struct {
	Path     []string
	Key      bool
	Old, New string
	Want     string
}

// EditTokens applies edits to text and returns the new text. It never runs
// the emitter, so comments, flow style, quoting and line widths survive
// whatever profile wrote the document. ErrNoSplice means an edit's token was
// not found, did not hold Old, or would not read as Want; nothing is applied.
func EditTokens(text string, edits []TokenEdit) (string, error) {
	toks := lexYAML(text)
	if reconcat(toks, text) != text && !restoreFoldSpaces(toks, text) {
		return "", ErrNoSplice
	}
	for _, tk := range toks {
		if tk.Type == token.MappingKeyType {
			return "", ErrNoSplice // an explicit `? key`, as spliceable refuses
		}
	}
	f, err := parseYAML(text)
	// khub reads the first document only, so the paths address it; a token
	// edit leaves every other document's bytes as they are.
	if err != nil || len(f.Docs) == 0 || f.Docs[0].Body == nil {
		return "", ErrNoSplice
	}
	at := tokenIndex(toks)
	for _, e := range edits {
		tk := locate(f.Docs[0].Body, e.Path, e.Key)
		if tk == nil || tk.Position == nil {
			return "", ErrNoSplice
		}
		i, ok := at[tk.Position.Offset]
		if !ok {
			return "", ErrNoSplice
		}
		origin := toks[i].Origin
		j := strings.LastIndex(origin, e.Old)
		if j < 0 {
			return "", ErrNoSplice
		}
		toks[i].Origin = origin[:j] + e.New + origin[j+len(e.Old):]
	}
	out := reconcat(toks, text)
	// Re-read the result: every edited token must read as Want.
	g, err := parseYAML(out)
	if err != nil || len(g.Docs) != len(f.Docs) || g.Docs[0].Body == nil {
		return "", ErrNoSplice
	}
	for _, e := range edits {
		path := e.Path
		if e.Key {
			path = append(append([]string{}, path[:len(path)-1]...), e.Want)
		}
		tk := locate(g.Docs[0].Body, path, e.Key)
		if tk == nil || tk.Value != e.Want {
			return "", ErrNoSplice
		}
	}
	return out, nil
}

// ItemEdit sets one item of a list to a string. Path addresses the item as
// TokenEdit does.
type ItemEdit struct {
	Path  []string
	Value string
}

// SetItems rewrites list items of an md or yaml document in place, each written
// as the emitter writes it, and keeps every other byte. ErrNoSplice means an
// item is no scalar on one line, or that its new text would read as another
// value there; nothing is applied.
func SetItems(text, format string, edits []ItemEdit) (string, error) {
	if format == "md" {
		yamlText, body, err := SplitFrontmatter(text)
		if err != nil {
			return "", ErrNoSplice
		}
		out, err := SetItems(yamlText, "yaml", edits)
		if err != nil {
			return "", err
		}
		return RenderMD(out, body), nil
	}
	toks, _, err := spliceable(text)
	if err != nil {
		return "", err
	}
	f, err := parseYAML(text)
	if err != nil || len(f.Docs) == 0 {
		return "", ErrNoSplice
	}
	at := tokenIndex(toks)
	for _, e := range edits {
		tk := locate(f.Docs[0].Body, e.Path, false)
		if tk == nil || tk.Position == nil {
			return "", ErrNoSplice
		}
		i, found := at[tk.Position.Offset]
		rendered, inline := renderKey(e.Value)
		if !found || !inline || !setCore(toks[i], rendered) {
			return "", ErrNoSplice
		}
	}
	out := reconcat(toks, text)
	doc, nonMap, err := LoadDocMap(out)
	if err != nil || nonMap != nil {
		return "", ErrNoSplice
	}
	for _, e := range edits {
		last := len(e.Path) - 1
		parent, ok := mapAt(doc, e.Path[:last-1])
		if !ok {
			return "", ErrNoSplice
		}
		list, _ := parent.Value(e.Path[last-1]).([]any)
		if i, err := strconv.Atoi(e.Path[last]); err != nil || i >= len(list) || list[i] != any(e.Value) {
			return "", ErrNoSplice
		}
	}
	return out, nil
}

// Removal is a value about to be written again, or with Key a pair about to go.
type Removal struct {
	Path []string
	Key  bool
}

// CommentsLost reports, for each removal in an md or yaml document, whether a
// comment goes with it. Rewriting the value (replaceValues) keeps the one on the
// key's own line, and deleting the key does not.
func CommentsLost(text, format string, removals []Removal) []bool {
	found := make([]bool, len(removals))
	if format == "md" {
		yamlText, _, err := SplitFrontmatter(text)
		if err != nil {
			return found
		}
		text = yamlText
	}
	text, _, err := firstDocument(text)
	if err != nil {
		return found
	}
	toks := lexYAML(text)
	locs, err := keyLocs(text)
	if err != nil {
		return found
	}
	at, starts := tokenIndex(toks), tokenStarts(toks)
	for n, r := range removals {
		loc, ok := locs[pathKey(r.Path)]
		ki, lexed := at[loc.offset]
		if !ok || !lexed {
			continue
		}
		_, to, ok := pairLines(text, toks, starts, ki)
		for i := ki + 1; ok && i < len(toks) && starts[i]+leadLen(toks[i].Origin) < to; i++ {
			found[n] = found[n] || toks[i].Type == token.CommentType && (r.Key || toks[i].Position.Line > toks[ki].Position.Line)
		}
	}
	return found
}

// locate walks n along path and returns the addressed scalar's token: the
// key token of the last pair when key is set, else its value token.
func locate(n ast.Node, path []string, key bool) *token.Token {
	// An anchor or a tag wraps the node it names; its own bytes stay.
	switch x := n.(type) {
	case *ast.AnchorNode:
		return locate(x.Value, path, key)
	case *ast.TagNode:
		return locate(x.Value, path, key)
	}
	if len(path) == 0 {
		switch n.(type) {
		case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode, *ast.NullNode:
			return n.GetToken()
		}
		return nil
	}
	switch x := n.(type) {
	case *ast.MappingNode:
		for _, mv := range x.Values {
			if tk := locatePair(mv, path, key); tk != nil {
				return tk
			}
		}
	case *ast.MappingValueNode:
		return locatePair(x, path, key)
	case *ast.SequenceNode:
		i, err := strconv.Atoi(path[0])
		if err != nil || i < 0 || i >= len(x.Values) {
			return nil
		}
		return locate(x.Values[i], path[1:], key)
	}
	return nil
}

func locatePair(mv *ast.MappingValueNode, path []string, key bool) *token.Token {
	if mv.Key == nil {
		return nil
	}
	kt := mv.Key.GetToken()
	if kt == nil || kt.Value != path[0] {
		return nil
	}
	if len(path) == 1 && key {
		return kt
	}
	if mv.Value == nil {
		return nil
	}
	return locate(mv.Value, path[1:], key)
}
