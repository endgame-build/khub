package evolve_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/schema"
)

const head = `ontology:
  entities:
    system: {}
    component:
`

func load(t *testing.T, component string) *schema.ResolvedSchema {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".khub"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".khub", "ontology.yaml"), []byte(head+component), 0o666); err != nil {
		t.Fatal(err)
	}
	s, err := introspect.LoadSchemaAnyVocabulary(root)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

const before = `      attributes:
        owner: { type: text }
        kind: { enum: [service, lib] }
        spec: { type: object, fields: { a: { type: text }, b: { type: text } } }
      relations:
        system: { to: system }
`

func TestDroppedReadsDeclaredRenames(t *testing.T) {
	old := load(t, before)
	cases := []struct {
		name, next string
		want       []string
	}{
		{"every rename declared", `      attributes:
        team: { type: text, renamed_from: [owner] }
        kind: { enum: [service, library], renamed_values: { lib: library } }
        shape: { type: object, fields: { a: { type: text }, b: { type: text } }, renamed_from: [spec] }
      relations:
        platform: { to: system, renamed_from: [system] }
`, nil},
		{"one rename not declared", `      attributes:
        team: { type: text }
        kind: { enum: [service, library] }
        spec: { type: object, fields: { a: { type: text }, b: { type: text } } }
      relations:
        platform: { to: system, renamed_from: [system] }
`, []string{"field owner"}},
		{"a renamed object that lost a key", `      attributes:
        owner: { type: text }
        kind: { enum: [service, lib] }
        shape: { type: object, fields: { a: { type: text } }, renamed_from: [spec] }
      relations:
        system: { to: system }
`, []string{"field shape.b"}},
		{"a field that became a relation", `      attributes:
        kind: { enum: [service, lib] }
        spec: { type: object, fields: { a: { type: text }, b: { type: text } } }
      relations:
        owned_by: { to: system, renamed_from: [owner] }
        system: { to: system }
`, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next := load(t, c.next)
			var got []string
			for _, e := range evolve.Dropped(evolve.Renamed(old, next), next) {
				got = append(got, e.Kind+" "+strings.Join(e.Path, "."))
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
	if ct, _ := old.Types.Get("component"); !ct.Attributes.Has("owner") || !ct.Relations.Has("system") {
		t.Error("Renamed changed the schema it was given")
	}
}

// Data still under a former name is read through the rename, so dropping the
// rename drops the name.
func TestDroppedCountsAFormerName(t *testing.T) {
	old := load(t, "      attributes:\n        team: { type: text, renamed_from: [owner] }\n")
	next := load(t, "      attributes:\n        team: { type: text }\n")
	got := evolve.Dropped(evolve.Renamed(old, next), next)
	if len(got) != 1 || got[0].Path[0] != "owner" {
		t.Fatalf("got %+v", got)
	}
}
