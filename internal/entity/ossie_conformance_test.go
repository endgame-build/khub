package entity

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/ossie/ossietest"
)

// Every write khub makes to an Apache Ossie semantic model leaves a document
// the upstream schema accepts: the model is shared with other tools, so a
// khub write must never be the one that breaks it.
func TestOssieModelStaysValid(t *testing.T) {
	root := newWSFrom(t, "preset-semantic", "../../parity/corpus")
	model := filepath.Join(root, "semantic.yaml")
	raw, err := os.ReadFile("../../parity/corpus/ossie-model/acme.yaml")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, model, string(raw))
	valid := func(step string) {
		t.Helper()
		doc, nonMap, err := canon.LoadDocMap(readFile(t, model), canon.Mode12)
		if err != nil || nonMap != nil {
			t.Fatalf("%s: the model does not load: %v", step, err)
		}
		js, err := canon.EncodeDisk(doc)
		if err != nil {
			t.Fatal(err)
		}
		t.Run(step, func(t *testing.T) { ossietest.Model(t, js) })
	}
	must := func(step string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		valid(step)
	}
	valid("as written")
	_, err = Verify(root, "metric/revenue", "human:ana", "", nil)
	must("verify", err)
	_, err = Update(root, "dataset/customers", UpdateOpts{Fields: kv("description", "One row per customer.")})
	must("edit", err)
	_, err = Update(root, "join/refunds_to_orders", UpdateOpts{Fields: kv("to", "customers")})
	must("edit a reference", err)
	_, err = Link(root, "metric/order_count", "computed_over", "dataset/orders", "", false)
	must("link", err)
	_, err = Unlink(root, "metric/revenue", "computed_over", "dataset/orders", "", false)
	must("unlink", err)
	_, err = Create(root, "dataset", CreateOpts{ID: "returns", Fields: kv("source", "sales.public.returns", "aliases", []any{"sent back"})})
	must("add a dataset", err)
	_, err = Create(root, "metric", CreateOpts{ID: "return_count", Fields: kv("expression", "COUNT(returns.id)")})
	must("add a metric", err)
	_, err = Create(root, "join", CreateOpts{ID: "returns_to_orders", Fields: kv(
		"from", "returns", "to", "orders", "from_columns", []any{"order_id"}, "to_columns", []any{"order_id"})})
	must("add a join", err)
	_, err = Delete(root, "metric/order_count", true, false)
	must("remove", err)
	input := filepath.Join(t.TempDir(), "upstream.yaml")
	writeFile(t, input, upstreamModel)
	_, err = ImportModel(root, input, "", false)
	must("import", err)
}
