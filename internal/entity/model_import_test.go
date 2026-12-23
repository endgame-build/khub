package entity

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/ossie"
)

const upstreamModel = `version: 0.3.0.dev0
name: upstream
datasets:
  - name: orders
    source: warehouse.orders
    primary_key: [order_id]
  - name: Customers
    source: warehouse.customers
  - name: shipments
    source: warehouse.shipments
    nonportable_extensions:
      - vendor_name: KHUB
        data: {status: stable}
relationships:
  - name: shipments_to_orders
    from: shipments
    to: orders
    from_columns: [order_id]
    to_columns: [order_id]
  - name: ghost_join
    from: ghosts
    to: orders
    from_columns: [a]
    to_columns: [b]
metrics:
  - name: order_count
    expression: {sql: COUNT(orders.order_id)}
  - name: shipped
    expression: {sql: COUNT(shipments.id) + COUNT(ghosts.id)}
`

// looseModel is upstreamModel with what a tool may write beyond Ossie: a key
// the specification does not define, a description on a join, and an
// expression as text. Import keeps each where the input put it.
var looseModel = strings.NewReplacer(
	"    source: warehouse.shipments\n", "    source: warehouse.shipments\n    owner: logistics\n",
	"    to: orders\n    from_columns: [order_id]", "    to: orders\n    description: Each shipment belongs to one order.\n    from_columns: [order_id]",
).Replace(upstreamModel) + "  - name: late\n    expression: COUNT(shipments.late_at)\n"

func TestImportModelMergesByName(t *testing.T) {
	root := newWSFrom(t, "preset-semantic", "../../parity/corpus")
	model := filepath.Join(root, "semantic.yaml")
	acme, err := os.ReadFile("../../parity/corpus/ossie-model/acme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, model, string(acme))
	input := filepath.Join(t.TempDir(), "upstream.yaml")
	writeFile(t, input, looseModel)

	dry, err := ImportModel(root, input, "", true)
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, model) != string(acme) {
		t.Fatal("a dry run wrote the model")
	}
	res, err := ImportModel(root, input, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(dry.Items) != len(res.Items) || len(dry.Skipped) != len(res.Skipped) {
		t.Errorf("the dry run planned %d/%d, the run did %d/%d",
			len(dry.Items), len(dry.Skipped), len(res.Items), len(res.Skipped))
	}

	got := map[string]string{}
	for _, it := range res.Items {
		got[it.ID] = it.Action
		if it.ID == "dataset/shipments" && !it.KhubIgnored {
			t.Error("the input's KHUB entry on shipments was not reported")
		}
		if it.ID == "dataset/orders" && !slices.Equal(it.Changed, []string{"source", "description", "ai_context", "fields"}) {
			t.Errorf("orders changed %v", it.Changed)
		}
	}
	want := map[string]string{
		"dataset/orders": "updated", "dataset/shipments": "added", "join/shipments_to_orders": "added",
		"metric/order_count": "updated", "metric/shipped": "added", "metric/late": "added",
	}
	for id, action := range want {
		if got[id] != action {
			t.Errorf("%s: %q, want %q", id, got[id], action)
		}
	}
	skipped := map[string]string{}
	for _, s := range res.Skipped {
		skipped[s.Kind+"/"+s.Name] = s.Reason
	}
	if skipped["datasets/Customers"] != "name_taken" || skipped["relationships/ghost_join"] != "unresolved_target" {
		t.Errorf("skipped = %v", skipped)
	}
	if res.LinkRelation != "computed_over" || res.LinksAdded != 3 {
		t.Errorf("links: %q, %d added; want computed_over, 3", res.LinkRelation, res.LinksAdded)
	}

	text := readFile(t, model)
	for _, s := range []string{
		"source: warehouse.orders", "rev: 3f9c2a41b07d", "# the datasets", "  # customers next\n", "- name: revenue",
		"- name: shipped", "status: draft", "\n    owner: logistics\n", "\n    description: Each shipment belongs to one order.\n",
		"\n    expression: COUNT(shipments.late_at)\n",
	} {
		if !strings.Contains(text, s) {
			t.Errorf("the model lacks %q:\n%s", s, text)
		}
	}
	for _, s := range []string{"One row per placed order.", "status: stable", "ghost_join"} {
		if strings.Contains(text, s) {
			t.Errorf("the model still holds %q:\n%s", s, text)
		}
	}
	if n := strings.Count(text, "computed_over:"); n != 4 {
		t.Errorf("%d metrics carry computed_over, want 4:\n%s", n, text)
	}
	again, err := ImportModel(root, input, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(again.Skipped) != len(res.Skipped) {
		t.Errorf("a second import skipped %v", again.Skipped)
	}
	for _, it := range again.Items {
		if it.Action != "unchanged" {
			t.Errorf("a second import changed %s (%s)", it.ID, it.Action)
		}
	}
	if readFile(t, model) != text {
		t.Error("a second import of the same model changed the file")
	}
}

func TestImportModelStartsAModel(t *testing.T) {
	root := newWSFrom(t, "preset-semantic", "../../parity/corpus")
	input := filepath.Join(t.TempDir(), "upstream.yaml")
	writeFile(t, input, upstreamModel)
	if _, err := ImportModel(root, input, "", false); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(root, "semantic.yaml"))
	if !strings.HasPrefix(text, "version: 0.3.0.dev0\nname: upstream\n") {
		t.Errorf("a new model does not take the input's root:\n%s", text)
	}
}

func TestReadModelRefuses(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"list.yaml":    "- a\n",
		"broken.yaml":  "version: [\n",
		"version.yaml": "version: 9\ndatasets: [{name: a, source: b}]\n",
	} {
		p := filepath.Join(dir, name)
		writeFile(t, p, text)
		_, err := ReadModel(p)
		if code := codeOf(err); code != "import_model_unreadable" {
			t.Errorf("%s: code %q (%v)", name, code, err)
		}
	}
	if code := codeOf(func() error { _, err := ReadModel(filepath.Join(dir, "none.yaml")); return err }()); code != "import_model_unreadable" {
		t.Errorf("a missing file: code %q", code)
	}
}

