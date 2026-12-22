package canon

// Read half of the YAML canon: goccy AST → *omap.Map with ruamel-compatible
// scalar resolution. goccy's own Unmarshal resolves YAML
// scalars by its own rules and loses key order; khub needs ruamel 1.2
// semantics (yes/on are strings, 2026-01-15 is a date, 017 is an int) and
// insertion order, so resolution happens here over plain-scalar tokens using
// the same resolver table the emitter quotes against.

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml/ast"
	"github.com/goccy/go-yaml/parser"
	"github.com/goccy/go-yaml/token"

	"github.com/endgame-build/khub/internal/omap"
)

// LoadDocMap parses one YAML document into an ordered map. A nil/empty
// document returns an empty map; a non-mapping document returns the value
// itself via LoadDoc for the caller's malformed-entity error.
func LoadDocMap(text string) (*omap.Map, any, error) {
	v, err := LoadDoc(text)
	if err != nil {
		return nil, nil, err
	}
	if v == nil {
		return omap.New(), nil, nil
	}
	if m, ok := v.(*omap.Map); ok {
		return m, nil, nil
	}
	return nil, v, nil
}

// LoadDoc parses one YAML document, resolving plain scalars as YAML 1.2.
func LoadDoc(text string) (any, error) {
	return (&resolver{sizes: map[string]int{}}).load(text)
}

func (r *resolver) load(text string) (any, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	// PyYAML's and ruamel's Reader reject non-printable characters outright,
	// so a control character anywhere in the document makes the file malformed
	// in Python. goccy accepts them, which silently turned a malformed file
	// into a live entity in Go — found by the differential fuzzer, as a
	// one-entity difference in `status` counts.
	if i, ch, bad := firstNonPrintable(text); bad {
		return nil, fmt.Errorf("unacceptable character #x%04x: control characters are not allowed\n"+
			"  in \"<unicode string>\", position %d", ch, i)
	}
	toks, was := lexRepaired(text)
	if r.rereads != nil {
		r.rereads.was = was
	}
	f, err := parser.Parse(toks, 0)
	if err != nil {
		return nil, err
	}
	if len(f.Docs) == 0 || f.Docs[0].Body == nil {
		return nil, nil
	}
	r.anchored = map[string]ast.Node{}
	return r.node(f.Docs[0].Body, map[string]any{})
}

// resolver counts the nodes a document expands to: nodes is every node read
// so far, aliases included at their anchor's full size, and aliased is the
// part the aliases added, which MaxAliasNodes caps. rereads is set only by
// Rereads.
type resolver struct {
	nodes, aliased int
	sizes          map[string]int      // anchor name → expanded node count
	anchored       map[string]ast.Node // anchor name → the node it names
	rereads        *rereader
}

func (r *resolver) node(n ast.Node, anchors map[string]any) (any, error) {
	r.nodes++
	switch x := n.(type) {
	case *ast.MappingNode:
		return r.mapping(x.Values, anchors)
	case *ast.MappingValueNode: // single-pair mapping parses as this
		return r.mapping([]*ast.MappingValueNode{x}, anchors)
	case *ast.SequenceNode:
		items := []any{}
		for i, it := range x.Values {
			r.rereads.push("[" + strconv.Itoa(i) + "]")
			v, err := r.node(it, anchors)
			r.rereads.pop()
			if err != nil {
				return nil, err
			}
			items = append(items, v)
		}
		return items, nil
	case *ast.AnchorNode:
		start := r.nodes
		v, err := r.node(x.Value, anchors)
		if err != nil {
			return nil, err
		}
		name := x.Name.GetToken().Value
		anchors[name] = v
		r.anchored[name] = x.Value
		r.sizes[name] = r.nodes - start
		return v, nil
	case *ast.AliasNode:
		name := x.Value.GetToken().Value
		v, ok := anchors[name]
		if !ok {
			return nil, fmt.Errorf("unknown alias '%s'", name)
		}
		r.nodes += r.sizes[name]
		r.aliased += r.sizes[name]
		if r.aliased > MaxAliasNodes {
			return nil, fmt.Errorf("aliases expand past %d nodes; khub refuses the document "+
				"rather than render an alias bomb — write the repeated values out", MaxAliasNodes)
		}
		return v, nil
	case *ast.NullNode:
		return nil, nil
	case *ast.StringNode, *ast.IntegerNode, *ast.FloatNode, *ast.BoolNode,
		*ast.InfinityNode, *ast.NanNode, *ast.LiteralNode:
		return r.scalar(n)
	case *ast.TagNode:
		return r.node(x.Value, anchors)
	case *ast.MappingKeyNode: // explicit `? key` — what the emitter writes past 128 chars
		return r.node(x.Value, anchors)
	default:
		return nil, fmt.Errorf("unsupported YAML node %T", n)
	}
}

