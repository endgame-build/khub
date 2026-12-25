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

// An enum that lost a value with no mapping has nothing to move, so the plan
// lists the values entities still hold. One that was never valid is not listed.
func TestDroppedValuesAreListed(t *testing.T) {
	root, old := workspace(t)
	kinds := func(enum string) string {
		return ontology(`  requires: ["ComponentKind IN (`+enum+`)"]`, "name: owner", "name: kind", "name: system")
	}
	put(t, root, ".khub/ontology.yaml", kinds("'service', 'library'"))
	put(t, root, "components/more.md", "---\ntype: component\nkind: lib\n---\n")
	put(t, root, "components/typo.md", "---\ntype: component\nkind: libb\n---\n")
	want := []migrate.DroppedValue{{Type: "component", Field: "kind", Value: "lib", Entities: 2}}
	for _, execute := range []bool{false, true} {
		if p := run(t, root, rename.Options{Old: old, Execute: execute}); !p.Idle() || !reflect.DeepEqual(p.Dropped, want) {
			t.Errorf("execute %v: %+v", execute, p.Dropped)
		}
	}
	if p := run(t, root, rename.Options{}); len(p.Dropped) != 0 {
		t.Errorf("no schema to compare with: %+v", p.Dropped)
	}
	put(t, root, ".khub/ontology.yaml", after)
	if p := run(t, root, rename.Options{Old: old}); len(p.Dropped) != 0 {
		t.Errorf("a mapped value is not dropped: %+v", p.Dropped)
	}

	// A field that took an enum allowed every value before.
	free := strings.Replace(kinds("'service'"), "- { name: kind, roles: [{ concept: ComponentKind }]", "- { name: kind, roles: [{ concept: String }]", 1)
	free = strings.Replace(free, "has kind {ComponentKind}", "has kind {String}", 1)
	put(t, root, ".khub/ontology.yaml", free)
	text, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, ".khub/ontology.yaml", kinds("'service', 'lib'"))
	want = []migrate.DroppedValue{{Type: "component", Field: "kind", Value: "libb", Entities: 1}}
	if p := run(t, root, rename.Options{Old: text}); !reflect.DeepEqual(p.Dropped, want) {
		t.Errorf("a new enum: %+v", p.Dropped)
	}

	// So did a relation, under its former name too.
	put(t, root, ".khub/ontology.yaml", ontology(`  requires: ["ComponentKind IN ('service', 'lib')"]`, "name: owner", "name: class", "name: kind"))
	related, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, ".khub/ontology.yaml", ontology(`  requires: ["ComponentKind IN ('service', 'lib')"]`,
		"name: owner", "name: sort, annotations: { khub: { renamed_from: [kind] } }", "name: system"))
	want = []migrate.DroppedValue{{Type: "component", Field: "sort", Value: "libb", Entities: 1}}
	if p := run(t, root, rename.Options{Old: related, AcceptLoss: []string{"component.class"}}); !reflect.DeepEqual(p.Dropped, want) {
		t.Errorf("a relation that became an enum: %+v", p.Dropped)
	}

	// A former value was allowed as well.
	put(t, root, ".khub/ontology.yaml", after)
	was, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, ".khub/ontology.yaml", kinds("'service', 'module'"))
	want = []migrate.DroppedValue{{Type: "component", Field: "kind", Value: "lib", Entities: 2}}
	if p := run(t, root, rename.Options{Old: was, AcceptLoss: []string{"component.team", "component.platform", "component.owner"}}); !reflect.DeepEqual(p.Dropped, want) {
		t.Errorf("a former value: %+v", p.Dropped)
	}
}

