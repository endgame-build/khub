package migrate_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/query"
	"github.com/endgame-build/khub/internal/workspace"
)

// A preset that holds every legacy shape: a type whose `decision` enum holds
// the retired type-level status values, types inheriting the base status, a
// type whose own vocabulary was renamed off status, a type that narrows status
// to values without draft, and collections in all three formats.
const ontology = `
version: "0.1.0"
ontology:
  entities:
    note: {}
    adr:
      attributes:
        decision: { enum: [proposed, accepted, rejected] }
    svc: {}
    keep:
      attributes:
        phase: { enum: [active, retired] }
    old:
      attributes:
        status: { enum: [stable, deprecated] }
    staged:
      attributes:
        status: { enum: [stable, deprecated] }
        stage: { enum: [draft, review] }
    flag:
      attributes:
        draft: { type: bool }
    row: {}
    jrow: {}
    lrow: {}
`

const storage = `
storage:
  note: { layout: file, path: notes }
  adr:  { layout: file, path: decisions }
  svc:  { layout: file, path: svcs, format: yaml }
  keep: { layout: file, path: keeps }
  old:  { layout: file, path: olds }
  staged: { layout: file, path: stageds }
  flag: { layout: file, path: flags }
  row:  { layout: collection, format: yaml, path: rows.yaml }
  jrow: { layout: collection, format: json, path: jrows.json }
  lrow: { layout: collection, format: jsonl, path: lrows.jsonl }
`

func newWS(t testing.TB) string {
	t.Helper()
	src := t.TempDir()
	write(t, src, "legacy/ontology.yaml", ontology)
	write(t, src, "legacy/storage.yaml", storage)
	root := t.TempDir()
	if _, err := workspace.Init("legacy", root, workspace.InitOptions{PresetSource: src}); err != nil {
		t.Fatalf("init: %v", err)
	}
	return root
}