// mapping resolves one mapping's pairs. A plain `<<` key is a YAML merge: its
// value, a mapping or a list of them, supplies keys the mapping does not
// write itself, so an explicit key wins wherever it sits. As in ruamel, the
// explicit keys come first, then each merged mapping's new keys in list order.
// Merged values are shared, so an alias in a merge counts toward
// MaxAliasNodes like any other.
func (r *resolver) mapping(values []*ast.MappingValueNode, anchors map[string]any) (*omap.Map, error) {
	explicit := omap.New()
	var merged []*omap.Map // the `<<` mappings in written order; goccy refuses a second `<<`
	for _, mv := range values {
		if _, isMerge := mv.Key.(*ast.MergeKeyNode); isMerge {
			val, err := r.node(mv.Value, anchors)
			if err != nil {
				return nil, err
			}
			if merged, err = mergeSources(val); err != nil {
				return nil, err
			}
			continue
		}
		if err := r.entry(mv, explicit, anchors); err != nil {
			return nil, err
		}
	}
	r.rereads.merge(explicit, merged)
	for _, mm := range merged {
		for _, k := range mm.Keys() {
			if _, has := explicit.Get(k); !has {
				v, _ := mm.Get(k)
				explicit.Set(k, v)
			}
		}
	}
	return explicit, nil
}

// mergeSources reads a `<<` value as the mappings it merges.
func mergeSources(v any) ([]*omap.Map, error) {
	if m, ok := v.(*omap.Map); ok {
		return []*omap.Map{m}, nil
	}
	if list, ok := v.([]any); ok {
		out := make([]*omap.Map, 0, len(list))
		for _, item := range list {
			m, ok := item.(*omap.Map)
			if !ok {
				return nil, fmt.Errorf("expected a mapping for merging, but found %s", PyTypeName(item))
			}
			out = append(out, m)
		}
		return out, nil
	}
	return nil, fmt.Errorf("expected a mapping or list of mappings for merging, but found %s", PyTypeName(v))
}

func (r *resolver) entry(mv *ast.MappingValueNode, m *omap.Map, anchors map[string]any) error {
	r.rereads.inKey(true)
	keyAny, err := r.node(mv.Key, anchors)
	r.rereads.inKey(false)
	if err != nil {
		return err
	}
	key, ok := scalarKeyString(keyAny)
	if _, isFloat := keyAny.(float64); isFloat {
		key, ok = r.spelling(mv.Key), true // `12e4` is a name here, kept as written
	}
	if !ok {
		return fmt.Errorf("unsupported mapping key %v", keyAny)
	}
	if _, dup := m.Get(key); dup {
		if err := r.rereads.collision(m, key, r.spelling(mv.Key)); err != nil {
			return err
		}
		return fmt.Errorf("duplicate key '%s'", key)
	}
	r.rereads.named(m, key, r.spelling(mv.Key))
	r.rereads.push(key)
	val, err := r.node(mv.Value, anchors)
	r.rereads.pop()
	if err != nil {
		return err
	}
	r.rereads.unmerged(m, key, val)
	m.Set(key, val)
	return nil
}

