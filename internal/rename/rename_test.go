package rename_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/rename"
	"github.com/endgame-build/khub/internal/schema"
)

const storage = `storage:
  system: { layout: file, path: systems }
  component: { layout: file, path: components }
`

// ontology is a schema whose component declares the three relationships given.
func ontology(kinds, owner, kind, system string) string {
	return `version: 0.3.0.dev0
name: kb
ontology:
- concept: ComponentKind
  type: ValueType
  extends: [String]
` + kinds + `
- { concept: system, type: EntityType }
- concept: component
  type: EntityType
  relationships:
  - { ` + owner + `, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{component} has owner {String}'] }
  - { ` + kind + `, roles: [{ concept: ComponentKind }], multiplicity: ManyToOne, verbalizes: ['{component} has kind {ComponentKind}'] }
  - { ` + system + `, roles: [{ concept: system }], multiplicity: ManyToOne, verbalizes: ['{component} runs on {system}'] }
`
}

var (
	before = ontology(`  requires: ["ComponentKind IN ('service', 'lib')"]`, "name: owner", "name: kind", "name: system")
	after  = ontology(`  requires: ["ComponentKind IN ('service', 'library')"]
  annotations: { khub: { renamed_values: { lib: library } } }`,
		"name: team, annotations: { khub: { renamed_from: [owner] } }", "name: kind",
		"name: platform, annotations: { khub: { renamed_from: [system] } }")
	undeclared = ontology(`  requires: ["ComponentKind IN ('service', 'lib')"]`, "name: team", "name: kind", "name: platform")
)

const web = "---\ntype: component\ntitle: Web\nowner: ana # on call\nkind: lib\nsystem: core\n---\nThe web page.\n"

// workspace holds two components and a system under the schema `before`, and
// answers that schema.
func workspace(t *testing.T) (string, *schema.ResolvedSchema) {
	t.Helper()
	root := t.TempDir()
	put(t, root, ".khub/config.yaml", "preset: kb\nversion: \"1.0.0\"\n")
	put(t, root, ".khub/storage.yaml", storage)
	put(t, root, ".khub/ontology.yaml", before)
	put(t, root, "systems/core.md", "---\ntype: system\ntitle: Core\n---\n")
	put(t, root, "components/web.md", web)
	put(t, root, "components/api.md", "---\ntype: component\ntitle: Api\nkind: service\n---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, old
}

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, rel))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func run(t *testing.T, root string, opt rename.Options) *rename.Plan {
	t.Helper()
	p, err := rename.Migrate(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func refusal(t *testing.T, root string, opt rename.Options, code string) *errs.Located {
	t.Helper()
	files := []string{"components/web.md", "components/api.md", ".khub/ontology.yaml"}
	var was []string
	for _, f := range files {
		was = append(was, read(t, root, f))
	}
	_, err := rename.Migrate(root, opt)
	var located *errs.Located
	if !errors.As(err, &located) || located.Code != code {
		t.Fatalf("got %v, want a %s refusal", err, code)
	}
	for i, f := range files {
		if read(t, root, f) != was[i] {
			t.Errorf("a refused run changed %s", f)
		}
	}
	return located
}

func TestDryRunWritesNothingAndExecuteIsIdempotent(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	p := run(t, root, rename.Options{Old: old})
	if p.Executed || p.Idle() || read(t, root, "components/web.md") != web {
		t.Fatalf("a dry run wrote or planned nothing: %+v", p)
	}
	wantRenames := []migrate.RenameUse{
		{Kind: "field", Type: "component", From: "owner", To: "team", Entities: 1},
		{Kind: "relation", Type: "component", From: "system", To: "platform", Entities: 1},
	}
	if !reflect.DeepEqual(p.Renames, wantRenames) {
		t.Errorf("renames %+v, want %+v", p.Renames, wantRenames)
	}

	p = run(t, root, rename.Options{Old: old, Execute: true})
	want := "---\ntype: component\ntitle: Web\nteam: ana # on call\nkind: library\nplatform: core\n---\nThe web page.\n"
	if got := read(t, root, "components/web.md"); !p.Executed || got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}

	for _, execute := range []bool{false, true} {
		p = run(t, root, rename.Options{Old: old, Execute: execute})
		if !p.Idle() || len(p.Renames)+len(p.Values)+len(p.Migrated)+len(p.Undeclared) != 0 {
			t.Errorf("a second run (execute %v) still plans %+v", execute, p)
		}
	}
	if got := read(t, root, "components/web.md"); got != want {
		t.Errorf("a second run changed the file:\n%s", got)
	}
}

// The files may hold changes no commit has. The run keeps them, and leaves
// every file without a former name byte for byte.
func TestUncommittedChangesAreKept(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, "components/web.md", strings.Replace(web, "The web page.", "A line nobody committed.", 1))
	draft := "---\ntype:   component\ntitle: 'New'   # not committed\nkind: service\n---\n"
	put(t, root, "components/new.md", draft)
	put(t, root, "notes.txt", "mine")
	run(t, root, rename.Options{Old: old, Execute: true})
	if got := read(t, root, "components/web.md"); !strings.Contains(got, "A line nobody committed.") || !strings.Contains(got, "team: ana") {
		t.Errorf("web.md:\n%s", got)
	}
	if read(t, root, "components/new.md") != draft || read(t, root, "notes.txt") != "mine" {
		t.Error("a file with no former name changed")
	}
}

