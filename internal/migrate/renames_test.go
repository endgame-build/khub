package migrate_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/workspace"
)

// component is one type in every place khub stores entities, with a renamed
// field, relation, enum value and list of enum values.
const component = `
      attributes:
        team: { renamed_from: [owner, lead] }
        kind: { enum: [service, library], renamed_values: { lib: library } }
        uses: { type: list, items: { enum: [go, rust] , renamed_values: { golang: go } }, renamed_from: [langs] }
      relations:
        platform: { to: system, many: true, renamed_from: [system] }
`

const renamedOntology = `
version: "0.1.0"
ontology:
  entities:
    system: {}
    filed:` + component + `    foldered:` + component + `    yamled:` + component +
	`    jsoned:` + component + `    rowed:` + component + `    jrowed:` + component + `    lrowed:` + component +
	`    lone:` + component + `    placed:` + component

const renamedStorage = `
storage:
  system: { layout: file, path: systems }
  filed: { layout: file, path: filed }
  foldered: { layout: folder, path: foldered }
  yamled: { layout: file, path: yamled, format: yaml }
  jsoned: { layout: file, path: jsoned, format: json }
  rowed: { layout: collection, format: yaml, path: rowed.yaml }
  jrowed: { layout: collection, format: json, path: jrowed.json }
  lrowed: { layout: collection, format: jsonl, path: lrowed.jsonl }
  lone: { layout: singleton, path: lone.md }
  placed: { layout: file, path: "placed/{kind}/{team}/{slug}.md" }
`

func renamedWS(t testing.TB) (string, *schema.ResolvedSchema) {
	t.Helper()
	src, root := t.TempDir(), t.TempDir()
	write(t, src, "p/ontology.yaml", renamedOntology)
	write(t, src, "p/storage.yaml", renamedStorage)
	if _, err := workspace.Init("p", root, workspace.InitOptions{PresetSource: src}); err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "lone.md")); err != nil {
		t.Fatal(err)
	}
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	write(t, root, "systems/core.md", "---\ntype: system\n---\n")
	return root, resolved
}

func renames(t *testing.T, root string, resolved *schema.ResolvedSchema) *migrate.Result {
	t.Helper()
	return renamesFrom(t, root, nil, resolved)
}

func renamesFrom(t *testing.T, root string, was, resolved *schema.ResolvedSchema) *migrate.Result {
	t.Helper()
	res, err := migrate.Renames(root, was, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func uses(t *testing.T, root string, resolved *schema.ResolvedSchema) ([]migrate.RenameUse, []migrate.ValueUse) {
	t.Helper()
	idx, err := index.Build(root, resolved)
	if err != nil {
		t.Fatal(err)
	}
	return migrate.Uses(resolved, idx)
}

// Each layout moves to the current names with every other byte as written, and
// a second run finds nothing.
func TestRenamesInEveryLayout(t *testing.T) {
	front := "# head\ntype: %s\ntitle: T   # kept\nowner: ana   # who\nkind: lib   # what\nlangs: [golang, go, rust]\nsystem:\n- core   # where\nother: 1\n"
	moved := "# head\ntype: %s\ntitle: T   # kept\nteam: ana   # who\nkind: library # what\nuses:\n- go\n- rust\nplatform:\n- core   # where\nother: 1\n"
	name := func(s, typ string) string { return strings.ReplaceAll(s, "%s", typ) }
	cases := []struct{ typ, file, before, after string }{
		{"filed", "filed/a.md", "---\n" + front + "---\nBody.\n", "---\n" + moved + "---\nBody.\n"},
		{"foldered", "foldered/a/_index.md", "---\n" + front + "---\nBody.\n", "---\n" + moved + "---\nBody.\n"},
		{"yamled", "yamled/a.yaml", front + "body: text\n", moved + "body: text\n"},
		{"lone", "lone.md", "---\n" + front + "---\nBody.\n", "---\n" + moved + "---\nBody.\n"},
		{"rowed", "rowed.yaml", "# rows\na:\n  owner: ana   # who\n  kind: lib\nb:\n  team: bo\n", "# rows\na:\n  team: ana   # who\n  kind: library\nb:\n  team: bo\n"},
		{"jsoned", "jsoned/a.json", "{\n  \"type\": \"jsoned\",\n  \"owner\": \"ana\",\n  \"kind\": \"lib\"\n}\n", "{\n  \"type\": \"jsoned\",\n  \"team\": \"ana\",\n  \"kind\": \"library\"\n}\n"},
		{"jrowed", "jrowed.json", "{\n  \"a\": {\n    \"owner\": \"ana\"\n  }\n}\n", "{\n  \"a\": {\n    \"team\": \"ana\"\n  }\n}\n"},
		{"lrowed", "lrowed.jsonl", "{\"slug\": \"a\", \"owner\": \"ana\", \"kind\": \"lib\"}\n{\"slug\": \"b\", \"kind\": \"service\"}\n", "{\"slug\": \"a\", \"team\": \"ana\", \"kind\": \"library\"}\n{\"slug\": \"b\", \"kind\": \"service\"}\n"},
		{"placed", "placed/service/ana/a.md", "---\ntype: placed\nlead: ana\nkind: service\n---\n", "---\ntype: placed\nteam: ana\nkind: service\n---\n"},
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			root, resolved := renamedWS(t)
			write(t, root, c.file, name(c.before, c.typ))
			res := renames(t, root, resolved)
			if len(res.Conflicts) > 0 || len(res.Migrated) != 1 {
				t.Fatalf("first run: %+v", res)
			}
			if got, want := read(t, root, c.file), name(c.after, c.typ); got != want {
				t.Fatalf("\n got: %q\nwant: %q", got, want)
			}
			if n, v := uses(t, root, resolved); len(n)+len(v) > 0 {
				t.Errorf("still used: %+v %+v", n, v)
			}
			if again := renames(t, root, resolved); len(again.Migrated)+len(again.Conflicts) > 0 {
				t.Errorf("second run: %+v", again)
			}
			if got, want := read(t, root, c.file), name(c.after, c.typ); got != want {
				t.Errorf("second run moved the file: %q", got)
			}
		})
	}
}

