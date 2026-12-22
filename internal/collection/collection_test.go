package collection

import (
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

func datasets() *schema.ResolvedType {
	path := "semantic.yaml"
	rt := &schema.ResolvedType{Name: "dataset"}
	rt.Storage.Layout, rt.Storage.Fmt, rt.Storage.Path, rt.Storage.Rows = schema.LayoutCollection, "ossie", &path, "datasets"
	return rt
}

// A model file may hold more YAML documents after the model. khub reads the
// first, and an edit keeps the rest byte for byte.
func TestRenderKeepsLaterDocuments(t *testing.T) {
	const rest = "---\n# not khub's\nversion:   other\n"
	doc, err := Load("version: 0.3.0.dev0\nname: m\ndatasets:\n- name: orders # raw\n  source: a\n"+rest, datasets())
	if err != nil {
		t.Fatal(err)
	}
	v, _ := doc.Rows(datasets()).Get("orders")
	v.(*omap.Map).Set("source", "b")
	out, reemitted, err := doc.Render()
	if err != nil {
		t.Fatal(err)
	}
	if want := "version: 0.3.0.dev0\nname: m\ndatasets:\n- name: orders # raw\n  source: b\n" + rest; out != want || reemitted {
		t.Errorf("reemitted=%v, got:\n%s", reemitted, out)
	}
}

// A change only a re-emit can write refuses there, since a re-emit writes the
// first document alone.
func TestRenderRefusesToDropLaterDocuments(t *testing.T) {
	const model = "{version: 0.3.0.dev0, name: m, datasets: [{name: orders, source: a}]}\n"
	edit := func(text string) (string, bool, error) {
		doc, err := Load(text, datasets())
		if err != nil {
			t.Fatal(err)
		}
		v, _ := doc.Rows(datasets()).Get("orders")
		v.(*omap.Map).Set("description", "Paid orders")
		return doc.Render()
	}
	if out, reemitted, err := edit(model); err != nil || !reemitted || !strings.Contains(out, "Paid orders") {
		t.Fatalf("one document: reemitted=%v err=%v\n%s", reemitted, err, out)
	}
	if _, _, err := edit(model + "---\nz: 1\n"); !errs.IsMultipleDocuments(err) {
		t.Errorf("two documents: err = %v, want the refusal", err)
	}
}
