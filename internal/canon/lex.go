package canon

import (
	"strings"
	"unicode/utf8"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// lexYAML is goccy's lexer with two misreadings of a one-line plain scalar
// repaired from the token's source text. Origins are untouched, so reconcat
// rebuilds the same bytes.
//
//   - A plain key that ends in `<<` (`a<<: 1`) is an ordinary key. goccy
//     takes its last two characters for a merge key and drops the rest.
//   - A tab inside a plain scalar is content (YAML 1.2, s-white). goccy
//     drops it, and `b<tab>c` reads as `bc`.
func lexYAML(text string) token.Tokens {
	toks := lexer.Tokenize(text)
	for _, tk := range toks {
		plain := strings.Trim(tk.Origin, spaceChars)
		if strings.ContainsAny(plain, "\r\n") {
			continue // foldPlain reads a multi-line scalar from its source
		}
		switch tk.Type {
		case token.MergeKeyType:
			prefix := strings.TrimSuffix(plain, "<<")
			if prefix == "" {
				continue
			}
			// goccy places the token at the `<<`, past the key's own start,
			// and counts a tab in the offset but not in the column.
			width := utf8.RuneCountInString(prefix)
			tk.Position.Offset -= width
			tk.Position.Column -= width - strings.Count(prefix, "\t")
		default:
			if tk.Value == plain || tk.Value != strings.ReplaceAll(plain, "\t", "") {
				continue // nothing dropped, or not a plain scalar's own text
			}
		}
		as := token.New(plain, tk.Origin, tk.Position)
		tk.Type, tk.CharacterType, tk.Indicator, tk.Value = as.Type, as.CharacterType, as.Indicator, as.Value
	}
	return toks
}

// parseYAML parses the tokens lexYAML repaired.
func parseYAML(text string) (*ast.File, error) {
	return parser.Parse(lexYAML(text), 0)
}
