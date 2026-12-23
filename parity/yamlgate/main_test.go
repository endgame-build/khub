package main

import "testing"

func TestOneValueReplaced(t *testing.T) {
	const folded = "items:\n  - name: a\n    text: >-\n      one\n      two\n    # note\n    other: x\n"
	for _, c := range []struct {
		name, src, got string
		ok             bool
	}{
		{"one line", "- a: x\n  b: y\n", "- a: new\n  b: y\n", true},
		{"folded value", folded, "items:\n  - name: a\n    text: new\n    # note\n    other: x\n", true},
		{"a comment lost", folded, "items:\n  - name: a\n    text: new\n    other: x\n", false},
		{"a neighbor lost", folded, "items:\n  - name: a\n    text: new\n    # note\n", false},
		{"a neighbor changed", "- a: x\n  b: y\n", "- a: new\n  b: z\n", false},
		{"a line added", "- a: x\n", "- a: new\n  c: z\n", false},
		{"nothing changed", "- a: x\n", "- a: x\n", false},
	} {
		if d := oneValueReplaced(c.src, c.got, "new"); (d == "") != c.ok {
			t.Errorf("%s: %q", c.name, d)
		}
	}
}

func TestItemEditGateTakesAFoldedValue(t *testing.T) {
	if v, d, n := itemEditGate("items:\n  - name: a\n    text: >-\n      one\n      two\n    other: x\n"); v != "ok" || n == 0 {
		t.Errorf("T8 = %s %s over %d splices", v, d, n)
	}
}
