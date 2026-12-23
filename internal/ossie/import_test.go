package ossie

import (
	"slices"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

func item(kv ...any) *omap.Map {
	m := omap.New()
	for i := 0; i < len(kv); i += 2 {
		m.Set(kv[i].(string), kv[i+1])
	}
	return m
}

func khubEntry(kv ...any) *omap.Map {
	return item("vendor_name", Vendor, "data", item(kv...))
}

func TestMergeTakesIncomingKeysAndKeepsKhubBlock(t *testing.T) {
	other := item("vendor_name", "ACME", "data", item("x", 1))
	existing := item("name", "orders", "source", "old", "description", "gone",
		"nonportable_extensions", []any{khubEntry("status", "stable")})
	incoming := item("name", "orders", "source", "new",
		"nonportable_extensions", []any{other, khubEntry("status", "draft")})
	got, ignored, err := Merge("datasets", existing, incoming)
	if err != nil {
		t.Fatal(err)
	}
	if !ignored {
		t.Error("the incoming KHUB entry was not reported as ignored")
	}
	if v, _ := got.Get("source"); v != "new" {
		t.Errorf("source = %v, want the incoming value", v)
	}
	if has(got, "description") {
		t.Error("a key the input omits was kept")
	}
	exts, _ := got.Get("nonportable_extensions")
	list := exts.([]any)
	if len(list) != 2 || list[0] != other {
		t.Fatalf("extensions = %v, want ACME's entry then khub's", list)
	}
	data, _ := list[1].(*omap.Map).Get("data")
	if s, _ := data.(*omap.Map).Get("status"); s != "stable" {
		t.Errorf("khub's block came from the input: status = %v", s)
	}
}

func TestMergeNewItemDropsIncomingKhubBlock(t *testing.T) {
	got, ignored, err := Merge("metrics", nil, item("name", "revenue",
		"expression", item("sql", "SUM(orders.amount)"),
		"nonportable_extensions", []any{khubEntry("status", "stable")}))
	if err != nil || !ignored {
		t.Fatalf("err = %v, ignored = %v", err, ignored)
	}
	if has(got, "nonportable_extensions") {
		t.Errorf("the input's KHUB entry was kept: %v", got.Keys())
	}
}

func TestMergeRefusesKhubFieldTheInputCarries(t *testing.T) {
	existing := item("name", "orders", "source", "s", "nonportable_extensions", []any{khubEntry("owner", "ana")})
	if _, _, err := Merge("datasets", existing, item("name", "orders", "source", "s", "owner", "bo")); err == nil {
		t.Error("a khub field the incoming item carries itself was merged")
	}
}

func TestQualifiedNames(t *testing.T) {
	for _, c := range []struct {
		expr any
		want []string
	}{
		{"SUM(orders.amount) / COUNT(DISTINCT customers.id) * 100", []string{"orders", "customers"}},
		{`SUM("Orders".amount) + sales.public.x - 'a.b'`, []string{"Orders", "sales"}},
		{item("sql", "orders.amount > 1.5", "dialects", []any{
			item("dialect", "ANSI_SQL", "expression", "refunds.total"),
		}), []string{"orders", "refunds"}},
		{"COUNT(*)", nil},
		{item("dialects", "not a list"), nil},
		{"unterminated 'quote orders.x", nil},
		{"SUM(orders.amount) -- customers.id", []string{"orders"}},
		{"-- it's customers.id\nSUM(orders.amount)", []string{"orders"}},
		{"/* it's customers.id */ SUM(orders.amount) /* refunds.x", []string{"orders"}},
		{"orders.amount - refunds.total / customers.n", []string{"orders", "refunds", "customers"}},
		{"'-- not a comment' || orders.x", []string{"orders"}},
	} {
		var got []string
		for _, n := range QualifiedNames(c.expr) {
			got = append(got, n.Text)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("QualifiedNames(%v) = %v, want %v", c.expr, got, c.want)
		}
	}
}

func TestTemplateKeepsPriorOrderAndTheInputsKeys(t *testing.T) {
	prior := item("name", "orders", "description", "old", "source", "s",
		"nonportable_extensions", []any{khubEntry("status", "stable")})
	merged := item("name", "orders", "source", "t", "owner", "logistics", "description", "new",
		"nonportable_extensions", []any{item("vendor_name", "ACME", "data", item())})
	got := Template(prior, merged)
	if want := []string{"name", "description", "source", "nonportable_extensions", "owner"}; !slices.Equal(got.Keys(), want) {
		t.Errorf("keys = %v, want %v", got.Keys(), want)
	}
	if v, _ := got.Get("description"); v != "new" {
		t.Errorf("description = %v, want merged's", v)
	}
	if v, _ := got.Get("nonportable_extensions"); !isKhub(v.([]any)[0]) {
		t.Error("the template lost prior's extensions, which place khub's entry")
	}
	rec := item("source", "t", "owner", "logistics", "status", "draft")
	back, err := Unproject(Datasets, "orders", rec, Template(nil, item("name", "orders", "source", "t", "owner", "logistics")))
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := back.Get("owner"); v != "logistics" {
		t.Errorf("a new item's own key left the item: %v", back.Keys())
	}
}

func TestChanged(t *testing.T) {
	prior := item("name", "orders", "source", "s", "description", "d",
		"nonportable_extensions", []any{khubEntry("status", "stable")})
	merged := item("name", "orders", "source", "s", "primary_key", []any{"id"},
		"nonportable_extensions", []any{khubEntry("status", "draft")})
	if got, want := Changed(prior, merged), []string{"description", "primary_key"}; !slices.Equal(got, want) {
		t.Errorf("Changed = %v, want %v", got, want)
	}
	if got := Changed(prior, prior); len(got) != 0 {
		t.Errorf("an item changed against itself: %v", got)
	}
}
