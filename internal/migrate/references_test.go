package migrate_test

import (
	"reflect"
	"testing"

	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/schema"
)

func TestSavedQueriesFollowTheRenames(t *testing.T) {
	root, resolved := renamedWS(t)
	write(t, root, ".khub/queries.yaml", `# team queries
libs: { type: filed, kind: lib, owner: ana }   # ours
gaps:
  type: filed
  missing: 'owner'   # who?
both: { type: filed, owner: ana, team: bo }
loose: { owner: ana }
fine: { type: filed, team: ana, kind: library }
`)
	was := underOldNames(resolved, "filed")
	queries, templates, err := migrate.References(root, was, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	want := `# team queries
libs: { type: filed, kind: library, team: ana }   # ours
gaps:
  type: filed
  missing: 'team'   # who?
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
		{Name: "gaps", Type: "filed", Rewritten: true, Changes: []migrate.Change{{Op: val, Field: "missing", From: "owner", To: "team"}}},
		{Name: "both", Type: "filed", Changes: []migrate.Change{{Op: key, Field: "owner", From: "owner", To: "team"}}},
		{Name: "loose", Changes: []migrate.Change{{Op: key, Field: "owner", From: "owner", To: "team"}}},
	}
	if !reflect.DeepEqual(queries, rows) || len(templates) != 0 {
		t.Errorf("\n got %+v\nwant %+v", queries, rows)
	}
	again, _, err := migrate.References(root, was, resolved, fsio.AtomicWriteIn)
	if err != nil || !reflect.DeepEqual(again, rows[2:]) || read(t, root, ".khub/queries.yaml") != want {
		t.Errorf("second run: %+v, %v", again, err)
	}
}

// underOldNames is a schema whose type had the names renamedWS renames.
func underOldNames(resolved *schema.ResolvedSchema, typeName string) *schema.ResolvedSchema {
	t, _ := resolved.Types.Get(typeName)
	old := *t
	old.Attributes = schema.NewOrdered[*schema.ResolvedAttribute]()
	old.Attributes.Set("owner", &schema.ResolvedAttribute{Name: "owner"})
	old.Attributes.Set("kind", &schema.ResolvedAttribute{Name: "kind", Enum: []string{"service", "lib"}})
	out := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType]()}
	out.Types.Set(typeName, &old)
	return out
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
		queries, _, err := migrate.References(root, nil, resolved, fsio.AtomicWriteIn)
		if err != nil {
			t.Fatal(err)
		}
		if len(queries) != 1 || queries[0].Rewritten || read(t, root, ".khub/queries.yaml") != stored {
			t.Errorf("%s: %+v\n%s", option, queries, read(t, root, ".khub/queries.yaml"))
		}
	}
}

// Two former names or values that became one, or one the old schema had already,
// give the entities one answer where the query asked for a part of them. So the
// query is listed and stays as written.
func TestAQueryOverMergedNamesStaysAsWritten(t *testing.T) {
	const schemaOf = "version: \"0.1.0\"\nontology:\n  entities:\n    note:\n      attributes:\n"
	const current = "        r: { type: text, renamed_from: [r1, r2] }\n        kind: { enum: [c, d], renamed_values: { a: c, b: c } }\n"
	resolve := func(attributes string) *schema.ResolvedSchema {
		root := t.TempDir()
		write(t, root, ".khub/config.yaml", "preset: p\nversion: \"0.1.0\"\n")
		write(t, root, ".khub/ontology.yaml", schemaOf+attributes)
		write(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n")
		resolved, err := introspect.LoadSchemaAnyVocabulary(root)
		if err != nil {
			t.Fatal(err)
		}
		return resolved
	}
	const stored = "has: { type: note, has: r1 }\nmissing: { type: note, missing: r1 }\nfield: { type: note, r1: x }\nvalue: { type: note, kind: a }\n"
	for name, tt := range map[string]struct {
		was   string // the attributes before, "" for no old schema
		named bool   // the queries over r1 are rewritten
		value bool   // the query over kind is
	}{
		"both former ones":              {"        r1: { type: text }\n        r2: { type: text }\n        kind: { enum: [a, b, d] }\n", false, false},
		"the new one was there":         {"        r1: { type: text }\n        r: { type: text }\n        kind: { enum: [a, c] }\n", false, false},
		"one former one":                {"        r1: { type: text }\n        kind: { enum: [a, d] }\n", true, true},
		"no old schema":                 {"", false, false},
		"the old schema has the rename": {current, false, false},
		"the old schema renames one": {"        r: { type: text, renamed_from: [r2] }\n        r1: { type: text }\n" +
			"        kind: { enum: [c, a], renamed_values: { b: c } }\n", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var was *schema.ResolvedSchema
			if tt.was != "" {
				was = resolve(tt.was)
			}
			root := t.TempDir()
			write(t, root, ".khub/queries.yaml", stored)
			queries, _, err := migrate.References(root, was, resolve(current), fsio.AtomicWriteIn)
			if err != nil || len(queries) != 4 {
				t.Fatalf("%v %+v", err, queries)
			}
			for i, want := range []bool{tt.named, tt.named, tt.named, tt.value} {
				if queries[i].Rewritten != want || len(queries[i].Changes) != 1 {
					t.Errorf("%+v, want rewritten %v", queries[i], want)
				}
			}
			if untouched := read(t, root, ".khub/queries.yaml") == stored; untouched != !tt.named {
				t.Errorf("the file: %q", read(t, root, ".khub/queries.yaml"))
			}
		})
	}
}

// `via` walks the relations of every type and `count` counts them, so a query
// that uses either is listed whole and stays as written.
func TestAQueryWithCountOrViaStaysAsWritten(t *testing.T) {
	root, resolved := renamedWS(t)
	const stored = "count: { type: filed, owner: ana, count: [\"system>1\", \"out>2\"] }\nvia: { type: filed, under: system/core, via: system }\n"
	write(t, root, ".khub/queries.yaml", stored)
	queries, _, err := migrate.References(root, nil, resolved, fsio.AtomicWriteIn)
	if err != nil {
		t.Fatal(err)
	}
	want := []migrate.Reference{
		{Name: "count", Type: "filed", Changes: []migrate.Change{
			{Op: migrate.OpRenameKey, Field: "owner", From: "owner", To: "team"},
			{Op: migrate.OpMapValue, Field: "count", From: "system>1", To: "platform>1"}}},
		{Name: "via", Type: "filed", Changes: []migrate.Change{{Op: migrate.OpMapValue, Field: "via", From: "system", To: "platform"}}},
	}
	if got := read(t, root, ".khub/queries.yaml"); !reflect.DeepEqual(queries, want) || got != stored {
		t.Errorf("\n got %+v\nwant %+v\n%s", queries, want, got)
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
	_, templates, err := migrate.References(root, nil, resolved, fsio.AtomicWriteIn)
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
	if _, again, err := migrate.References(root, nil, resolved, fsio.AtomicWriteIn); err != nil || len(again) != 0 {
		t.Errorf("second run: %+v, %v", again, err)
	}
}
