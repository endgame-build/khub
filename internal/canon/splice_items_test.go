package canon

import (
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

// model is an Ossie semantic model as people write one: comments above, inside
// and between items, flow mappings, and a vendor block.
const model = `version: 0.3.0.dev0
name: acme
# the datasets
datasets:
  - name: orders   # main table
    source: sales.public.orders
    description: One row per order.
    fields:
      - name: amount
        expression: {sql: amount}
  # customers next
  - name: customers
    source: sales.public.customers
metrics:
  - name: revenue
    expression: {sql: SUM(orders.amount)}
    nonportable_extensions:
      - vendor_name: KHUB
        data:
          status: draft
          verified:
            - {by: 'human:ana', rev: abc}
`

func loadModel(t *testing.T) *omap.Map {
	t.Helper()
	m, nonMap, err := LoadDocMap(model, Mode12)
	if err != nil || nonMap != nil {
		t.Fatalf("load: %v", err)
	}
	return m
}

func item(t *testing.T, m *omap.Map, list string, i int) *omap.Map {
	t.Helper()
	v, _ := m.Get(list)
	return v.([]any)[i].(*omap.Map)
}

func spliceModel(t *testing.T, want *omap.Map) string {
	t.Helper()
	out, err := SpliceMapping([]byte(model), want, Mode12)
	if err != nil {
		t.Fatalf("splice: %v", err)
	}
	return string(out)
}

// replaced returns model with each old run replaced by its new text, once.
func replaced(t *testing.T, pairs ...string) string {
	t.Helper()
	out := model
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(out, pairs[i]) != 1 {
			t.Fatalf("%q is not in the model exactly once", pairs[i])
		}
		out = strings.Replace(out, pairs[i], pairs[i+1], 1)
	}
	return out
}

