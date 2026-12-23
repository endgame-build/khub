// Package ossie holds what khub knows about Apache Ossie apart from its own
// schema model: the specification version it reads, the built-in concepts, and
// the three rule forms it evaluates. It parses no YAML; internal/schema hands
// it strings.
package ossie

import (
	"strings"

	"github.com/endgame-build/khub/internal/omap"
)

// Version is the Ossie specification version khub reads.
const Version = "0.3.0.dev0"

// Any is the built-in concept every entity type extends.
const Any = "Any"

// String is the built-in concept of plain text.
const String = "String"

// BuiltinValue maps each built-in value concept to the khub attribute type it
// reads as.
var BuiltinValue = map[string]string{
	"String":   "text",
	"Integer":  "number",
	"Decimal":  "number",
	"Float":    "number",
	"Boolean":  "bool",
	"Date":     "date",
	"DateTime": "datetime",
}

// ValueConcept maps each khub scalar type to the built-in value concept it is
// written as.
var ValueConcept = map[string]string{
	"text":     String,
	"number":   "Decimal",
	"date":     "Date",
	"datetime": "DateTime",
	"bool":     "Boolean",
}

// Builtin reports whether name is a built-in concept. Ossie reads a regular
// identifier without regard to case, so the match ignores case too.
func Builtin(name string) bool {
	if strings.EqualFold(name, Any) {
		return true
	}
	for concept := range BuiltinValue {
		if strings.EqualFold(name, concept) {
			return true
		}
	}
	return false
}

// RuleKind says which of the rule forms khub evaluates an expression is.
type RuleKind int

const (
	// Unevaluated is any expression outside the three forms below.
	Unevaluated RuleKind = iota
	// Presence is `concept.relationship`, which requires the relationship to
	// hold a value.
	Presence
	// InList is `Concept IN ('a', 'b')`, which holds the value to the strings.
	InList
	// RegexpLike is `REGEXP_LIKE(Concept, 'pattern')`.
	RegexpLike
)

// Name is an identifier as written. A regular identifier is case-insensitive
// in Ossie; a quoted one is exact.
type Name struct {
	Text   string
	Quoted bool
}

// Is reports whether the identifier refers to name.
func (n Name) Is(name string) bool {
	if n.Quoted {
		return n.Text == name
	}
	return strings.EqualFold(n.Text, name)
}

// Rule is a classified expression. The zero Rule is Unevaluated.
type Rule struct {
	Kind    RuleKind
	Subject Name     // the concept for Presence, the value concept otherwise
	Member  Name     // the relationship, for Presence
	Values  []string // for InList
	Pattern string   // for RegexpLike
}

// Classify reads one `requires` expression. An expression it does not
// recognize in full is Unevaluated, and khub keeps that rule as written.
func Classify(expr string) Rule {
	toks, ok := lex(expr)
	if !ok {
		return Rule{}
	}
	switch {
	case len(toks) == 3 && toks[0].ident() && toks[1].is('.') && toks[2].ident():
		return Rule{Kind: Presence, Subject: toks[0].name(), Member: toks[2].name()}
	case len(toks) >= 5 && toks[0].ident() && toks[1].word("IN") && toks[2].is('('):
		values, ok := stringList(toks[3:])
		if !ok {
			return Rule{}
		}
		return Rule{Kind: InList, Subject: toks[0].name(), Values: values}
	case len(toks) == 6 && toks[0].word("REGEXP_LIKE") && toks[1].is('(') && toks[2].ident() &&
		toks[3].is(',') && toks[4].kind == tString && toks[5].is(')'):
		return Rule{Kind: RegexpLike, Subject: toks[2].name(), Pattern: toks[4].text}
	}
	return Rule{}
}

// stringList reads `'a', 'b')` through the closing parenthesis, which must end
// the expression.
func stringList(toks []token) ([]string, bool) {
	var out []string
	for i := 0; i < len(toks); i += 2 {
		if toks[i].kind != tString || i+1 >= len(toks) {
			return nil, false
		}
		out = append(out, toks[i].text)
		if toks[i+1].is(')') {
			return out, i+2 == len(toks)
		}
		if !toks[i+1].is(',') {
			return nil, false
		}
	}
	return nil, false
}