func TestBothNamesInOneEntity(t *testing.T) {
	cases := []struct{ name, before, after, conflict string }{
		{"equal values", "owner: ana\nteam: ana\n", "team: ana\n", ""},
		{"current name empty", "owner: ana\nteam:\n", "team: ana\n", ""},
		{"former name empty", "owner: ''\nteam: ana\n", "team: ana\n", ""},
		{"two former names, equal", "lead: ana\nowner: ana\n", "team: ana\n", ""},
		{"a scalar and a list of it", "system: core\nplatform: [core]\n", "platform: [core]\n", ""},
		{"equal once the value is mapped", "langs: [golang]\nuses: [go]\n", "uses: [go]\n", ""},
		{"different values", "owner: ana\nteam: bo\n", "", "rename_conflict team holds 'team' (bo) and its former name 'owner' (ana)"},
		{"two former names, different", "lead: ana\nowner: bo\n", "", "rename_conflict team holds 'team' (bo) and its former name 'lead' (ana)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, resolved := renamedWS(t)
			write(t, root, "filed/a.md", "---\ntype: filed\n"+c.before+"---\n")
			res := renames(t, root, resolved)
			got := strings.TrimSuffix(strings.TrimPrefix(read(t, root, "filed/a.md"), "---\ntype: filed\n"), "---\n")
			if c.conflict == "" {
				if len(res.Conflicts) > 0 || got != c.after {
					t.Fatalf("got %q, %+v", got, res.Conflicts)
				}
				return
			}
			if got != c.before || len(res.Conflicts) != 1 {
				t.Fatalf("got %q, %+v", got, res.Conflicts)
			}
			k := res.Conflicts[0]
			if said := k.Code + " " + k.Field + " " + k.Reason; k.ID != "filed/a" || k.Path != "filed/a.md" || !strings.HasPrefix(said, c.conflict) {
				t.Errorf("conflict %+v", k)
			}
		})
	}
}

func TestValueWithNoMappingStops(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, "filed/a.md", "---\ntype: filed\nkind: gadget\nuses: [golang, cobol]\n---\n")
	want := []migrate.Conflict{
		{Code: "value_unmapped", ID: "filed/a", Path: "filed/a.md", Field: "kind", Reason: "'gadget' is not a value of kind (service, library), and no rename maps it"},
		{Code: "value_unmapped", ID: "filed/a", Path: "filed/a.md", Field: "uses", Reason: "'cobol' is not a value of uses (go, rust), and no rename maps it"},
	}
	if res := renames(t, root, resolved); !reflect.DeepEqual(res.Conflicts, want) || len(res.Migrated) > 0 {
		t.Fatalf("got %+v", res)
	}
}

