package migrate_test

import (
	"reflect"
	"testing"

	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/migrate"
)

func TestSavedQueriesFollowTheRenames(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, ".khub/queries.yaml", `# team queries
libs: { type: filed, kind: lib, owner: ana }   # ours
gaps:
  type: filed
  missing: 'owner'   # who?
  count: ["system>1", "out>2"]
under: { type: filed, under: system/core, via: system }
both: { type: filed, owner: ana, team: bo }
loose: { owner: ana }
fine: { type: filed, team: ana, kind: library }
`)
	queries, templates, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	want := `# team queries
libs: { type: filed, kind: library, team: ana }   # ours
gaps:
  type: filed
  missing: 'team'   # who?
  count: ["platform>1", "out>2"]
under: { type: filed, under: system/core, via: platform }
both: { type: filed, owner: ana, team: bo }
loose: { owner: ana }
fine: { type: filed, team: ana, kind: library }
`
	if got := read(t, root, ".khub/queries.yaml"); got != want {
		t.Errorf("\n got: %s\nwant: %s", got, want)
	}
	key, val := migrate.OpRenameKey, migrate.OpMapValue
	rows := []migrate.Reference{
		{Name: "libs", Type: "filed", Rewritten: true, Changes: []migrate.Change{{Op: val, Field: "kind", From: "lib", To: "library"}, {Op: key, Field: "owner", From: "owner", To: "team"}}},
		{Name: "gaps", Type: "filed", Rewritten: true, Changes: []migrate.Change{{Op: val, Field: "missing", From: "owner", To: "team"}, {Op: val, Field: "count", From: "system>1", To: "platform>1"}}},
		{Name: "under", Type: "filed", Rewritten: true, Changes: []migrate.Change{{Op: val, Field: "via", From: "system", To: "platform"}}},
		{Name: "both", Type: "filed", Changes: []migrate.Change{{Op: key, Field: "owner", From: "owner", To: "team"}}},
		{Name: "loose", Changes: []migrate.Change{{Op: key, Field: "owner", From: "owner", To: "team"}}},
	}
	if !reflect.DeepEqual(queries, rows) || len(templates) != 0 {
		t.Errorf("\n got %+v\nwant %+v", queries, rows)
	}
	again, _, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
	if err != nil || !reflect.DeepEqual(again, rows[3:]) || read(t, root, ".khub/queries.yaml") != want {
		t.Errorf("second run: %+v, %v", again, err)
	}
}

func TestLensConditionsFollowTheRenames(t *testing.T) {
	root, resolved := renamedWS(t)
	const rel = ".khub/templates/filed.yaml"
	write(t, root, rel, `sections: []
lenses:
- code: a
  instruction: Ask.
  when: { owner: ana, kind: [lib, service] }   # mine
- code: b
  instruction: Ask owner.
  when:
    kind: "lib"
`)
	_, templates, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, root, rel), `sections: []
lenses:
- code: a
  instruction: Ask.
  when: { team: ana, kind: [library, service] }   # mine
- code: b
  instruction: Ask owner.
  when:
    kind: "library"
`; got != want {
		t.Errorf("\n got: %s\nwant: %s", got, want)
	}
	want := []migrate.Reference{{Name: rel, Type: "filed", Rewritten: true, Changes: []migrate.Change{
		{Op: migrate.OpRenameKey, Field: "owner", From: "owner", To: "team"},
		{Op: migrate.OpMapValue, Field: "kind", From: "lib", To: "library"},
		{Op: migrate.OpMapValue, Field: "kind", From: "lib", To: "library"},
	}}}
	if !reflect.DeepEqual(templates, want) {
		t.Errorf("got %+v", templates)
	}
	if _, again, err := migrate.References(root, resolved, fsio.AtomicWriteIn); err != nil || len(again) != 0 {
		t.Errorf("second run: %+v, %v", again, err)
	}
}