func TestUndeclaredRenameStops(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", undeclared)
	refused := refusal(t, root, rename.Options{Old: old, Execute: true}, "undeclared_rename")
	want := []errs.Loss{
		{Kind: "field", Type: "component", Name: "owner", Entities: 1, Added: []string{"team"}},
		{Kind: "relation", Type: "component", Name: "system", Entities: 1, Added: []string{"platform"}},
	}
	if !reflect.DeepEqual(refused.Losses, want) {
		t.Errorf("losses %+v, want %+v", refused.Losses, want)
	}
	if partly := refusal(t, root, rename.Options{Old: old, AcceptLoss: []string{"component.owner"}}, "undeclared_rename"); len(partly.Losses) != 2 {
		t.Errorf("losses %+v, want both", partly.Losses)
	}

	p := run(t, root, rename.Options{Old: old, AcceptLoss: []string{"component.owner", "component.system", "component.nope"}})
	if len(p.Losses) != 2 || !reflect.DeepEqual(p.Unmatched, []string{"component.nope"}) {
		t.Errorf("losses %+v, unmatched %v", p.Losses, p.Unmatched)
	}

	// With no commit to compare with, the keys still show.
	p = run(t, root, rename.Options{})
	if len(p.Undeclared) != 2 || p.Undeclared[0].Key != "owner" || p.Undeclared[1].Key != "system" {
		t.Errorf("undeclared keys %+v", p.Undeclared)
	}
}

func TestConflictStopsTheWholeRun(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, "components/api.md", "---\ntype: component\ntitle: Api\nowner: ana\nteam: bo\nkind: service\n---\n")
	refused := refusal(t, root, rename.Options{Old: old, Execute: true}, "rename_conflict")
	if len(refused.Conflicts) != 1 || refused.Conflicts[0].ID != "component/api" || refused.Conflicts[0].Path != "components/api.md" {
		t.Errorf("conflicts %+v", refused.Conflicts)
	}
	if strings.Contains(refused.Message, os.TempDir()) {
		t.Errorf("the message names the copy: %s", refused.Message)
	}
}