// spelling is a scalar key as its author wrote it, behind any `?`, tag,
// anchor or alias.
func (r *resolver) spelling(key ast.Node) string {
	for {
		switch x := key.(type) {
		case *ast.MappingKeyNode:
			key = x.Value
		case *ast.TagNode:
			key = x.Value
		case *ast.AnchorNode:
			key = x.Value
		case *ast.AliasNode:
			key = r.anchored[x.Value.GetToken().Value]
		default:
			return key.GetToken().Value
		}
	}
}

func scalarKeyString(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return x, true
	case int64:
		return strconv.FormatInt(x, 10), true
	case bool:
		if x {
			return "true", true
		}
		return "false", true
	case nil:
		return "", true
	case Date:
		return x.ISO, true
	default:
		return "", false
	}
}

// resolveScalar applies ruamel 1.2 resolution to one scalar node. Quoted and
// block scalars are strings regardless of content; plain scalars resolve via
// the resolver table shared with the emitter.
func (r *resolver) scalar(n ast.Node) (any, error) {
	tok := n.GetToken()
	switch tok.Type {
	case token.SingleQuoteType, token.DoubleQuoteType:
		return n.(interface{ GetValue() any }).(*ast.StringNode).Value, nil
	}
	if lit, ok := n.(*ast.LiteralNode); ok {
		return lit.Value.Value, nil
	}
	s := tok.Value
	if folded, ok := foldPlain(tok.Origin, s); ok {
		s = folded
	}
	r.rereads.scalar(tok, s)
	return ResolvePlainScalar(s), nil
}

// foldPlain folds a multi-line plain scalar from its source text the way the
// YAML spec does (and PyYAML and ruamel with it): white space around each line
// break is dropped, a single break folds to one space, and n blank lines keep
// n newlines. goccy gets this wrong once a continuation line starts with `-`:
// from there on it keeps the white space before each break, so `khub get`
// read a value khub itself had wrapped with a doubled space at the fold.
// It also keeps a trailing `# comment` inside the value.
//
// A single-line scalar keeps goccy's value (ok false). So does any source
// whose folded words are not goccy's words, or their prefix with only a
// `#` comment after it — the check that the token's Origin holds the scalar
// and nothing else.
func foldPlain(origin, value string) (string, bool) {
	src := strings.ReplaceAll(origin, "\r\n", "\n")
	src = strings.ReplaceAll(src, "\r", "\n")
	if !strings.Contains(strings.Trim(src, " \t\n"), "\n") {
		return "", false
	}
	var b strings.Builder
	blank, started := 0, false
	lines := strings.Split(src, "\n")
	for n, line := range lines {
		line = strings.Trim(line, " \t")
		comment := false
		for i := 0; i < len(line); i++ {
			if line[i] == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t') {
				line, comment = strings.TrimRight(line[:i], " \t"), true
				break
			}
		}
		switch {
		case line == "" && !started:
		case line == "":
			blank++
		default:
			if started {
				if blank == 0 {
					b.WriteByte(' ')
				} else {
					b.WriteString(strings.Repeat("\n", blank))
				}
			}
			b.WriteString(line)
			started, blank = true, 0
		}
		if comment {
			// A comment ends a plain scalar. Text on a later line is malformed
			// (PyYAML rejects it) and goccy kept it in the value; folding it
			// away would drop it silently, so goccy's value stands.
			if strings.TrimSpace(strings.Join(lines[n+1:], "")) != "" {
				return "", false
			}
			break
		}
	}
	folded := b.String()
	// goccy drops a tab inside the scalar (see lexYAML), so neither side counts one.
	want, got := strings.Fields(strings.ReplaceAll(folded, "\t", "")), strings.Fields(strings.ReplaceAll(value, "\t", ""))
	if len(want) == 0 || len(want) > len(got) {
		return "", false
	}
	for i := range want {
		if want[i] != got[i] {
			return "", false
		}
	}
	// goccy may only have more words when they are the comment it kept.
	if len(got) > len(want) && !strings.HasPrefix(got[len(want)], "#") {
		return "", false
	}
	return folded, true
}