// With the schema before the change to compare with, only a value it allowed
// stops the run. Any other was invalid already, so it stays as written.
func TestOnlyAValueTheOldEnumAllowedStops(t *testing.T) {
	root, resolved := renamedWS(t)
	was := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType]()}
	filed, _ := resolved.Types.Get("filed")
	old := *filed
	old.Attributes = schema.NewOrdered[*schema.ResolvedAttribute]()
	old.Attributes.Set("kind", &schema.ResolvedAttribute{Name: "kind", Enum: []string{"service", "lib", "gadget"},
		RenamedValues: []schema.ValueRename{{Old: "gizmo", New: "gadget"}}})
	old.Attributes.Set("langs", &schema.ResolvedAttribute{Name: "langs", Items: &schema.ResolvedAttribute{Enum: []string{"golang", "rust", "cobol"}}})
	was.Types.Set("filed", &old)

	const typos = "---\ntype: filed\nowner: ana\nkind: gagdet\nlangs: [golang, colbol]\n---\n"
	write(t, root, "filed/typo.md", typos)
	res := renamesFrom(t, root, was, resolved)
	want := "---\ntype: filed\nteam: ana\nkind: gagdet\nuses: [go, colbol]\n---\n"
	if got := read(t, root, "filed/typo.md"); got != want || len(res.Conflicts) > 0 {
		t.Fatalf("got %q, %+v", got, res.Conflicts)
	}
	write(t, root, "filed/a.md", "---\ntype: filed\nkind: gadget\nlangs: [cobol]\n---\n")
	res = renamesFrom(t, root, was, resolved)
	if len(res.Conflicts) != 2 || res.Conflicts[0].Code != "value_unmapped" || res.Conflicts[0].Field != "kind" || res.Conflicts[1].Field != "uses" {
		t.Fatalf("got %+v", res.Conflicts)
	}
	// The old enum took a former value of its own too.
	write(t, root, "filed/a.md", "---\ntype: filed\nkind: gizmo\n---\n")
	res = renamesFrom(t, root, was, resolved)
	if len(res.Conflicts) != 1 || res.Conflicts[0].Code != "value_unmapped" || !strings.Contains(res.Conflicts[0].Reason, "'gizmo'") {
		t.Fatalf("got %+v", res.Conflicts)
	}
}

// A value that places the file is left to the author, because the file has to
// move with it.
func TestValueThatPlacesTheFileStops(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, "placed/lib/ana/a.md", "---\ntype: placed\nteam: ana\nkind: lib\n---\n")
	res := renames(t, root, resolved)
	if len(res.Conflicts) != 1 || res.Conflicts[0].Code != "rename_conflict" ||
		!strings.Contains(res.Conflicts[0].Reason, "'lib' is now 'library', and kind places the file by it") {
		t.Fatalf("got %+v", res)
	}
}

// One conflicting row leaves its neighbours to be written; the caller throws
// the copy away. Every row is named.
func TestEveryConflictingRowIsNamed(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, "rowed.yaml", "a:\n  owner: ana\n  team: bo\nb:\n  kind: gadget\nc:\n  owner: cy\n")
	res := renames(t, root, resolved)
	if len(res.Conflicts) != 2 || res.Conflicts[0].ID != "rowed/a" || res.Conflicts[1].ID != "rowed/b" {
		t.Fatalf("got %+v", res.Conflicts)
	}
}

// A stray is no entity of the type, and a file whose rewrite would drop its
// second document cannot be written.
func TestStraysAndSeveralDocuments(t *testing.T) {
	root, resolved := renamedWS(t)
	stray := "---\ntype: system\nowner: ana\n---\n"
	write(t, root, "filed/s.md", stray)
	write(t, root, "yamled/two.yaml", "{type: yamled, owner: ana, team: }\n---\nsecond: 1\n")
	res := renames(t, root, resolved)
	if read(t, root, "filed/s.md") != stray {
		t.Error("a stray was rewritten")
	}
	for _, c := range res.Conflicts {
		if c.Code != "rename_conflict" {
			t.Errorf("conflict %+v does not stop the run", c)
		}
	}
	if len(res.Conflicts)+len(res.Migrated) != 1 {
		t.Fatalf("got %+v", res)
	}
}