func codeOf(err error) string {
	var l *errs.Located
	if errors.As(err, &l) {
		return l.Code
	}
	return ""
}

// A model `import --ossie` reads is untrusted: it loads or refuses with
// import_model_unreadable, and every item it accepts merges, projects and
// names its datasets without a panic.
func FuzzModelImportRead(f *testing.F) {
	files, _ := filepath.Glob("../../parity/corpus/ossie-model/*.yaml")
	for _, file := range files {
		raw, _ := os.ReadFile(file)
		f.Add(string(raw))
	}
	f.Add(upstreamModel)
	f.Fuzz(func(t *testing.T, text string) {
		model, err := loadModel("m.yaml", text)
		if err != nil {
			if code := codeOf(err); code != "import_model_unreadable" {
				t.Fatalf("refused with %q: %v", code, err)
			}
			return
		}
		for _, list := range ossie.Lists {
			for _, it := range itemsOf(model, list) {
				if _, _, err := ossie.Merge(list, it, it); err != nil {
					t.Fatalf("%s: an accepted item does not merge onto itself: %v", list, err)
				}
				fresh, _, _ := ossie.Merge(list, nil, it)
				ossie.Project(fresh)
				expr, _ := it.Get("expression")
				ossie.QualifiedNames(expr)
			}
		}
	})
}

func TestImportModelWithoutTypesSaysWhy(t *testing.T) {
	root := newWSFrom(t, "preset-cells", "../../parity/corpus")
	input := filepath.Join(t.TempDir(), "upstream.yaml")
	writeFile(t, input, upstreamModel)
	res, err := ImportModel(root, input, "", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 0 || res.LinkRelation != "" || res.LinkNote == "" {
		t.Errorf("items %v, relation %q, note %q", res.Items, res.LinkRelation, res.LinkNote)
	}
	for _, s := range res.Skipped {
		if s.Reason != "unmapped_kind" {
			t.Errorf("%s/%s skipped as %s", s.Kind, s.Name, s.Reason)
		}
	}
}
