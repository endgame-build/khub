package canon

import (
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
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
	toks := lexer.Tokenize(text)
	if reconcat(toks, text) != text && !restoreFoldSpaces(toks, text) {
		return "", ErrNoSplice
	}
	for _, tk := range toks {
		if tk.Type == token.MappingKeyType {
			return "", ErrNoSplice // an explicit `? key`, as spliceable refuses
		}
	}
	f, err := parser.ParseBytes([]byte(text), 0)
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
	g, err := parser.ParseBytes([]byte(out), 0)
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
