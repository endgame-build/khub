package layout_test

import (
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/layout"
	"github.com/endgame-build/khub/internal/workspace"
)

// A semantic model is one file that several types share, so no move of one type
// applies to it, in either direction.
func TestMigrateRefusesASemanticModel(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws")
	if _, err := workspace.Init("build-hub", root, workspace.InitOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, move := range []struct {
		typeName string
		target   layout.Target
	}{
		{"metric", layout.Target{Layout: "file", Format: "md", Path: "knowledge/metrics"}},
		{"metric", layout.Target{Format: "yaml"}},
		{"dataset", layout.Target{Path: "knowledge/model.yaml"}},
		{"component", layout.Target{Layout: "collection", Format: "ossie"}},
	} {
		_, err := layout.Migrate(root, move.typeName, move.target, layout.Options{})
		refuses(t, err, "migrate_target")
	}
}