func TestSpliceItemScalarEdit(t *testing.T) {
	want := loadModel(t)
	item(t, want, "datasets", 1).Set("source", "crm.public.customers")
	got := spliceModel(t, want)
	if exp := replaced(t, "sales.public.customers", "crm.public.customers"); got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

func TestSpliceItemKeyAdd(t *testing.T) {
	want := loadModel(t)
	item(t, want, "datasets", 1).Set("description", "One row per customer.")
	block := omap.New()
	block.Set("vendor_name", "KHUB")
	data := omap.New()
	data.Set("status", "draft")
	block.Set("data", data)
	item(t, want, "datasets", 0).Set("nonportable_extensions", []any{block})
	got := spliceModel(t, want)
	exp := replaced(t,
		"    source: sales.public.customers\n",
		"    source: sales.public.customers\n    description: One row per customer.\n",
		"        expression: {sql: amount}\n",
		"        expression: {sql: amount}\n    nonportable_extensions:\n    - vendor_name: KHUB\n      data:\n        status: draft\n")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

func TestSpliceItemPairDelete(t *testing.T) {
	want := loadModel(t)
	item(t, want, "datasets", 0).Delete("description")
	got := spliceModel(t, want)
	if exp := replaced(t, "    description: One row per order.\n", ""); got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

func TestSpliceItemNestedListAppend(t *testing.T) {
	want := loadModel(t)
	ext, _ := item(t, want, "metrics", 0).Get("nonportable_extensions")
	data, _ := ext.([]any)[0].(*omap.Map).Get("data")
	verified, _ := data.(*omap.Map).Get("verified")
	review := omap.New()
	review.Set("by", "human:bo")
	review.Set("rev", "def")
	data.(*omap.Map).Set("verified", append(verified.([]any), review))
	got := spliceModel(t, want)
	exp := replaced(t,
		"            - {by: 'human:ana', rev: abc}\n",
		"            - {by: 'human:ana', rev: abc}\n            - by: human:bo\n              rev: def\n")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

func TestSpliceItemDelete(t *testing.T) {
	want := loadModel(t)
	datasets, _ := want.Get("datasets")
	want.Set("datasets", datasets.([]any)[:1])
	got := spliceModel(t, want)
	exp := replaced(t, "  - name: customers\n    source: sales.public.customers\n", "")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

func TestSpliceItemAppend(t *testing.T) {
	want := loadModel(t)
	datasets, _ := want.Get("datasets")
	fresh := omap.New()
	fresh.Set("name", "refunds")
	fresh.Set("source", "sales.public.refunds")
	want.Set("datasets", append(datasets.([]any), fresh))
	got := spliceModel(t, want)
	exp := replaced(t,
		"    source: sales.public.customers\n",
		"    source: sales.public.customers\n  - name: refunds\n    source: sales.public.refunds\n")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

// An append to a list splices beside a key deleted from, and a key added to,
// the items it already holds.
func TestSpliceItemAppendBesideItemEdits(t *testing.T) {
	want := loadModel(t)
	item(t, want, "datasets", 0).Delete("description")
	item(t, want, "datasets", 1).Set("description", "One row per customer.")
	datasets, _ := want.Get("datasets")
	fresh := omap.New()
	fresh.Set("name", "refunds")
	fresh.Set("source", "sales.public.refunds")
	want.Set("datasets", append(datasets.([]any), fresh))
	got := spliceModel(t, want)
	exp := replaced(t,
		"    description: One row per order.\n", "",
		"    source: sales.public.customers\n",
		"    source: sales.public.customers\n    description: One row per customer.\n"+
			"  - name: refunds\n    source: sales.public.refunds\n")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}

// A key added to an item whose only key sits on its dash's line lands under
// it, at the key's column.
func TestSpliceItemKeyAddAfterDashLine(t *testing.T) {
	const src = "datasets:\n  - name: orders   # main\n  # next\n  - name: customers\n"
	want, _, err := LoadDocMap(src, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	item(t, want, "datasets", 0).Set("source", "sales.public.orders")
	out, err := SpliceMapping([]byte(src), want, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	exp := "datasets:\n  - name: orders   # main\n    source: sales.public.orders\n  # next\n  - name: customers\n"
	if string(out) != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", out, exp)
	}
}

// An item written as a flow mapping takes a new key by being rewritten whole,
// in block style; the items around it keep their bytes, comments included.
func TestSpliceFlowItemRewrittenAlone(t *testing.T) {
	const src = "datasets:\n  - {name: a, source: s.a}   # first\n  # between\n  - name: b   # second\n    source: s.b\n"
	want, _, err := LoadDocMap(src, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	item(t, want, "datasets", 0).Set("description", "A.")
	out, err := SpliceMapping([]byte(src), want, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	exp := "datasets:\n  - name: a\n    source: s.a\n    description: A.\n  # between\n  - name: b   # second\n    source: s.b\n"
	if string(out) != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", out, exp)
	}
}

// A CRLF document splices: its last line break is restored whole, so the
// untouched bytes survive and the new line ends as the others do.
func TestSpliceCRLF(t *testing.T) {
	const src = "datasets:\r\n  - name: a\r\n    source: s.a\r\n"
	want, _, err := LoadDocMap(src, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	item(t, want, "datasets", 0).Set("description", "First.")
	out, err := SpliceMapping([]byte(src), want, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	if exp := src + "    description: First.\r\n"; string(out) != exp {
		t.Fatalf("got %q, want %q", out, exp)
	}
}

// An edit inside one item and an append to its list in one write: the
// existing items keep their lines.
func TestSpliceItemEditAndAppend(t *testing.T) {
	want := loadModel(t)
	item(t, want, "datasets", 0).Set("source", "sales.v2.orders")
	datasets, _ := want.Get("datasets")
	fresh := omap.New()
	fresh.Set("name", "refunds")
	fresh.Set("source", "sales.public.refunds")
	want.Set("datasets", append(datasets.([]any), fresh))
	got := spliceModel(t, want)
	exp := replaced(t,
		"sales.public.orders", "sales.v2.orders",
		"    source: sales.public.customers\n",
		"    source: sales.public.customers\n  - name: refunds\n    source: sales.public.refunds\n")
	if got != exp {
		t.Fatalf("got:\n%s\nwant:\n%s", got, exp)
	}
}
