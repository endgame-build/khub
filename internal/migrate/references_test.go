package migrate_test

import (
	"reflect"
	"testing"

	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
)

func TestSavedQueriesFollowTheRenames(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, ".khub/queries.yaml", `# team queries
libs: { type: filed, kind: lib, owner: ana }   # ours
gaps:
  type: filed
  missing: 'owner'   # who?
  count: ["system>1", "out>2", "system>1"]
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
  count: ["platform>1", "out>2", "platform>1"]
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

// A query cannot filter on a field named like one of its options, so the
// former name stays and the query is listed for the author.
func TestAQueryKeepsANameThatWouldBecomeAnOption(t *testing.T) {
	for _, option := range []string{"tag", "limit"} {
		root := t.TempDir()
		write(t, root, ".khub/config.yaml", "preset: p\nversion: \"0.1.0\"\n")
		write(t, root, ".khub/ontology.yaml", "version: \"0.1.0\"\nontology:\n  entities:\n    note:\n      attributes:\n        "+
			option+": { type: text, renamed_from: [owner] }\n")
		write(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n")
		const stored = "mine: { type: note, owner: ana }\n"
		write(t, root, ".khub/queries.yaml", stored)
		resolved, err := introspect.LoadSchemaAnyVocabulary(root)
		if err != nil {
			t.Fatal(err)
		}
		queries, _, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
		if err != nil {
			t.Fatal(err)
		}
		if len(queries) != 1 || queries[0].Rewritten || read(t, root, ".khub/queries.yaml") != stored {
			t.Errorf("%s: %+v\n%s", option, queries, read(t, root, ".khub/queries.yaml"))
		}
	}
}

// `count` and `via` take relations alone, so a query that uses a relation which
// became a field is listed and stays as written.
func TestAQueryOverARelationThatBecameAField(t *testing.T) {
	for name, more := range map[string]string{
		"on every type": "",
		"on one of two": "    memo:\n      relations:\n        refers_to: { to: any, renamed_from: [cites] }\n",
	} {
		t.Run(name, func(t *testing.T) { queryOverAField(t, more) })
	}
}

func queryOverAField(t *testing.T, more string) {
	t.Helper()
	root := t.TempDir()
	write(t, root, ".khub/config.yaml", "preset: p\nversion: \"0.1.0\"\n")
	write(t, root, ".khub/ontology.yaml", "version: \"0.1.0\"\nontology:\n  entities:\n    system: {}\n    note:\n"+
		"      attributes:\n        host: { type: text, renamed_from: [cites] }\n"+more)
	storage := "storage:\n  system: { layout: file, path: systems }\n  note: { layout: file, path: notes }\n"
	if more != "" {
		storage += "  memo: { layout: file, path: memos }\n"
	}
	write(t, root, ".khub/storage.yaml", storage)
	const count, via = "count: { type: note, count: [\"cites>0\"] }\n", "via: { type: note, under: system/core, via: cites }\n"
	write(t, root, ".khub/queries.yaml", count+"has: { type: note, has: cites }\n"+via)
	resolved, err := introspect.LoadSchemaAnyVocabulary(root)
	if err != nil {
		t.Fatal(err)
	}
	queries, _, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	if len(queries) != 3 || queries[0].Rewritten || !queries[1].Rewritten || queries[2].Rewritten {
		t.Errorf("%+v", queries)
	}
	if got, want := read(t, root, ".khub/queries.yaml"), count+"has: { type: note, has: host }\n"+via; got != want {
		t.Errorf("\n got: %s\nwant: %s", got, want)
	}
}

// `via` walks every type, so it is rewritten only where the new name walks the
// edges the former one did.
func TestViaIsRewrittenOnlyWhenItWalksTheSameEdges(t *testing.T) {
	const parent = "{ to: any, renamed_from: [cites] }"
	for name, tt := range map[string]struct {
		note, memo string
		rewritten  bool
	}{
		"one type renames it":                  {"parent: " + parent, "", true},
		"every type renames it alike":          {"parent: " + parent, "parent: " + parent, true},
		"another type has the new name":        {"parent: " + parent, "parent: { to: any }", false},
		"another relation inverts to the name": {"parent: " + parent, "child: { to: any, inverse: parent }", false},
		"another type keeps the former name":   {"parent: " + parent, "cites: { to: any }", false},
		"two types rename it apart":            {"parent: " + parent, "above: " + parent, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			memo := "    memo: {}\n"
			if tt.memo != "" {
				memo = "    memo:\n      relations:\n        " + tt.memo + "\n"
			}
			write(t, root, ".khub/config.yaml", "preset: p\nversion: \"0.1.0\"\n")
			write(t, root, ".khub/ontology.yaml", "version: \"0.1.0\"\nontology:\n  entities:\n    note:\n      relations:\n        "+tt.note+"\n"+memo)
			write(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n  memo: { layout: file, path: memos }\n")
			write(t, root, ".khub/queries.yaml", "up: { type: note, has: cites, under: memo/m, via: cites }\n")
			resolved, err := introspect.LoadSchemaAnyVocabulary(root)
			if err != nil {
				t.Fatal(err)
			}
			queries, _, err := migrate.References(root, resolved, fsio.AtomicWriteIn)
			if err != nil {
				t.Fatal(err)
			}
			if len(queries) != 1 || queries[0].Rewritten != tt.rewritten {
				t.Errorf("%+v", queries)
			}
		})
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
