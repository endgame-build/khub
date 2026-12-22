package canon

import (
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/lexer"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"
)

// firstMask is the first rune tried as the stand-in for `<`. A document rarely
// holds it, because the loader refuses the raw character.
const firstMask = '\ufffe'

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
	toks, _ := lexRepaired(text)
	return toks
}

// lexRepaired also answers what goccy read each repaired token as.
func lexRepaired(text string) (token.Tokens, map[*token.Token]string) {
	was := map[*token.Token]string{}
	var toks token.Tokens
	mask := ""
	if strings.Contains(text, "<<") {
		toks, mask = lexMasked(text)
	} else {
		toks = lexer.Tokenize(text)
	}
	for i, tk := range toks {
		if mask != "" {
			tk.Origin = strings.ReplaceAll(tk.Origin, mask, "<")
			tk.Value = strings.ReplaceAll(tk.Value, mask, "<")
		}
		plain := strings.Trim(tk.Origin, spaceChars)
		if mask != "" && strings.HasSuffix(plain, "<<") && tk.Type == token.StringType && isKeyOnItsLine(toks, i) {
			if plain == "<<" {
				retype(tk, token.MergeKey(tk.Origin, tk.Position))
				continue
			}
			was[tk] = "<<"
		}
		if strings.ContainsAny(plain, "\r\n") {
			continue // foldPlain reads a multi-line scalar from its source
		}
		// goccy keeps one tab of several after a block scalar. A block
		// scalar's own text never holds fewer tabs than its trimmed source, so
		// it is left alone.
		if strings.Count(tk.Value, "\t") < strings.Count(plain, "\t") && withoutTabs(tk.Value) == withoutTabs(plain) {
			if _, set := was[tk]; !set {
				was[tk] = tk.Value
			}
			retype(tk, token.New(plain, tk.Origin, tk.Position))
		}
	}
	return toks, was
}

// lexMasked is goccy's lexer over text with every `<` spelled as mask, a rune
// the document holds neither as written nor as an escape. goccy's Origin leaves
// an escape's digits out, so a double-quoted value holding more masks than its
// Origin spells the rune itself. The first pass decodes every escape there is,
// so the second one's mask is free.
func lexMasked(text string) (toks token.Tokens, mask string) {
	held := map[rune]bool{}
	hold := func(s string) {
		for _, r := range s {
			if r >= firstMask {
				held[r] = true
			}
		}
	}
	hold(text)
	for range 2 {
		r := firstMask
		for held[r] {
			r++
		}
		mask = string(r)
		toks = lexer.Tokenize(strings.ReplaceAll(text, "<", mask))
		free := true
		for _, tk := range toks {
			if tk.Type == token.DoubleQuoteType && strings.Count(tk.Value, mask) > strings.Count(tk.Origin, mask) {
				free = false
			}
		}
		if free {
			break
		}
		for _, tk := range toks {
			if tk.Type == token.DoubleQuoteType {
				hold(tk.Value)
			}
		}
	}
	return toks, mask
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
