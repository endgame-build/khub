package canon

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/lexer"

	"github.com/endgame-build/khub/internal/omap"
)

// A plain scalar goccy misreads loads as YAML 1.2 reads it, in both modes, and
// an edit beside it leaves its bytes alone.
func TestLexRepairsPlainScalars(t *testing.T) {
	for _, c := range []struct{ doc, want string }{
		{"a<<: 1\n", `{"a<<": 1}`},
		{"a<<:\n  b: 1\nc: 2\n", `{"a<<": {"b": 1}, "c": 2}`},
		{"x:\n  é <<: {b: 1}\n  c: 2\n", `{"x": {"\u00e9 <<": {"b": 1}, "c": 2}}`},
		{"x: {a<<: 1, b: 2}\n", `{"x": {"a<<": 1, "b": 2}}`},
		{"l:\n- a<<: 1\n  b: 2\n", `{"l": [{"a<<": 1, "b": 2}]}`},
		{"a: b\tc\n", `{"a": "b\tc"}`},
		{"a\tb: 1\n", `{"a\tb": 1}`},
		{"a\t<<: 1\nb: 2\n", `{"a\t<<": 1, "b": 2}`},
		{"a: 1\t2\n", `{"a": "1\t2"}`},
		{"a: b\tc\t# note\n", `{"a": "b\tc"}`},
		{"a: b\tc\n  - d\n", `{"a": "b\tc - d"}`},
		{"a: |\n  b\tc\n", `{"a": "b\tc\n"}`},
		// After a `<<` key or a block scalar goccy keeps, and counts, one tab.
		{"k<<: 1\nx\t\ty: 1\n", `{"k<<": 1, "x\t\ty": 1}`},
		{"a: |\n  t\nx\t\ty: v\n", `{"a": "t\n", "x\t\ty": "v"}`},
		{"k<<: v\nx\ty<<: v\n", `{"k<<": "v", "x\ty<<": "v"}`},
		{"a: |\n  t\nx\t\ty<<: v\n", `{"a": "t\n", "x\t\ty<<": "v"}`},
		{"r:\n  k<<: v\n  x\ty<<: v\n  z: 1\n", `{"r": {"k<<": "v", "x\ty<<": "v", "z": 1}}`},
		{"l:\n- k<<: 1\n  x\t\té\ty<<: 1\n  z: 2\n", `{"l": [{"k<<": 1, "x\t\t\u00e9\ty<<": 1, "z": 2}]}`},
		// A key whose tab stands between two `<` is no merge key.
		{"<\t<: {x: 1}\nother<<: 2\n", `{"<\t<": {"x": 1}, "other<<": 2}`},
		{"<\t<: {x: 1}\n", `{"<\t<": {"x": 1}}`},
		// A block scalar's text keeps the tabs its lines start and end with.
		{"a: |-\n  \tb\tc\t\nd: 1\n", `{"a": "\tb\tc\t", "d": 1}`},
		{"a:\t'b\tc'\n", `{"a": "b\tc"}`},
	} {
		for _, mode := range []ResolveMode{Mode12, Mode11} {
			m, _, err := LoadDocMap(c.doc, mode)
			if err != nil {
				t.Errorf("%q mode %d: %v", c.doc, mode, err)
				continue
			}
			got, err := EncodeCLI(m)
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Errorf("%q mode %d: read %s, want %s", c.doc, mode, got, c.want)
			}
			grown := renamedKey(m, "", "")
			grown.Set("added", "x")
			out, err := SpliceMapping([]byte(c.doc), grown, mode)
			if err != nil || string(out) != c.doc+"added: x\n" {
				t.Errorf("%q mode %d: splice gave %q, %v", c.doc, mode, out, err)
			}
		}
	}
}

// An escape in a double-quoted scalar keeps its own character, whichever one
// stands in for `<` while goccy lexes.
func TestLexKeepsAnEscapedMask(t *testing.T) {
	for escaped, want := range map[string]string{
		`\uFFFE<`:                   "\ufffe<",
		`\uFFFE`:                    "\ufffe",
		`<\U0000fffe<\uffff<<`:      "<\ufffe<\uffff<<",
		`\uFFFE\uFFFF\ud800\udc00<`: "\ufffe\uffff\U00010000<",
		`\uFFFE\\<`:                 "\ufffe\\<",
		`\u003<`:                    "<", // malformed, read as goccy reads it
	} {
		doc := "k<<: x\nv: \"" + escaped + "\"\n"
		m, _, err := LoadDocMap(doc, Mode12)
		if err != nil {
			t.Errorf("%q: %v", doc, err)
			continue
		}
		if v, _ := m.Get("v"); v != want {
			t.Errorf("%q: v = %+q, want %+q", doc, v, want)
		}
	}
}

// What the emitter writes for a key that ends in `<<` reads back.
func TestKeyEndingInMergeIndicatorRoundTrips(t *testing.T) {
	for _, key := range []string{"note<<", "<<", "a <<", "a\t<<"} {
		out, err := DumpRT(oneKey(key, "x"))
		if err != nil {
			t.Fatal(err)
		}
		back, err := LoadDoc(out)
		if err != nil || !equalValue(back, oneKey(key, "x")) {
			t.Errorf("%q written as %q read back as %v, %v", key, out, back, err)
		}
	}
}

