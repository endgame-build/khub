package canon

import "testing"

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
