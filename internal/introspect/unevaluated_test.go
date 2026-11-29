package introspect

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// TestSchemaViewListsUnevaluated holds the schema view naming each Ossie
// construct khub keeps and does not act on, and staying as it was when there
// is none.
func TestSchemaViewListsUnevaluated(t *testing.T) {
	base, err := embeddedBase()
	if err != nil {
		t.Fatal(err)
	}
	view := func(doc string) string {
		t.Helper()
		file := filepath.Join(t.TempDir(), "ontology.yaml")
		if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		resolved, err := schema.ResolveWith(base, []string{file})
		if err != nil {
			t.Fatal(err)
		}
		text, err := canon.EncodeCLI(SchemaView(resolved, omap.New()))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}
	head := "version: 0.3.0.dev0\nname: t\nontology:\n"

	plain := view(head + "  - { concept: note, type: EntityType }\n")
	if strings.Contains(plain, "unevaluated") {
		t.Errorf("a schema khub evaluates in full carries no unevaluated key: %s", plain)
	}

	got := view(head + `  - concept: note
    type: EntityType
    requires: ['note.a > 0']
    relationships:
      - { name: a, roles: [{ concept: Decimal }], multiplicity: ManyToOne, verbalizes: ['x'], derived_by: ['1 + 1'] }
`)
	want := `"unevaluated": [` +
		`{"concept": "note", "relationship": "a", "rule": "1 + 1", "reason": "khub does not derive values"}, ` +
		`{"concept": "note", "relationship": null, "rule": "note.a > 0", "reason": "khub evaluates presence, IN and REGEXP_LIKE rules"}]}`
	if !strings.HasSuffix(got, want) {
		t.Errorf("the view ends\n%s\nwant it to end\n%s", got[max(0, len(got)-len(want)-40):], want)
	}
}
