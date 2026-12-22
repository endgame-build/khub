package canon

import (
	"testing"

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
