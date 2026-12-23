package main

import (
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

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

func TestFlowItemReadsTheItemsOwnStyle(t *testing.T) {
	const src = `anchors: &a x
items:
  - name: orders
    source: s
  - {name: customers, source: t}
  - {name: refunds,
     source: u}
  - {name: aliased, source: *a}
  - {}
`
	doc, _, err := canon.LoadDocMap(src)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{false, true, true, true, true} {
		item := doc.Value("items").([]any)[i].(*omap.Map)
		if got := flowItem(src, item); got != want {
			t.Errorf("item %d %v: flow = %v, want %v", i, item.Keys(), got, want)
		}
	}
}

func TestFlowListReadsTheListsOwnStyle(t *testing.T) {
	const src = `a:
  items: [{name: x}, {name: y}]
b:
  items:
    - name: x
    - name: z
c:
  items: [{name: p},
    {name: q}]
`
	doc, _, err := canon.LoadDocMap(src)
	if err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]bool{"a": true, "b": false, "c": true} {
		list := doc.Value(k).(*omap.Map).Value("items").([]any)
		if got := flowList(src, "items", list); got != want {
			t.Errorf("%s.items: flow = %v, want %v", k, got, want)
		}
	}
}