// firstNonPrintable reports the first character PyYAML's Reader would reject.
// Its NON_PRINTABLE class allows tab, LF, CR, printable ASCII, NEL, and the
// usual Unicode ranges; everything else is an error.
func firstNonPrintable(s string) (pos int, ch rune, bad bool) {
	for i, r := range s {
		switch {
		case r == 0x09 || r == 0x0a || r == 0x0d:
		case r >= 0x20 && r <= 0x7e:
		case r == 0x85:
		case r >= 0xa0 && r <= 0xd7ff:
		case r >= 0xe000 && r <= 0xfffd:
		case r >= 0x10000 && r <= 0x10ffff:
		default:
			return i, r, true
		}
	}
	return 0, 0, false
}

var (
	pyBool11  = regexp.MustCompile(`^(?:yes|Yes|YES|no|No|NO|true|True|TRUE|false|False|FALSE|on|On|ON|off|Off|OFF)$`)
	pyInt11   = regexp.MustCompile(`^(?:[-+]?0b[0-1_]+|[-+]?0[0-7_]+|[-+]?(?:0|[1-9][0-9_]*)|[-+]?0x[0-9a-fA-F_]+|[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+)$`)
	pyFloat11 = regexp.MustCompile(`^(?:[-+]?(?:[0-9][0-9_]*)\.[0-9_]*(?:[eE][-+]?[0-9]+)?|\.[0-9_]+(?:[eE][-+]?[0-9]+)?|[-+]?[0-9][0-9_]*(?::[0-5]?[0-9])+\.[0-9_]*|[-+]?\.(?:inf|Inf|INF)|\.(?:nan|NaN|NAN))$`)
	pyTS11    = regexp.MustCompile(`^(?:[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]|[0-9][0-9][0-9][0-9]-[0-9][0-9]?-[0-9][0-9]?(?:[Tt]|[ 	]+)[0-9][0-9]?:[0-9][0-9]:[0-9][0-9](?:\.[0-9]*)?(?:[ 	]*(?:Z|[-+][0-9][0-9]?(?::[0-9][0-9])?))?)$`)
	sexa      = regexp.MustCompile(`^[-+]?[1-9][0-9_]*(?::[0-5]?[0-9])+$`)
)

// resolve11 types a plain scalar as YAML 1.1 (PyYAML) does. It differs from
// ResolvePlainScalar on yes/no/on/off, octals, sexagesimals and exponents
// without a dot. khub reads nothing by it: the emitter quotes what a 1.1
// reader would misread, and Rereads names what khub once read this way.
func resolve11(s string) any {
	switch s {
	case "~", "null", "Null", "NULL", "":
		return nil
	}
	if pyBool11.MatchString(s) {
		low := strings.ToLower(s)
		return low == "yes" || low == "true" || low == "on"
	}
	if pyInt11.MatchString(s) {
		if sexa.MatchString(s) {
			return parseSexagesimal(s)
		}
		return parseYAMLInt11(s)
	}
	if pyFloat11.MatchString(s) {
		return parseYAMLFloat(s)
	}
	if pyTS11.MatchString(s) {
		if len(s) == 10 && !strings.ContainsAny(s, "Tt :") {
			return Date{ISO: s}
		}
		return DateTime{ISO: s}
	}
	return s
}

var (
	underscoreLed = regexp.MustCompile(`^[-+]?_`)
	dotLedPower   = regexp.MustCompile(`^\.[0-9]+[eE][0-9]+$`)
)

// ResolvePlainScalar types a plain scalar as YAML 1.2: the core schema plus
// ruamel's timestamps, `0b` integers and `_` between digits. It departs from
// ruamel twice, on the core schema's side: `_1` is text and `.5e3` a number.
// The emitter quotes a string of either form, so neither changes what khub
// writes. `-.5e3` stays text, as ruamel reads it, because the emitter writes
// that string plain.
func ResolvePlainScalar(s string) any {
	switch {
	case underscoreLed.MatchString(s):
		return s
	case dotLedPower.MatchString(s):
		return parseYAMLFloat(s)
	}
	return resolveRuamel(s)
}