type tokenKind int

const (
	tIdent tokenKind = iota
	tQuoted
	tString
	tPunct
)

type token struct {
	kind tokenKind
	text string
}

func (t token) ident() bool        { return t.kind == tIdent || t.kind == tQuoted }
func (t token) is(c byte) bool     { return t.kind == tPunct && t.text == string(c) }
func (t token) name() Name         { return Name{Text: t.text, Quoted: t.kind == tQuoted} }
func (t token) word(w string) bool { return t.kind == tIdent && strings.EqualFold(t.text, w) }

// QualifiedNames are the first parts of the qualified names an expression
// uses, `orders` in `SUM(orders.amount)`, read from its sql and from every
// dialect's expression. expr is text, or the mapping Ossie writes.
func QualifiedNames(expr any) []Name {
	var texts []string
	switch e := expr.(type) {
	case string:
		texts = append(texts, e)
	case *omap.Map:
		if s, ok := e.Get("sql"); ok {
			if str, ok := s.(string); ok {
				texts = append(texts, str)
			}
		}
		ds, _ := e.Get("dialects")
		list, _ := ds.([]any)
		for _, d := range list {
			if dm, ok := d.(*omap.Map); ok {
				if x, ok := dm.Get("expression"); ok {
					if str, ok := x.(string); ok {
						texts = append(texts, str)
					}
				}
			}
		}
	}
	var out []Name
	for _, text := range texts {
		toks, _ := lexAll(text, true)
		for i := 0; i+2 < len(toks); i++ {
			if !toks[i].ident() || !toks[i+1].is('.') || !toks[i+2].ident() {
				continue
			}
			out = append(out, toks[i].name())
			for i+2 < len(toks) && toks[i+1].is('.') && toks[i+2].ident() {
				i += 2 // `a.b.c` names a, never b
			}
		}
	}
	return out
}

// lex splits an expression into identifiers, quoted identifiers, string
// literals and the four punctuation marks the three rule forms use. It fails
// on anything else, which sends the expression to Unevaluated.
func lex(s string) ([]token, bool) { return lexAll(s, false) }

// lexAll is lex, or with tolerant set, lex that skips SQL comments and every
// other byte and stops at an unterminated quote, for reading names out of any
// expression.
func lexAll(s string, tolerant bool) ([]token, bool) {
	var out []token
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case tolerant && strings.HasPrefix(s[i:], "--"):
			i = after(s, i+2, "\n")
		case tolerant && strings.HasPrefix(s[i:], "/*"):
			i = after(s, i+2, "*/")
		case c == '(' || c == ')' || c == ',' || c == '.':
			out = append(out, token{tPunct, string(c)})
			i++
		case c == '"' || c == '\'':
			text, next, ok := quoted(s, i)
			if !ok {
				return out, tolerant
			}
			kind := tString
			if c == '"' {
				kind = tQuoted
			}
			out = append(out, token{kind, text})
			i = next
		case identStart(c):
			j := i + 1
			for j < len(s) && identPart(s[j]) {
				j++
			}
			out = append(out, token{tIdent, s[i:j]})
			i = j
		case tolerant:
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

// after is the index past the first end at or after s[i], or the end of s.
func after(s string, i int, end string) int {
	if n := strings.Index(s[i:], end); n >= 0 {
		return i + n + len(end)
	}
	return len(s)
}

// quoted reads a quoted run opening at s[i]. A doubled quote is one quote.
func quoted(s string, i int) (string, int, bool) {
	q := s[i]
	var b strings.Builder
	for j := i + 1; j < len(s); j++ {
		if s[j] != q {
			b.WriteByte(s[j])
			continue
		}
		if j+1 < len(s) && s[j+1] == q {
			b.WriteByte(q)
			j++
			continue
		}
		return b.String(), j + 1, true
	}
	return "", 0, false
}

func identStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func identPart(c byte) bool {
	return identStart(c) || c == '$' || (c >= '0' && c <= '9')
}