func write(t testing.TB, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t testing.TB, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func run(t *testing.T, root string) *migrate.Result {
	t.Helper()
	res, err := migrate.Run(root, nil, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return res
}

func entity(t *testing.T, res *migrate.Result, id string) migrate.Entity {
	t.Helper()
	for _, e := range res.Migrated {
		if e.ID == id {
			return e
		}
	}
	t.Fatalf("%s not migrated; got %+v", id, res.Migrated)
	return migrate.Entity{}
}

func TestDraftTrueBecomesStatusDraftAndSourcesMove(t *testing.T) {
	root := newWS(t)
	write(t, root, "notes/a.md", "---\ntype: note\ntitle: A   # hand comment\ndraft: true\n"+
		"sources:\n- other\n- path/to/file.md\n---\nBody.\n")
	res := run(t, root)
	want := "---\ntype: note\ntitle: A   # hand comment\nstatus: draft\n" +
		"references:\n- other\n- path/to/file.md\n---\nBody.\n"
	if got := read(t, root, "notes/a.md"); got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
	e := entity(t, res, "note/a")
	wantChanges := []migrate.Change{
		{Op: migrate.OpRenameKey, Field: "draft", From: "draft", To: "status"},
		{Op: migrate.OpMapValue, Field: "status", From: true, To: "draft"},
		{Op: migrate.OpMoveEntries, Field: "sources", From: []any{"other", "path/to/file.md"}, To: "references"},
	}
	if !reflect.DeepEqual(e.Changes, wantChanges) || e.Reemitted {
		t.Fatalf("got %+v", e)
	}
}

func TestDraftFalseIsDroppedAndMixedSourcesSplit(t *testing.T) {
	root := newWS(t)
	write(t, root, "notes/b.md", "---\n# header\ntype: note\ndraft: false   # retired\n"+
		"sources:  # where from\n- other\n- resource: https://x.example\nreferences:\n- other\n- more\n---\n")
	res := run(t, root)
	// The changed `sources` list has its own lines rewritten and keeps the
	// comment on its key line; `references` already held every bare entry.
	want := "---\n# header\ntype: note\n" +
		"sources:  # where from\n- resource: https://x.example\nreferences:\n- other\n- more\n---\n"
	if got := read(t, root, "notes/b.md"); got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
	if e := entity(t, res, "note/b"); e.Reemitted || len(e.Changes) != 2 {
		t.Fatalf("got %+v", e)
	}
}

func TestStatusMovesToItsFieldOrMapsOntoTheBaseEnum(t *testing.T) {
	root := newWS(t)
	write(t, root, "decisions/x.md", "---\ntype: adr\nstatus: accepted  # the call\ndraft: true\n---\n")
	write(t, root, "decisions/y.md", "---\ntype: adr\nstatus: proposed\n---\n")
	write(t, root, "svcs/s.yaml", "type: svc\nstatus: active  # live\nbody: prose\n")
	write(t, root, "keeps/k.md", "---\ntype: keep\nstatus: active\ndraft: false\n---\n")
	res := run(t, root)

	if got, want := read(t, root, "decisions/x.md"),
		"---\ntype: adr\ndecision: accepted  # the call\nstatus: draft\n---\n"; got != want {
		t.Fatalf("adr x\n got: %q\nwant: %q", got, want)
	}
	// proposed is a decision value, so the decision enum wins over the map.
	if got, want := read(t, root, "decisions/y.md"), "---\ntype: adr\ndecision: proposed\n---\n"; got != want {
		t.Fatalf("adr y\n got: %q\nwant: %q", got, want)
	}
	if got, want := read(t, root, "svcs/s.yaml"), "type: svc\nstatus: stable  # live\nbody: prose\n"; got != want {
		t.Fatalf("svc\n got: %q\nwant: %q", got, want)
	}
	// A vocabulary renamed off status takes its values with it.
	if got, want := read(t, root, "keeps/k.md"), "---\ntype: keep\nphase: active\n---\n"; got != want {
		t.Fatalf("keep\n got: %q\nwant: %q", got, want)
	}
	if e := entity(t, res, "svc/s"); !reflect.DeepEqual(e.Changes,
		[]migrate.Change{{Op: migrate.OpMapValue, Field: "status", From: "active", To: "stable"}}) {
		t.Fatalf("svc changes %+v", e.Changes)
	}
}

func TestConflictLeavesTheEntityUnchanged(t *testing.T) {
	root := newWS(t)
	src := "---\ntype: note\nstatus: stable\ndraft: true\nsources:\n- other\n---\n"
	write(t, root, "notes/c.md", src)
	res := run(t, root)
	if got := read(t, root, "notes/c.md"); got != src {
		t.Fatalf("conflicted file rewritten:\n%s", got)
	}
	want := []migrate.Conflict{{ID: "note/c", Path: "notes/c.md", Field: "draft",
		Reason: "draft is true but status is 'stable'; settle it by hand"}}
	if !reflect.DeepEqual(res.Conflicts, want) || len(res.Migrated) != 0 {
		t.Fatalf("got %+v", res)
	}
}

func TestCollections(t *testing.T) {
	root := newWS(t)
	write(t, root, "rows.yaml", "# header\nr1:\n  type: row\n  draft: true   # row flag\n"+
		"# between rows\nr2:\n  type: row\n  status: proposed\n  draft: false\n# trailing\n")
	write(t, root, "jrows.json", "{\n  \"j1\": {\n    \"type\": \"jrow\",\n    \"draft\": true\n  }\n}\n")
	write(t, root, "lrows.jsonl", "{\"slug\": \"l1\", \"type\": \"lrow\", \"status\": \"archived\"}\n")
	res := run(t, root)

	if got, want := read(t, root, "rows.yaml"), "# header\nr1:\n  type: row\n  status: draft  # row flag\n"+
		"# between rows\nr2:\n  type: row\n  status: draft\n# trailing\n"; got != want {
		t.Fatalf("yaml rows\n got: %q\nwant: %q", got, want)
	}
	rows, err := canon.LoadCollection(read(t, root, "jrows.json"), "json")
	if err != nil {
		t.Fatal(err)
	}
	j1, _ := rows.Get("j1")
	if status, _ := j1.(interface{ Get(string) (any, bool) }).Get("status"); status != "draft" {
		t.Fatalf("json row status = %#v", status)
	}
	rows, err = canon.LoadCollection(read(t, root, "lrows.jsonl"), "jsonl")
	if err != nil {
		t.Fatal(err)
	}
	l1, _ := rows.Get("l1")
	if status, _ := l1.(interface{ Get(string) (any, bool) }).Get("status"); status != "deprecated" {
		t.Fatalf("jsonl row status = %#v", status)
	}
	for _, id := range []string{"row/r1", "row/r2", "jrow/j1", "lrow/l1"} {
		// yaml splices; json and jsonl carry no comments to lose.
		if e := entity(t, res, id); e.Reemitted {
			t.Fatalf("%s reported re-emitted", id)
		}
	}
}

// Every op detects its own shape, so a second run finds nothing to do.
func TestSecondRunChangesNothing(t *testing.T) {
	root := newWS(t)
	write(t, root, "notes/a.md", "---\ntype: note\ndraft: true\nsources:\n- other\n---\n")
	write(t, root, "decisions/x.md", "---\ntype: adr\nstatus: accepted\ndraft: false\n---\n")
	write(t, root, "rows.yaml", "r1:\n  type: row\n  status: active\n")
	if first := run(t, root); len(first.Migrated) != 3 {
		t.Fatalf("first run: %+v", first.Migrated)
	}
	before := map[string]string{}
	for _, rel := range []string{"notes/a.md", "decisions/x.md", "rows.yaml"} {
		before[rel] = read(t, root, rel)
	}
	second := run(t, root)
	if len(second.Migrated) != 0 || len(second.Conflicts) != 0 {
		t.Fatalf("second run: %+v", second)
	}
	for rel, text := range before {
		if read(t, root, rel) != text {
			t.Fatalf("%s moved on the second run", rel)
		}
	}
}

// A retired status that maps onto the lifecycle gives way to a true draft
// flag: the entity was unpublished, so it becomes `status: draft`, and the
// changes record the value it dropped.
func TestDraftWinsOverARetiredStatus(t *testing.T) {
	root := newWS(t)
	write(t, root, "svcs/s.yaml", "type: svc\nstatus: active  # live\ndraft: true\n")
	res := run(t, root)
	if got, want := read(t, root, "svcs/s.yaml"), "type: svc\nstatus: draft   # live\n"; got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
	want := []migrate.Change{
		{Op: migrate.OpMapValue, Field: "status", From: "active", To: "draft"},
		{Op: migrate.OpDeleteKey, Field: "draft", From: true},
	}
	if e := entity(t, res, "svc/s"); !reflect.DeepEqual(e.Changes, want) {
		t.Fatalf("got %+v", e.Changes)
	}
	// A lifecycle status already written disagrees with the flag: a conflict.
	write(t, root, "svcs/t.yaml", "type: svc\nstatus: deprecated\ndraft: true\n")
	if res := run(t, root); len(res.Conflicts) != 1 || res.Conflicts[0].ID != "svc/t" {
		t.Fatalf("got %+v", res)
	}
}

// A type whose status enum lacks draft cannot take `status: draft`: the entity
// stays and the conflict names the full upgrade. A false flag still goes.
func TestDraftWaitsForAStatusThatAcceptsIt(t *testing.T) {
	root := newWS(t)
	src := "---\ntype: old\ndraft: true\n---\n"
	write(t, root, "olds/o.md", src)
	write(t, root, "olds/p.md", "---\ntype: old\nstatus: stable\ndraft: false\n---\n")
	res := run(t, root)
	if got := read(t, root, "olds/o.md"); got != src {
		t.Fatalf("rewritten:\n%s", got)
	}
	if len(res.Conflicts) != 1 || !strings.Contains(res.Conflicts[0].Reason, "without --no-schema") {
		t.Fatalf("conflicts %+v", res.Conflicts)
	}
	if got, want := read(t, root, "olds/p.md"), "---\ntype: old\nstatus: stable\n---\n"; got != want {
		t.Fatalf("\n got: %q\nwant: %q", got, want)
	}
}

// A type that declares `draft` owns it: never migrated, never the publish flag.
func TestAnOwnDraftFieldIsDomainData(t *testing.T) {
	root := newWS(t)
	src := "---\ntype: flag\ndraft: true\n---\n"
	write(t, root, "flags/f.md", src)
	write(t, root, "notes/n.md", "---\ntype: note\ndraft: true\n---\n")
	got, err := query.Query(root, query.Filters{DraftOnly: true}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Type != "note" {
		t.Fatalf("drafts = %+v", got)
	}
	if res := run(t, root); len(res.Conflicts) != 0 || read(t, root, "flags/f.md") != src {
		t.Fatalf("own draft migrated: %+v", res)
	}
}

// A file the scan read but the edit-altitude reader refuses is a conflict,
// not a failed upgrade.
func TestUnreadableFileIsAConflict(t *testing.T) {
	root := newWS(t)
	src := "---\ntype: note\ndraft: true\n----\nBody.\n"
	write(t, root, "notes/u.md", src)
	res := run(t, root)
	if len(res.Conflicts) != 1 || res.Conflicts[0].ID != "note/u" ||
		!strings.HasPrefix(res.Conflicts[0].Reason, "unreadable: ") {
		t.Fatalf("got %+v", res.Conflicts)
	}
	if read(t, root, "notes/u.md") != src {
		t.Fatal("unreadable file rewritten")
	}
}

// A date-only `stale_after` is an OKF 0.3 timestamp (the start of that day in
// UTC), so upgrade leaves it as written, unquoted or quoted.
func TestDateOnlyStaleAfterIsLeftAlone(t *testing.T) {
	root := newWS(t)
	d := "---\ntype: note\nstale_after: 2026-12-31  # review by\n---\n"
	q := "---\ntype: note\nstale_after: '2026-12-31'\n---\n"
	write(t, root, "notes/d.md", d)
	write(t, root, "notes/q.md", q)
	if res := run(t, root); len(res.Migrated) != 0 {
		t.Fatalf("migrated %+v", res.Migrated)
	}
	if read(t, root, "notes/d.md") != d || read(t, root, "notes/q.md") != q {
		t.Fatal("a date-only stale_after was rewritten")
	}
}

// Lens verdicts in `verified` move to the end of `x-khub-lenses` in their
// order. A `verified` of verdicts alone is renamed, so its comments stay; the
// reviews stay where they are; a second run changes nothing.
func TestLensVerdictsMoveToTheExtensionKey(t *testing.T) {
	root := newWS(t)
	write(t, root, "notes/only.md", "---\ntype: note\nverified:   # verdicts\n"+
		"- {by: agent/x, at: 2026-01-02T00:00:00Z, lens: a, verdict: pass}\n---\nBody.\n")
	write(t, root, "notes/mixed.md", "---\ntype: note\nverified:\n"+
		"- {by: human:a, at: 2026-01-01T00:00:00Z}\n"+
		"- {by: agent/x, at: 2026-01-02T00:00:00Z, lens: a, verdict: pass}\n"+
		"x-khub-lenses:\n- {by: agent/x, at: 2026-01-03T00:00:00Z, lens: b, verdict: fail}\n---\n")
	write(t, root, "rows.yaml", "r1:\n  type: row\n  verified:\n  - {by: agent/x, lens: a}\n")
	res := run(t, root)

	if got, want := read(t, root, "notes/only.md"), "---\ntype: note\nx-khub-lenses:   # verdicts\n"+
		"- {by: agent/x, at: 2026-01-02T00:00:00Z, lens: a, verdict: pass}\n---\nBody.\n"; got != want {
		t.Fatalf("only\n got: %q\nwant: %q", got, want)
	}
	mixed := read(t, root, "notes/mixed.md")
	v, l := strings.Index(mixed, "verified:"), strings.Index(mixed, "x-khub-lenses:")
	if v < 0 || l < v || strings.Contains(mixed[v:l], "lens:") || !strings.Contains(mixed[v:l], "human:a") ||
		strings.Index(mixed, "lens: b") > strings.Index(mixed, "lens: a") {
		t.Fatalf("mixed: reviews stay, verdicts follow the existing ones:\n%s", mixed)
	}
	for _, id := range []string{"note/only", "note/mixed", "row/r1"} {
		c := entity(t, res, id).Changes
		if len(c) != 1 || c[0].Op != migrate.OpMoveEntries || c[0].Field != "verified" || c[0].To != "x-khub-lenses" {
			t.Fatalf("%s changes = %+v", id, c)
		}
	}
	if got := read(t, root, "rows.yaml"); strings.Contains(got, "verified") || !strings.Contains(got, "x-khub-lenses") {
		t.Fatalf("row:\n%s", got)
	}
	if second := run(t, root); len(second.Migrated) != 0 || len(second.Conflicts) != 0 {
		t.Fatalf("second run: %+v", second)
	}
}

// A lifecycle value a narrowed status enum lacks never moves: `status: draft`
// moved to a field whose enum holds `draft` would read as stable.
func TestALifecycleStatusNeverMoves(t *testing.T) {
	root := newWS(t)
	src := "---\ntype: staged\nstatus: draft\n---\n"
	write(t, root, "stageds/s.md", src)
	run(t, root)
	if got := read(t, root, "stageds/s.md"); got != src {
		t.Fatalf("rewritten:\n%s", got)
	}
}

// A file of several YAML documents whose migration would need its first
// document re-emitted is a conflict, left as written, and the run goes on.
func TestSeveralDocumentsAreAConflict(t *testing.T) {
	root := newWS(t)
	several := "{type: svc, draft: false, title: S}\n---\nother: document\n"
	write(t, root, "svcs/s.yaml", several)
	write(t, root, "notes/n.md", "---\ntype: note\ndraft: true\n---\n")
	res := run(t, root)
	if got := read(t, root, "svcs/s.yaml"); got != several {
		t.Fatalf("rewritten:\n%s", got)
	}
	if len(res.Conflicts) != 1 || res.Conflicts[0].ID != "svc/s" || !strings.HasPrefix(res.Conflicts[0].Reason, "unwritable: ") {
		t.Fatalf("conflicts %+v", res.Conflicts)
	}
	entity(t, res, "note/n")
}

// What khub 0.38.0 read differently is listed and left as written, beside a
// migration of the same file or without one, in md, yaml and a yaml
// collection. Quoting it ends the listing.
func TestRereadValuesAreListedAndKept(t *testing.T) {
	root := newWS(t)
	files := map[string]string{
		"notes/a.md":  "---\ntype: note\narea: no\nmode: 0777\n---\n",
		"notes/b.md":  "---\ntype: note\nstatus: draft\non: x\n---\n",
		"notes/c.md":  "---\ntype: note\narea: 'no'\nyear: 2026\n---\n",
		"notes/d.md":  "---\ntype: note\narea: fin\ttech\nn: 1\t2\n---\n",
		"notes/e.md":  "---\ntype: note\nbase: &b {title: T}\nsources:\n- <<: *b\n  id: s1\n---\n",
		"svcs/s.yaml": "type: svc\narea: no\nnote: a\tb\n",
		"rows.yaml":   "one:\n  area: no\ntwo:\n  note: a\tb\n  under: _1\n",
	}
	for rel, text := range files {
		write(t, root, rel, text)
	}
	write(t, root, "notes/b.md", "---\ntype: note\ndraft: yes\non: x\n---\n")
	type changes = []migrate.Change
	want := []migrate.Entity{
		{ID: "note/a", Path: "notes/a.md", Changes: changes{
			{Op: migrate.OpMapValue, Field: "area", From: false, To: "no"},
			{Op: migrate.OpMapValue, Field: "mode", From: int64(511), To: int64(777)}}},
		{ID: "note/b", Path: "notes/b.md", Changes: changes{
			{Op: migrate.OpRenameKey, Field: "true", From: "true", To: "on"}}},
		{ID: "note/d", Path: "notes/d.md", Changes: changes{
			{Op: migrate.OpMapValue, Field: "area", From: "fintech", To: "fin\ttech"},
			{Op: migrate.OpMapValue, Field: "n", From: int64(12), To: "1\t2"}}},
		{ID: "note/e", Path: "notes/e.md", Changes: changes{
			{Op: migrate.OpReorderKeys, Field: "sources[0]", From: []any{"title", "id"}, To: []any{"id", "title"}}}},
		{ID: "svc/s", Path: "svcs/s.yaml", Changes: changes{
			{Op: migrate.OpMapValue, Field: "note", From: "ab", To: "a\tb"}}},
		{ID: "row/two", Path: "rows.yaml", Changes: changes{
			{Op: migrate.OpMapValue, Field: "note", From: "ab", To: "a\tb"},
			{Op: migrate.OpMapValue, Field: "under", From: int64(1), To: "_1"}}},
	}
	for range 2 { // the list stands until the files change
		if res := run(t, root); !reflect.DeepEqual(res.Reread, want) {
			t.Errorf("reread = %+v", res.Reread)
		}
	}
	for rel, text := range files {
		if got := read(t, root, rel); got != text {
			t.Errorf("%s was rewritten:\n%s", rel, got)
		}
	}
}

// A field the migration wrote is reported there: what moved out of `sources`,
// and what the rewrite quoted, is not listed where it was.
func TestRereadsFollowAMigratedField(t *testing.T) {
	root := newWS(t)
	write(t, root, "decisions/m.md", "---\ntype: adr\narea: no\nsources:\n- no\n- 0777\n- {id: s1, title: off}\n---\n")
	res := run(t, root)
	if len(entity(t, res, "adr/m").Changes) == 0 {
		t.Fatal("nothing moved")
	}
	want := []migrate.Change{{Op: migrate.OpMapValue, Field: "area", From: false, To: "no"}}
	if len(res.Reread) != 1 || !reflect.DeepEqual(res.Reread[0].Changes, want) {
		t.Errorf("reread = %+v\nfile:\n%s", res.Reread, read(t, root, "decisions/m.md"))
	}
}

// Two keys that now read as one name make the file unreadable, and upgrade
// says which.
func TestAKeyCollisionIsAConflict(t *testing.T) {
	root := newWS(t)
	write(t, root, "notes/k.md", "---\ntype: note\nm: {010: a, 10: b}\n---\n")
	write(t, root, "notes/bad.md", "---\ntype: note\nm: [\n---\n")
	want := []migrate.Conflict{{Path: "notes/k.md", Field: "10", Reason: "unreadable: keys 010 and 10 both read as '10'"}}
	if res := run(t, root); !reflect.DeepEqual(res.Conflicts, want) {
		t.Errorf("conflicts = %+v", res.Conflicts)
	}
}
