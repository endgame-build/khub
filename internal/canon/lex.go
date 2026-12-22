package canon

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// maskedLT stands for `<` while goccy lexes. No document holds it: the loader
// refuses the character.
const maskedLT = "\ufffe"

// lexYAML is goccy's lexer with two misreadings of a plain scalar repaired.
// The origins are the source's own, so reconcat rebuilds the same bytes.
//
//   - A plain key that ends in `<<` (`a<<: 1`) is an ordinary key. goccy
//     takes its last two characters for a merge key, drops the rest and
//     measures the value's indentation from the `<<`. It lexes with every `<`
//     masked, and a plain key that is `<<` alone is then made a merge key.
//   - Tabs inside a plain scalar are content (YAML 1.2, s-white). goccy
//     drops some or all of them, and `b<tab>c` reads as `bc`.
func lexYAML(text string) token.Tokens {
	masked := strings.Contains(text, "<<") && !strings.Contains(text, maskedLT)
	if masked {
		text = strings.ReplaceAll(text, "<", maskedLT)
	}
	toks := lexer.Tokenize(text)
	for i, tk := range toks {
		if masked {
			tk.Origin = strings.ReplaceAll(tk.Origin, maskedLT, "<")
			tk.Value = strings.ReplaceAll(tk.Value, maskedLT, "<")
			if tk.Type == token.StringType && tk.Value == "<<" && isKeyOnItsLine(toks, i) {
				retype(tk, token.MergeKey(tk.Origin, tk.Position))
				continue
			}
		}
		plain := strings.Trim(tk.Origin, spaceChars)
		if strings.ContainsAny(plain, "\r\n") {
			continue // foldPlain reads a multi-line scalar from its source
		}
		// goccy keeps one tab of several after a block scalar. A block
		// scalar's own text never holds fewer tabs than its trimmed source, so
		// it is left alone.
		if strings.Count(tk.Value, "\t") < strings.Count(plain, "\t") && withoutTabs(tk.Value) == withoutTabs(plain) {
			retype(tk, token.New(plain, tk.Origin, tk.Position))
		}
	}
	return toks
}

// isKeyOnItsLine reports whether a `:` follows toks[i] on the same line.
func isKeyOnItsLine(toks token.Tokens, i int) bool {
	return i+1 < len(toks) && toks[i+1].Type == token.MappingValueType &&
		toks[i+1].Position.Line == toks[i].Position.Line
}

// retype makes tk read as another token, keeping its source and its place.
func retype(tk, as *token.Token) {
	tk.Type, tk.CharacterType, tk.Indicator, tk.Value = as.Type, as.CharacterType, as.Indicator, as.Value
}

func withoutTabs(s string) string { return strings.ReplaceAll(s, "\t", "") }

// parseYAML parses the tokens lexYAML repaired.
func parseYAML(text string) (*ast.File, error) {
	return parser.Parse(lexYAML(text), 0)
}