// resolveRuamel types a plain scalar by the table the emitter quotes against.
func resolveRuamel(s string) any {
	switch s {
	case "~", "null", "Null", "NULL", "":
		return nil
	case "true", "True", "TRUE":
		return true
	case "false", "False", "FALSE":
		return false
	}
	if resolvers[2].MatchString(s) { // int
		return parseYAMLInt(s)
	}
	if resolvers[1].MatchString(s) { // float
		return parseYAMLFloat(s)
	}
	if resolvers[5].MatchString(s) { // timestamp
		if len(s) == 10 {
			return Date{ISO: s}
		}
		return DateTime{ISO: s}
	}
	return s
}

// parseYAMLInt11: PyYAML 1.1 — a leading 0 means octal (017 == 15).
func parseYAMLInt11(s string) any {
	t := strings.ReplaceAll(s, "_", "")
	neg := strings.HasPrefix(t, "-")
	t = strings.TrimLeft(t, "+-")
	base := 10
	switch {
	case strings.HasPrefix(t, "0b"):
		t, base = t[2:], 2
	case strings.HasPrefix(t, "0x"):
		t, base = t[2:], 16
	case len(t) > 1 && strings.HasPrefix(t, "0"):
		t, base = t[1:], 8
	}
	if n, err := strconv.ParseInt(t, base, 64); err == nil {
		if neg {
			n = -n
		}
		return n
	}
	return bigInt(s, t, base, neg)
}

// bigInt is an integer past int64, parsed in its base and carried as the
// decimal literal Python's unbounded int would print. Digits the base does
// not hold stay the string the scalar was.
func bigInt(s, digits string, base int, neg bool) any {
	n, ok := new(big.Int).SetString(digits, base)
	if !ok {
		return s
	}
	if neg {
		n.Neg(n)
	}
	return BigInt{Literal: n.String()}
}

func parseSexagesimal(s string) any {
	t := strings.ReplaceAll(s, "_", "")
	neg := strings.HasPrefix(t, "-")
	t = strings.TrimLeft(t, "+-")
	var total int64
	for _, part := range strings.Split(t, ":") {
		n, _ := strconv.ParseInt(part, 10, 64)
		total = total*60 + n
	}
	if neg {
		total = -total
	}
	return total
}

func parseYAMLInt(s string) any {
	t := strings.ReplaceAll(s, "_", "")
	neg := strings.HasPrefix(t, "-")
	t = strings.TrimLeft(t, "+-")
	base := 10
	switch {
	case strings.HasPrefix(t, "0b"):
		t, base = t[2:], 2
	case strings.HasPrefix(t, "0o"):
		t, base = t[2:], 8
	case strings.HasPrefix(t, "0x"):
		t, base = t[2:], 16
	}
	if t == "" {
		// The 1.2 int pattern admits `_` and `0x_`: no digit at all once the
		// separators go. ruamel raises on those; khub cannot raise from a
		// resolver, and an empty integer literal would emit as nothing and load
		// back as null (found by FuzzEmitRoundTrip). It stays the string it is.
		return s
	}
	if n, err := strconv.ParseInt(t, base, 64); err == nil {
		if neg {
			n = -n
		}
		return n
	}
	return bigInt(s, t, base, neg)
}

func parseYAMLFloat(s string) float64 {
	t := strings.ReplaceAll(s, "_", "")
	low := strings.ToLower(strings.TrimLeft(t, "+-"))
	switch low {
	case ".inf":
		if strings.HasPrefix(t, "-") {
			f, _ := strconv.ParseFloat("-Inf", 64)
			return f
		}
		f, _ := strconv.ParseFloat("+Inf", 64)
		return f
	case ".nan":
		f, _ := strconv.ParseFloat("NaN", 64)
		return f
	}
	f, _ := strconv.ParseFloat(t, 64)
	return f
}