func TestReviewsThatLapse(t *testing.T) {
	root, old := workspace(t)
	for _, id := range []string{"component/web", "component/api"} {
		if _, err := entity.Verify(root, id, "human:ana", "2026-01-05T09:00:00Z", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	put(t, root, ".khub/ontology.yaml", after)
	p := run(t, root, rename.Options{Old: old})
	if !reflect.DeepEqual(p.Lapsed, []string{"component/web"}) {
		t.Errorf("lapsed %v, want component/web alone", p.Lapsed)
	}
	put(t, root, "components/web.md", strings.Replace(read(t, root, "components/web.md"), "The web page.", "Edited since.", 1))
	if p = run(t, root, rename.Options{Old: old}); len(p.Lapsed) != 0 {
		t.Errorf("a review that had lapsed before is listed: %v", p.Lapsed)
	}
}

func TestEarlierInterruptedRunIsNamed(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, ".khub/generated/migrate-X/manifest.yaml", "files: []\n")
	refused := refusal(t, root, rename.Options{Old: old, Execute: true}, "migrate_journal_present")
	if !strings.Contains(refused.Message, ".khub/generated/migrate-X") {
		t.Error(refused.Message)
	}
}

func TestUnreadableFilesAreNamed(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, "components/bad.md", "---\ntype: component\nowner: [\n---\n")
	p := run(t, root, rename.Options{Old: old, Execute: true})
	if !reflect.DeepEqual(p.Unread, []string{"components/bad.md"}) || len(p.Migrated) != 1 {
		t.Errorf("unread %v, migrated %+v", p.Unread, p.Migrated)
	}
}

// A name khub declares on every type cannot be a former name, so its values
// move once, and the field stays free for new ones.
func TestMoveTakesAnyNameOnce(t *testing.T) {
	root, old := workspace(t)
	put(t, root, "components/web.md", "---\ntype: component\ntitle: Web\ndescription: ana\nextra: api\n---\n")
	put(t, root, "components/api.md", "---\ntype: component\ntitle: Api\ndescription: bo\nowner: bo\nkind: service\n---\n")
	put(t, root, ".khub/queries.yaml", "one:\n  type: component\n  description: ana\ntwo:\n  type: component\n  extra: api\n")
	moves := []string{"component.description=owner", "component.extra=system"}
	p := run(t, root, rename.Options{Old: old, Moves: moves})
	want := []migrate.RenameUse{
		{Kind: "field", Type: "component", From: "description", To: "owner", Entities: 2},
		{Kind: "relation", Type: "component", From: "extra", To: "system", Entities: 1},
	}
	if !reflect.DeepEqual(p.Renames, want) {
		t.Errorf("renames %+v, want %+v", p.Renames, want)
	}
	run(t, root, rename.Options{Old: old, Moves: moves, Execute: true})
	for rel, want := range map[string]string{
		"components/web.md": "---\ntype: component\ntitle: Web\nowner: ana\nsystem: api\n---\n",
		"components/api.md": "---\ntype: component\ntitle: Api\nowner: bo\nkind: service\n---\n",
		// A query over a field the type still declares keeps its meaning.
		".khub/queries.yaml": "one:\n  type: component\n  description: ana\ntwo:\n  type: component\n  system: api\n",
	} {
		if got := read(t, root, rel); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", rel, got, want)
		}
	}
	if p = run(t, root, rename.Options{Old: old, Moves: moves, Execute: true}); !p.Idle() {
		t.Errorf("a second run plans %+v", p)
	}
	put(t, root, "components/web.md", "---\ntype: component\ndescription: cy\nowner: ana\n---\n")
	_ = refusal(t, root, rename.Options{Old: old, Moves: moves, Execute: true}, "rename_conflict")
}

func TestMoveRefusesWhatItCannotDo(t *testing.T) {
	root, _ := workspace(t)
	for _, move := range []string{
		"component.owner", "owner=kind", "component.=kind", "component.owner=", "nope.owner=kind",
		"component.owner=nope", "component.type=owner", "component.owner=owner", "component.x.y=owner",
	} {
		_ = refusal(t, root, rename.Options{Moves: []string{move}}, "move_invalid")
	}
	_ = refusal(t, root, rename.Options{Moves: []string{"component.x=owner", "component.x=kind"}}, "move_invalid")
	put(t, root, ".khub/storage.yaml", "storage:\n  system: { layout: file, path: systems }\n"+
		"  component: { layout: file, path: 'components/{owner}/{slug}.md' }\n")
	refused := refusal(t, root, rename.Options{Moves: []string{"component.x=owner"}}, "move_invalid")
	if !strings.Contains(refused.Message, "owner places the files") {
		t.Error(refused.Message)
	}
}
