package index

import (
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

// Add reaches the lookups an index builds on first use, and leaves the index
// it was copied from alone.
func TestAddRebuildsTheLookups(t *testing.T) {
	base := filtered(&Index{}, nil)
	base.Add(Node{"client", "Acme"}, omap.New(), "clients/Acme.md")
	view := Copy(base)
	view.CanonicalSlug("none")
	view.AliasOwners("none")
	view.FileNode("none")

	meta := omap.New()
	meta.Set("aliases", []any{"GX"})
	globex := Node{"client", "Globex"}
	view.Add(globex, meta, "clients/Globex.md")
	if slug, ok := view.CanonicalSlug("globex"); !ok || slug != "Globex" {
		t.Errorf("slug lookup = %q, %v", slug, ok)
	}
	if owners := view.AliasOwners("gx"); len(owners) != 1 || owners[0] != globex {
		t.Errorf("alias lookup = %v", owners)
	}
	if n, ok := view.FileNode("clients/Globex.md"); !ok || n != globex {
		t.Errorf("path lookup = %v, %v", n, ok)
	}
	if len(base.Nodes) != 1 || len(base.Order) != 1 {
		t.Errorf("the copied index changed: %v", base.Order)
	}
}