// A compared schema that has the rename already says nothing about a value that
// went away with it, so the plan counts what it cannot judge.
func TestValuesOfAnEarlierRenameAreCounted(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, "components/api.md", "---\ntype: component\nkind: tool\n---\n")
	declared, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, execute := range []bool{false, true} {
		p := run(t, root, rename.Options{Old: declared, Execute: execute})
		if want := (migrate.Unjudged{Entities: 1, Fields: []string{"component.kind"}}); !reflect.DeepEqual(p.Unjudged, want) || len(p.Dropped) != 0 {
			t.Errorf("execute %v: %+v, dropped %+v", execute, p.Unjudged, p.Dropped)
		}
	}
	// The schema before the rename never held the value, and one with no rename
	// is not asked.
	put(t, root, "components/web.md", web)
	if p := run(t, root, rename.Options{Old: old}); p.Unjudged.Entities != 0 {
		t.Errorf("before the rename: %+v", p.Unjudged)
	}
	put(t, root, ".khub/ontology.yaml", before)
	if p := run(t, root, rename.Options{Old: old}); p.Unjudged.Entities != 0 {
		t.Errorf("no rename: %+v", p.Unjudged)
	}
}

// An entity the compared schema places and the schema now does not would drop
// out of khub, so the run names it and its file.
func TestAnEntityTheSchemaNoLongerPlacesStops(t *testing.T) {
	root, _ := workspace(t)
	place := func(path string) {
		put(t, root, ".khub/storage.yaml", strings.Replace(storage, "path: components ", "path: "+path+" ", 1))
	}
	two := strings.Replace(before, "  - { name: kind,", "  - { name: lead, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{component} has lead {String}'] }\n  - { name: kind,", 1)
	put(t, root, ".khub/ontology.yaml", two)
	place("'components/{owner}/{lead}/{slug}.md'")
	put(t, root, "components/ana/bo/x.md", "---\ntype: component\nowner: ana\nlead: bo\n---\n")
	put(t, root, "components/ana/ana/y.md", "---\ntype: component\nowner: ana\nlead: ana\n---\n")
	put(t, root, "components/ana/bo/stray.md", "---\ntype: memo\n---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	put(t, root, ".khub/ontology.yaml", ontology(`  requires: ["ComponentKind IN ('service', 'lib')"]`,
		"name: team, annotations: { khub: { renamed_from: [owner, lead] } }", "name: kind", "name: system"))
	place("'components/{team}/{team}/{slug}.md'")
	for _, execute := range []bool{false, true} {
		l := refusal(t, root, rename.Options{Old: old, Execute: execute}, "location_conflict")
		if !strings.Contains(l.Message, "component/x (components/ana/bo/x.md)") || strings.Contains(l.Message, "stray") || strings.Contains(l.Message, "component/y") {
			t.Error(l.Message)
		}
	}
	if got := read(t, root, "components/ana/ana/y.md"); !strings.Contains(got, "owner: ana") {
		t.Errorf("a refused run wrote %q", got)
	}
	p := run(t, root, rename.Options{Old: old, AcceptLoss: []string{"component"}})
	if want := []errs.Loss{{Kind: "type", Type: "component", Entities: 1}}; !reflect.DeepEqual(p.Losses, want) || len(p.Unmatched) != 0 || len(p.Migrated) != 1 {
		t.Errorf("losses %+v, unmatched %v, migrated %+v", p.Losses, p.Unmatched, p.Migrated)
	}
	if err := os.Remove(filepath.Join(root, "components/ana/bo/x.md")); err != nil {
		t.Fatal(err)
	}
	put(t, root, "components/ana/ana/x.md", "---\ntype: component\nowner: ana\n---\n")
	if p := run(t, root, rename.Options{Old: old, Execute: true}); len(p.Migrated) != 2 {
		t.Errorf("migrated %+v", p.Migrated)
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

// The refusal names the command that ran, which is not `khub upgrade`.
func TestAnUnreadableFileNamesThisCommand(t *testing.T) {
	root, old := workspace(t)
	put(t, root, ".khub/ontology.yaml", after)
	put(t, root, "private/notes.txt", "mine")
	private := filepath.Join(root, "private", "notes.txt")
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(private); err == nil {
		t.Skip("this account reads every file")
	}
	refused := refusal(t, root, rename.Options{Old: old, Execute: true}, "os_error")
	if !strings.Contains(refused.Message, "private/notes.txt") || !strings.Contains(refused.Message, "run khub schema migrate again") {
		t.Error(refused.Message)
	}
}
