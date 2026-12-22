package ossietest

import (
	"os"
	"regexp"
	"testing"
)

func TestTheOracleTellsValidFromInvalid(t *testing.T) {
	Ontology(t, `{"version": "0.3.0.dev0", "name": "t", "ontology": [{"concept": "note", "type": "EntityType"}]}`)

	probe := &testing.T{}
	Ontology(probe, `{"version": "0.3.0.dev0", "name": "t", "ontology": [{"concept": "note", "type": "Thing"}]}`)
	if !probe.Failed() {
		t.Error("an invalid document passed")
	}
}

// TestTheDocsPinTheVendoredCommit holds the schema link docs/schema.md gives an
// editor to the commit the vendored files come from.
func TestTheDocsPinTheVendoredCommit(t *testing.T) {
	commit := func(file, pattern string) string {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(pattern).FindSubmatch(raw)
		if m == nil {
			t.Fatalf("%s names no Ossie commit", file)
		}
		return string(m[1])
	}
	vendored := commit("testdata/README.md", "`([0-9a-f]{40})`")
	linked := commit("../../../docs/schema.md", `apache/ossie/([0-9a-z.]+)/ontology/ontology\.json`)
	if linked != vendored {
		t.Errorf("docs/schema.md links the Ossie schema at %s, and the vendored copy is from %s", linked, vendored)
	}
}
