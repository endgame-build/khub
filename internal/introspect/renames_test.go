package introspect_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/introspect/introspecttest"
	"github.com/endgame-build/khub/internal/omap"
)

// snapshotOf is the snapshot of a schema as it reads back from its file.
func snapshotOf(t *testing.T, text string) *omap.Map {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".khub"), 0o755); err != nil {
		t.Fatal(err)
	}
	introspecttest.WriteSchema(t, filepath.Join(root, ".khub"), text)
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	out, err := canon.DumpWide(introspect.SnapshotView(resolved))
	if err != nil {
		t.Fatal(err)
	}
	v, err := canon.LoadDoc(out)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*omap.Map)
}

func rows(t *testing.T, old, cur string) []string {
	t.Helper()
	before := snapshotOf(t, old)
	kept, _ := canon.EncodeCLI(before)
	out := []string{}
	for _, c := range introspect.DiffSnapshot(before, snapshotOf(t, cur)) {
		m := c.(*omap.Map)
		line, err := canon.EncodeCLI([]any{m.Value("op"), m.Value("path"), m.Value("from"), m.Value("to")})
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, line)
	}
	if after, _ := canon.EncodeCLI(before); after != kept {
		t.Error("the diff changed the snapshot it was given")
	}
	return out
}

const beforeRename = `ontology:
  entities:
    system: {}
    component:
      attributes:
        owner: { type: text }
        lead:  { type: text }
        kind:  { enum: [service, lib, vendor] }
        kinds: { type: list, items: { enum: [lib, service] } }
      relations:
        system: { to: system }
storage:
  component: { layout: file, path: components, id_prefix: { by: kind, map: { service: sv, lib: lb, vendor: vn } } }
`

func TestADiffShowsADeclaredRenameAsOne(t *testing.T) {
	const after = `ontology:
  entities:
    system: {}
    component:
      attributes:
        team: { type: text, required: true, renamed_from: [owner, lead] }
        sort: { enum: [service, library, external], renamed_from: [kind], renamed_values: { lib: library, vendor: external } }
        kinds: { type: list, items: { enum: [library, service, tool], renamed_values: { lib: library } } }
      relations:
        platform: { to: system, renamed_from: [system] }
storage:
  component: { layout: file, path: components, id_prefix: { by: sort, map: { service: sv, library: lb, external: vn } } }
`
	want := []string{
		`["renamed", "types.component.attributes.team", "owner", "team"]`,
		`["renamed", "types.component.attributes.team", "lead", "team"]`,
		`["renamed", "types.component.attributes.sort", "kind", "sort"]`,
		`["renamed", "types.component.attributes.sort.enum", "lib", "library"]`,
		`["renamed", "types.component.attributes.sort.enum", "vendor", "external"]`,
		`["renamed", "types.component.attributes.kinds.items.enum", "lib", "library"]`,
		`["renamed", "types.component.relations.platform", "system", "platform"]`,
		`["changed", "types.component.attributes.kinds.items.enum", ["library", "service"], ["library", "service", "tool"]]`,
		`["changed", "types.component.attributes.team.required", false, true]`,
	}
	got := rows(t, beforeRename, after)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", lines(got), lines(want))
	}
	if again := rows(t, after, after); len(again) != 0 {
		t.Errorf("a schema against itself has changes: %v", again)
	}
}

// TestARenameThatHasNothingToRename holds a declaration that no longer matches
// anything in the old schema showing as the change to the schema it is.
func TestARenameThatHasNothingToRename(t *testing.T) {
	const plain = "ontology:\n  entities:\n    note:\n      attributes: { team: {} }\n"
	const declared = "ontology:\n  entities:\n    note:\n      attributes: { team: { renamed_from: [owner] } }\n"
	if got, want := rows(t, plain, declared), []string{`["added", "types.note.attributes.team.renamed_from", null, ["owner"]]`}; !slices.Equal(got, want) {
		t.Errorf("declaring it later = %v, want %v", got, want)
	}
	if got, want := rows(t, declared, plain), []string{`["removed", "types.note.attributes.team.renamed_from", ["owner"], null]`}; !slices.Equal(got, want) {
		t.Errorf("removing it = %v, want %v", got, want)
	}
}

// TestAFieldRenamedIntoARelation holds a rename that also changes what the
// element is as one row, since the two share no facet to compare.
func TestAFieldRenamedIntoARelation(t *testing.T) {
	got := rows(t, "ontology:\n  entities:\n    note:\n      attributes: { owner: {} }\n",
		"ontology:\n  entities:\n    note:\n      relations: { team: { to: note, renamed_from: [owner] } }\n")
	if want := []string{`["renamed", "types.note.relations.team", "owner", "team"]`}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func lines(s []string) string {
	out := ""
	for _, l := range s {
		out += "  " + l + "\n"
	}
	return out
}
