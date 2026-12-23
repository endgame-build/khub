package ossie

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

func loadModel(tb testing.TB, text string) *omap.Map {
	tb.Helper()
	doc, nonMap, err := canon.LoadDocMap(text)
	if err != nil || nonMap != nil {
		tb.Fatalf("load: %v", err)
	}
	return doc
}

// roundTrip holds Unproject(Project(item), item) == item for every item of
// every list khub reads.
func roundTrip(tb testing.TB, doc *omap.Map) {
	tb.Helper()
	for _, list := range Lists {
		v, _ := doc.Get(list)
		items, _ := v.([]any)
		for _, it := range items {
			item := it.(*omap.Map)
			name, rec := Project(item)
			back, err := Unproject(list, name, rec, item)
			if err != nil {
				tb.Fatalf("%s '%s': %v", list, name, err)
			}
			if !canon.EqualValues(back, item) {
				a, _ := canon.DumpRT(item)
				b, _ := canon.DumpRT(back)
				tb.Fatalf("%s '%s' did not read back:\n%s\n---\n%s", list, name, a, b)
			}
		}
	}
}

func TestProjectRoundTripsTheCorpus(t *testing.T) {
	files, _ := filepath.Glob("../../parity/corpus/ossie-model/*.yaml")
	if len(files) == 0 {
		t.Fatal("no Ossie model corpus")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		doc := loadModel(t, canon.NormalizeNewlines(string(raw)))
		if err := CheckModel(doc); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		roundTrip(t, doc)
	}
}

func FuzzProjectRoundTrip(f *testing.F) {
	files, _ := filepath.Glob("../../parity/corpus/ossie-model/*.yaml")
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		f.Add(string(raw))
	}
	f.Fuzz(func(t *testing.T, text string) {
		doc, nonMap, err := canon.LoadDocMap(text)
		if err != nil || nonMap != nil || doc == nil || CheckModel(doc) != nil {
			return
		}
		roundTrip(t, doc)
	})
}

// The tables khub reads by match the vendored Ossie schema, so an upstream
// change to a list's keys fails here rather than drifting.
func TestKeyTablesMatchTheSchema(t *testing.T) {
	raw, err := os.ReadFile("ossietest/testdata/ossie-0.3.0.dev0/ossie-schema.json")
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Defs       map[string]struct {
			Properties map[string]json.RawMessage `json:"properties"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]json.RawMessage) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(s []string) []string { s = slices.Clone(s); slices.Sort(s); return s }
	if got, want := sorted(ModelKeys), keys(schema.Properties); !slices.Equal(got, want) {
		t.Errorf("model keys %v, schema %v", got, want)
	}
	for list, def := range map[string]string{"datasets": "Dataset", "metrics": "Metric", "relationships": "Relationship"} {
		if got, want := sorted(ItemKeys[list]), keys(schema.Defs[def].Properties); !slices.Equal(got, want) {
			t.Errorf("%s keys %v, schema %v", list, got, want)
		}
	}
}

func TestUnprojectANewItem(t *testing.T) {
	rec := omap.New()
	rec.Set("status", "draft")
	rec.Set("source", "sales.public.orders")
	rec.Set("aliases", []any{"purchases"})
	item, err := Unproject("datasets", "orders", rec, nil)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := canon.DumpRT(item)
	want := "name: orders\nsource: sales.public.orders\nai_context:\n  synonyms:\n  - purchases\n" +
		"nonportable_extensions:\n- vendor_name: KHUB\n  data:\n    status: draft\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestUnprojectAJoin(t *testing.T) {
	rec := omap.New()
	rec.Set("from", "dataset/orders")
	rec.Set("to", "customers")
	rec.Set("description", "Each order's customer.")
	item, err := Unproject("relationships", "orders_to_customers", rec, nil)
	if err != nil {
		t.Fatal(err)
	}
	from, _ := item.Get("from")
	ext, _ := item.Get("nonportable_extensions")
	data, _ := ext.([]any)[0].(*omap.Map).Get("data")
	desc, _ := data.(*omap.Map).Get("description")
	if from != "orders" || desc != "Each order's customer." {
		t.Fatalf("from %v, description in khub's entry %v", from, desc)
	}
}

func TestUnprojectDropsAClearedContext(t *testing.T) {
	for _, c := range []struct {
		prior any
		held  bool
	}{
		{"Every order.", false},
		{item("instructions", "hi"), false},
		{nil, true}, // a null the file already holds stays as written
	} {
		prior := item("name", "orders", "source", "s", "ai_context", c.prior)
		out, err := Unproject(Datasets, "orders", item("source", "s", "ai_context", nil), prior)
		if err != nil {
			t.Fatal(err)
		}
		if has(out, "ai_context") != c.held {
			t.Errorf("ai_context %v cleared: keys = %v", c.prior, out.Keys())
		}
	}
}

func TestUnprojectRefusesAliasesOnTextContext(t *testing.T) {
	rec := omap.New()
	rec.Set("ai_context", "Every order.")
	rec.Set("aliases", []any{"purchases"})
	if _, err := Unproject("datasets", "orders", rec, nil); !errors.Is(err, errAliasesOnText) {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckModelRefuses(t *testing.T) {
	for name, tc := range map[string]struct{ text, want string }{
		"version":   {"version: 0.1.1\nname: m\ndatasets: []\n", "version 0.1.1"},
		"root key":  {"version: 0.3.0.dev0\nname: m\nsemantic_model: []\n", "'semantic_model'"},
		"no name":   {"version: 0.3.0.dev0\nname: m\ndatasets:\n- source: s\n", "no name"},
		"slash":     {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: a/b\n", "'/'"},
		"case":      {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: Orders\n- name: orders\n", "without case"},
		"sigma":     {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: σ\n- name: ς\n", "without case"},
		"two khub":  {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: a\n  nonportable_extensions:\n  - {vendor_name: KHUB, data: {}}\n  - {vendor_name: KHUB, data: {}}\n", "two KHUB"},
		"collision": {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: a\n  nonportable_extensions:\n  - {vendor_name: KHUB, data: {source: x}}\n", "'source'"},
		"body":      {"version: 0.3.0.dev0\nname: m\ndatasets:\n- name: a\nmetrics:\n- name: b\n  nonportable_extensions:\n  - {vendor_name: KHUB, data: {body: 42}}\n", "metrics 'b': its 'body' is not text"},
	} {
		err := CheckModel(loadModel(t, tc.text))
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want it to name %s", name, err, tc.want)
		}
	}
}