// A renamed value inside a list changes its own token, so the comments between
// the items stay. A list that has to be written again says that it lost them.
func TestCommentsInsideAList(t *testing.T) {
	cases := []struct {
		name, before, after string
		lost                bool
	}{
		{"block", "langs:   # why\n# legal asked for it\n- rust # contract\n- golang   # deprecated\n# end\nother: 1\n",
			"uses:   # why\n# legal asked for it\n- rust # contract\n- go   # deprecated\n# end\nother: 1\n", false},
		{"indented and quoted", "uses:\n  - 'golang'  # old\n  # last\n  - rust\n", "uses:\n  - go  # old\n  # last\n  - rust\n", false},
		{"flow", "langs: [golang, rust] # both\n", "uses: [go, rust] # both\n", false},
		{"flow on several lines", "uses: [\n  golang, # old\n  rust\n]\n", "uses: [\n  go, # old\n  rust\n]\n", false},
		{"a value twice", "uses:\n- golang # old\n- go # new\n- rust\n", "uses:\n- go\n- rust\n", true},
		{"a value twice, no comment inside", "uses: # why\n- golang\n- go\n", "uses: # why\n- go\n", false},
		{"a former name beside an empty one", "langs:\n- golang # old\nuses:\n", "uses:\n- go\n", true},
		{"a former name beside an equal one", "langs:\n- go # old\nuses: [go]\n", "uses: [go]\n", true},
		{"a comment beside an equal former name", "langs: [go] # moved in 2024\nuses: [go]\n", "uses: [go]\n", true},
		{"a comment beside a former name that fills an empty one", "langs: [golang] # moved in 2024\nuses:\n", "uses:\n- go\n", true},
		{"a comment beside a former name with no value", "langs: # ask first\nuses: [go]\n", "uses: [go]\n", true},
		{"a comment on the current name's line", "langs: [go]\nuses: [go] # why\n", "uses: [go] # why\n", false},
		{"an item under an anchor", "uses:\n- &g golang # old\n- rust\nother: *g\n", "uses:\n- &g go # old\n- rust\nother: golang\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, resolved := renamedWS(t)
			for _, f := range []struct{ rel, head, tail string }{
				{"filed/a.md", "---\ntype: filed\n", "---\nBody # not a comment\n"},
				{"yamled/a.yaml", "type: yamled\n", ""},
			} {
				write(t, root, f.rel, f.head+c.before+f.tail)
			}
			indent := func(s string) string {
				return strings.ReplaceAll("\n"+strings.TrimSuffix(s, "\n"), "\n", "\n  ")[1:] + "\n"
			}
			write(t, root, "rowed.yaml", "a:\n"+indent(c.before)+"b:\n  owner: bo\n")
			res := renames(t, root, resolved)
			if len(res.Migrated) != 4 || len(res.Conflicts) > 0 {
				t.Fatalf("got %+v", res)
			}
			for rel, want := range map[string]string{
				"filed/a.md":    "---\ntype: filed\n" + c.after + "---\nBody # not a comment\n",
				"yamled/a.yaml": "type: yamled\n" + c.after,
				"rowed.yaml":    "a:\n" + indent(c.after) + "b:\n  team: bo\n",
			} {
				if got := read(t, root, rel); got != want {
					t.Errorf("%s\n got: %q\nwant: %q", rel, got, want)
				}
			}
			for _, e := range res.Migrated {
				if want := c.lost && e.ID != "rowed/b"; e.Reemitted != want {
					t.Errorf("%s: reemitted %v, want %v", e.ID, e.Reemitted, want)
				}
			}
		})
	}
}

func TestUsesCountsEntities(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, "filed/a.md", "---\ntype: filed\nowner: ana\nsystem: [core]\nkind: lib\n---\n")
	write(t, root, "filed/b.md", "---\ntype: filed\nlead: bo\nlangs: [golang, golang]\n---\n")
	n, v := uses(t, root, resolved)
	wantNames := []migrate.RenameUse{
		{Kind: "field", Type: "filed", From: "owner", To: "team", Entities: 1},
		{Kind: "field", Type: "filed", From: "lead", To: "team", Entities: 1},
		{Kind: "field", Type: "filed", From: "langs", To: "uses", Entities: 1},
		{Kind: "relation", Type: "filed", From: "system", To: "platform", Entities: 1},
	}
	wantValues := []migrate.ValueUse{
		{Type: "filed", Field: "kind", From: "lib", To: "library", Entities: 1},
		{Type: "filed", Field: "uses", From: "golang", To: "go", Entities: 1},
	}
	if !reflect.DeepEqual(n, wantNames) || !reflect.DeepEqual(v, wantValues) {
		t.Fatalf("\n got %+v\n     %+v", n, v)
	}
}