// An edit, a rename, a delete and a token edit of a repaired key touch that
// key alone, whatever tab or multibyte prefix shifted its position.
func TestSpliceOpsOnRepairedKeys(t *testing.T) {
	const head, tail = "# head\nfirst:  'x'   # keep\n", "last: [ 1,2 ]  # tail\n"
	for _, key := range []string{"a<<", "é <<", "日本 <<", "a\t<<", "é\t日\t<<", "a\tb"} {
		pair := key + ": one  # note\n"
		src := head + pair + tail
		read := func() *omap.Map {
			m, _, err := LoadDocMap(src, Mode12)
			if err != nil {
				t.Fatalf("%q: %v", key, err)
			}
			return m
		}
		check := func(op, got string, err error, want string) {
			t.Helper()
			if err != nil || got != want {
				t.Errorf("%s %q: err %v\n got %q\nwant %q", op, key, err, got, want)
			}
		}
		edited := read()
		edited.Set(key, "two")
		out, err := SpliceMapping([]byte(src), edited, Mode12)
		check("edit", string(out), err, head+key+": two  # note\n"+tail)

		out, err = SpliceMapping([]byte(src), renamedKey(read(), key, "plain"), Mode12, Rename{Path: []string{key}, To: "plain"})
		check("rename", string(out), err, head+"plain: one  # note\n"+tail)

		out, err = SpliceMapping([]byte(src), withoutKey(read(), key), Mode12)
		check("delete", string(out), err, head+tail)

		text, err := EditTokens(src, []TokenEdit{{Path: []string{key}, Old: "one", New: "two", Want: "two"}})
		check("token edit of the value", text, err, head+key+": two  # note\n"+tail)

		text, err = EditTokens(src, []TokenEdit{{Path: []string{key}, Key: true, Old: key, New: "plain", Want: "plain"}})
		check("token edit of the key", text, err, head+"plain: one  # note\n"+tail)

		// Nested, where the key's column decides the block it belongs to.
		src = "row:\n  " + pair + "  k: 1\n" + tail
		nested := read()
		row, _ := nested.Get("row")
		row.(*omap.Map).Set(key, "two")
		out, err = SpliceMapping([]byte(src), nested, Mode12)
		check("nested edit", string(out), err, "row:\n  "+key+": two  # note\n  k: 1\n"+tail)
	}
}

// A long value under such a key is wrapped by the emitter, and the wrapped
// lines read back as that value.
func TestWrappedValueUnderARepairedKey(t *testing.T) {
	long := strings.Repeat("word ", 40) + "end"
	for _, key := range []string{"note<<", "a\t<<", "日本 <<"} {
		out, err := DumpRT(oneKey(key, long))
		if err != nil {
			t.Fatal(err)
		}
		back, err := LoadDoc(out)
		if err != nil || !equalValue(back, oneKey(key, long)) {
			t.Errorf("%q written as %q read back as %v, %v", key, out, back, err)
		}
	}
}

// Tabs and `<<` inside plain scalars are letters like any other: a document
// loads as its twin, which spells them with letters, does. T stands for a tab
// and Q for `<<`; a real `<<` is a merge key in both.
func TestLexMatchesAPlainTwin(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	keys := []string{"a", "xTy", "xTTy", "kQ", "é Q", "xTyQ", "xTTéTyQ", "日TTQ", "bTcTd", "<T<", "<TT<", "Q<", "<TQ", "<<"}
	vals := []string{"v", "1", "aTb", "aTbTTc # nTo", "'qTr'", `"q"`, "[aTb, 'c']", "{xTyQ: 1, zTTw: bTc}", "{<<: {mTn: 1}, k: 2}",
		"|\n@  tTu", "|-\n@  TtTTuT", "|-\n@  t\n@  u", "aTb\n@  cTTd", "aTb\n@  - cTd", "aQ", "<<", "<T<", "'Q'"}
	var gen func(indent string, depth int) string
	gen = func(indent string, depth int) string {
		var b strings.Builder
		for _, k := range r.Perm(len(keys))[:1+r.Intn(4)] {
			b.WriteString(indent + keys[k] + ":")
			nested := indent + "  "
			switch c := r.Intn(6); {
			case keys[k] == "<<":
				b.WriteString(" {pTq: 1}\n")
			case c == 0 && depth < 3:
				b.WriteString("\n" + gen(nested, depth+1))
			case c == 1 && depth < 3:
				b.WriteString("\n" + indent + "- " + strings.TrimPrefix(gen(nested, depth+1), nested))
			default:
				b.WriteString(" " + strings.ReplaceAll(vals[r.Intn(len(vals))], "@", indent) + "\n")
			}
		}
		return b.String()
	}
	for range 5000 {
		doc := gen("", 0)
		if r.Intn(4) == 0 {
			doc = strings.ReplaceAll(doc, "\n", "\r\n")
		}
		src := strings.NewReplacer("T", "\t", "Q", "<<").Replace(doc)
		twin := strings.NewReplacer("T", "_T_", "Q", "ZZ").Replace(doc)
		want, _, err := LoadDocMap(twin, Mode12)
		if err != nil {
			t.Fatalf("%q: %v", twin, err)
		}
		got, _, err := LoadDocMap(src, Mode12)
		if err != nil {
			t.Fatalf("%q: %v", src, err)
		}
		g, _ := EncodeCLI(got)
		w, _ := EncodeCLI(want)
		if w = strings.NewReplacer("_T_", `\t`, "ZZ", "<<").Replace(w); g != w {
			t.Fatalf("%q\n got %s\nwant %s", src, g, w)
		}
		if out, err := SpliceMapping([]byte(src), got, Mode12); err == nil && string(out) != src {
			t.Fatalf("%q: an edit of nothing gave %q", src, out)
		}
		// The twin holds nothing to repair, so its tokens are goccy's own.
		repaired := lexYAML(twin)
		for i, tk := range lexer.Tokenize(twin) {
			if ours := repaired[i]; ours.Type != tk.Type || ours.Value != tk.Value ||
				ours.Origin != tk.Origin || *ours.Position != *tk.Position {
				t.Fatalf("%q: token %d is %v, goccy's is %v", twin, i, ours, tk)
			}
		}
	}
}
