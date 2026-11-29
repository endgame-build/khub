package introspect

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// workspaceFrom lays build-hub's policy and storage files, and the ontology
// from ontologyDir, into a fresh workspace's .khub/.
func workspaceFrom(t *testing.T, ontologyDir string) string {
	t.Helper()
	root := t.TempDir()
	khub := filepath.Join(root, ".khub")
	if err := os.MkdirAll(khub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ontology.yaml", "policy.yaml", "storage.yaml"} {
		dir := "../../presets/build-hub"
		if name == "ontology.yaml" {
			dir = ontologyDir
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(khub, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// A workspace ontology in khub's own vocabulary is read only by upgrade, which
// converts it. Every other caller gets schema_needs_upgrade.
func TestOwnVocabularyNeedsUpgrade(t *testing.T) {
	legacy := workspaceFrom(t, "../../parity/corpus/legacy-presets/build-hub")
	_, err := LoadSchema(legacy)
	var located *errs.Located
	if !errors.As(err, &located) || located.Code != "schema_needs_upgrade" {
		t.Fatalf("LoadSchema on khub's own vocabulary: err = %v, want schema_needs_upgrade", err)
	}
	if _, _, err := LoadSchemaLayers(legacy); !errors.As(err, &located) || located.Code != "schema_needs_upgrade" {
		t.Fatalf("LoadSchemaLayers on khub's own vocabulary: err = %v, want schema_needs_upgrade", err)
	}
	if _, err := LoadSchemaAnyVocabulary(legacy); err != nil {
		t.Fatalf("LoadSchemaAnyVocabulary on khub's own vocabulary: %v", err)
	}

	ossie := workspaceFrom(t, "../../presets/build-hub")
	if _, err := LoadSchema(ossie); err != nil {
		t.Fatalf("LoadSchema on an Ossie ontology: %v", err)
	}
	if _, err := LoadSchemaAnyVocabulary(ossie); err != nil {
		t.Fatalf("LoadSchemaAnyVocabulary on an Ossie ontology: %v", err)
	}
}
