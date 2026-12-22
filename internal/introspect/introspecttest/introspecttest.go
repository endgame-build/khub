// Package introspecttest lays out a workspace schema written in khub's own
// vocabulary as the Ossie ontology a workspace holds, for tests that author
// their schema in the shorter form. Import it from _test.go files only.
package introspecttest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// Layers splits text, which may carry ontology, policy and storage blocks in
// one document, into the layer files a workspace holds, with the ontology in
// Ossie. Text that does not parse, or is not in khub's own vocabulary, is the
// ontology file unchanged, so a test of a malformed schema still sees the
// resolver's own error. A schema in khub's vocabulary that has no Ossie form
// fails the test.
func Layers(tb testing.TB, text string) map[string]string {
	tb.Helper()
	unchanged := map[string]string{"ontology.yaml": text}
	doc, err := schema.ParseDoc("ontology.yaml", text)
	if err != nil || !schema.InKhubVocabulary(doc) {
		return unchanged
	}
	out := map[string]string{}
	ontology := omap.New()
	for _, key := range doc.Keys() {
		value, _ := doc.Get(key)
		if key != "policy" && key != "storage" {
			ontology.Set(key, value)
			continue
		}
		layer := omap.New()
		layer.Set(key, value)
		out[key+".yaml"] = dump(tb, layer)
	}
	base, err := introspect.EmbeddedBase()
	if err != nil {
		tb.Fatal(err)
	}
	ossie, err := schema.OssieOntology(base, ontology, "test")
	if err != nil {
		tb.Fatalf("translate the test schema to Ossie: %v", err)
	}
	out["ontology.yaml"] = dump(tb, ossie)
	return out
}

// WriteSchema writes Layers(text) into khubDir.
func WriteSchema(tb testing.TB, khubDir, text string) {
	tb.Helper()
	for name, body := range Layers(tb, text) {
		if err := os.WriteFile(filepath.Join(khubDir, name), []byte(body), 0o644); err != nil {
			tb.Fatal(err)
		}
	}
}

func dump(tb testing.TB, doc *omap.Map) string {
	tb.Helper()
	text, err := canon.DumpWide(doc)
	if err != nil {
		tb.Fatal(err)
	}
	return text
}
