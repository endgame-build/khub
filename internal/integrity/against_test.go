package integrity

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/schema"
)

const ratedOntology = `ontology:
  entities:
    note:
      attributes:
        label: { type: text }
        size: { type: text }
        kind: { enum: [big, small] }
        marks: { type: list, items: { type: text } }
        steps: { type: list, items: { type: object, fields: { do: { type: text }, by: { type: text } } } }
      relations:
        cites: { to: note, many: true }
        next: { to: note }
    vendor: {}
    gone: {}
    empty: {}
`

const ratedStorage = `storage:
  note: { layout: file, path: notes }
  vendor: { layout: collection, format: yaml, path: vendors.yaml }
  gone: { layout: folder, path: gone }
  empty: { layout: file, path: empty }
`

func ratedWorkspace(t *testing.T) (string, *schema.ResolvedSchema) {
	t.Helper()
	root := t.TempDir()
	for name, text := range map[string]string{
		".khub/ontology.yaml": ratedOntology,
		".khub/storage.yaml":  ratedStorage,
		"notes/a.md":          "---\ntype: note\n" + stamped + "label: red\nsize: '3'\nkind: big\nmarks: [red, 2x]\ncites: [b, c]\nnext: b\nsteps:\n  - do: x\n    by: me\n---\n",
		"notes/b.md":          "---\ntype: note\n" + stamped + "label: blue\nkind: small\ncites: [a]\n---\n",
		"notes/c.md":          "---\ntype: note\n" + stamped + "status: draft\n---\n",
		"notes/bad.md":        "---\ntype: note\n" + stamped + "size: big\nkind: huge\ntopic: red\n---\n",
		"gone/g/_index.md":    "---\ntype: gone\n" + stamped + "---\n",
		"vendors.yaml":        "acme:\n  " + stamped + "  title: Acme\n",
	} {
		writeRaw(t, root, name, text)
	}
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	return root, old
}

func TestRateChanges(t *testing.T) {
	ontology := func(pairs ...string) string {
		out := ratedOntology
		for i := 0; i < len(pairs); i += 2 {
			if !strings.Contains(out, pairs[i]) {
				t.Fatalf("the ontology has no %q", pairs[i])
			}
			out = strings.Replace(out, pairs[i], pairs[i+1], 1)
		}
		return out
	}
	storage := func(old, new string) string { return strings.Replace(ratedStorage, old, new, 1) }
	for _, c := range []struct {
		name  string
		files map[string]string
		want  map[string]string // `op path` without `types.` → `rating entities`
	}{
		{"nothing changed", nil, map[string]string{}},
		{"removals are judged by what entities hold", map[string]string{
			".khub/ontology.yaml": ontology("        size: { type: text }\n", "", "        next: { to: note }\n", "", "    gone: {}\n    empty: {}\n", ""),
			".khub/storage.yaml":  storage("  gone: { layout: folder, path: gone }\n  empty: { layout: file, path: empty }\n", ""),
		}, map[string]string{
			"removed note.attributes.size": "loses_data 2",
			"removed note.relations.next":  "loses_data 1",
			"removed gone":                 "loses_data 1",
			"removed empty":                "safe 0",
		}},
		{"a key inside an object", map[string]string{
			".khub/ontology.yaml": ontology(", by: { type: text }", ""),
		}, map[string]string{"changed note.attributes.steps.items.fields": "loses_data 1"}},
		{"a field that becomes a relation is still read", map[string]string{
			".khub/ontology.yaml": ontology("        size: { type: text }\n", "", "        next: { to: note }\n", "        next: { to: note }\n        size: { to: note }\n"),
		}, map[string]string{"removed note.attributes.size": "safe 0", "added note.relations.size": "needs_data 2"}},
		{"values are judged newly, so one that already failed does not count", map[string]string{
			".khub/ontology.yaml": ontology("[big, small]", "[big]"),
		}, map[string]string{"changed note.attributes.kind.enum": "needs_data 1"}},
		{"a wider enum and a default are safe", map[string]string{
			".khub/ontology.yaml": ontology("[big, small]", "[big, small, huge]", "label: { type: text }", "label: { type: text, default: red }"),
		}, map[string]string{"changed note.attributes.kind.enum": "safe 0", "changed note.attributes.label.default": "safe 0"}},
		{"required spares drafts", map[string]string{
			".khub/ontology.yaml": ontology("label: { type: text }", "label: { type: text, required: true }", "next: { to: note }", "next: { to: note, required: true }"),
		}, map[string]string{"changed note.attributes.label.required": "needs_data 1", "changed note.relations.next.required": "needs_data 2"}},
		{"an added field that entities already misuse", map[string]string{
			".khub/ontology.yaml": ontology("size: { type: text }", "size: { type: text }\n        topic: { enum: [blue] }\n        fresh: { type: text }"),
		}, map[string]string{"added note.attributes.topic": "needs_data 1", "added note.attributes.fresh": "safe 0"}},
		{"cardinality, targets and cycles", map[string]string{
			".khub/ontology.yaml": ontology("cites: { to: note, many: true }", "cites: { to: note, acyclic: true }", "next: { to: note }", "next: { to: vendor }"),
		}, map[string]string{
			"changed note.relations.cites.many":    "needs_data 1",
			"changed note.relations.cites.acyclic": "needs_data 2",
			"changed note.relations.next.to":       "needs_data 1",
		}},
		{"each constraint of one field answers for itself", map[string]string{
			".khub/ontology.yaml": ontology("size: { type: text }", "size: { type: number, pattern: '.*' }"),
		}, map[string]string{"changed note.attributes.size.type": "needs_data 1", "changed note.attributes.size.pattern": "safe 0"}},
		{"and each constraint of a list's items", map[string]string{
			".khub/ontology.yaml": ontology("marks: { type: list, items: { type: text } }", "marks: { type: list, items: { type: number, pattern: '.*' } }"),
		}, map[string]string{"changed note.attributes.marks.items.type": "needs_data 1", "changed note.attributes.marks.items.pattern": "safe 0"}},
		{"a dropped key is lost to the change that drops it", map[string]string{
			".khub/ontology.yaml": ontology("items: { type: object, fields: { do: { type: text }, by: { type: text } } }", "items: { type: object, default: { do: x }, fields: { do: { type: text } } }"),
		}, map[string]string{"changed note.attributes.steps.items.fields": "loses_data 1", "changed note.attributes.steps.items.default": "safe 0"}},
		{"an object that starts to declare its keys loses the others", map[string]string{
			".khub/ontology.yaml": ontology("size: { type: text }", "size: { type: text }\n        home: { type: object, fields: { street: { type: text } } }", "label: { type: text }", "label: { type: object, fields: { hue: { type: text } } }"),
			"notes/d.md":          "---\ntype: note\n" + stamped + "label: { tone: dark }\n---\n",
		}, map[string]string{
			"added note.attributes.home":         "safe 0",
			"changed note.attributes.label.type": "needs_data 2", // the text values
			"added note.attributes.label.fields": "loses_data 1",
		}},
		{"changes that drop a key only together share it", map[string]string{
			".khub/ontology.yaml": ontology("steps: { type: list, items: { type: object, fields: { do: { type: text }, by: { type: text } } } }", "steps: { type: object, default: { do: x }, fields: { do: { type: text } } }"),
		}, map[string]string{
			"changed note.attributes.steps.type":    "loses_data 1",
			"changed note.attributes.steps.default": "safe 0",
			"added note.attributes.steps.fields":    "loses_data 1",
			"removed note.attributes.steps.items":   "loses_data 1",
		}},
		{"constraints that report an entity only together share it", map[string]string{
			".khub/ontology.yaml": ontology("kind: { enum: [big, small] }", "kind: { type: text, pattern: 'b.*' }"),
		}, map[string]string{"changed note.attributes.kind.enum": "needs_data 1", "changed note.attributes.kind.pattern": "needs_data 1"}},
		{"each constraint of one relation answers for itself", map[string]string{
			".khub/ontology.yaml": ontology("cites: { to: note, many: true }", "cites: { to: [note, vendor] }"),
		}, map[string]string{"changed note.relations.cites.to": "safe 0", "changed note.relations.cites.many": "needs_data 1"}},
		{"each part of an id scheme answers for itself", map[string]string{
			".khub/storage.yaml": storage("path: notes }", "path: notes, id_prefix: nt, id_ordinal: true }"),
		}, map[string]string{"changed note.id_prefix": "needs_data 4", "added note.id_ordinal": "safe 0"}},
		{"a new place loses what stays in the old one", map[string]string{
			".khub/storage.yaml": storage("path: notes", "path: memos"),
			"memos/a.md":         "---\ntype: note\n" + stamped + "---\n",
		}, map[string]string{"changed note.path": "loses_data 3"}},
		{"an id scheme the slugs do not follow", map[string]string{
			".khub/storage.yaml": storage("path: notes }", "path: notes, id_prefix: nt }"),
		}, map[string]string{"changed note.id_prefix": "needs_data 4"}},
		{"a template the bodies do not follow", map[string]string{
			".khub/storage.yaml":        storage("path: notes }", "path: notes, template: memo }"),
			".khub/templates/memo.yaml": "sections:\n  - heading: Why\n",
		}, map[string]string{"changed note.template": "needs_data 4"}},
		{"a new type reads files that were not read", map[string]string{
			".khub/ontology.yaml": ontology("    empty: {}\n", "    empty: {}\n    memo: { attributes: { due: { type: date, required: true } } }\n    calm: {}\n    prd: {}\n"),
			".khub/storage.yaml":  ratedStorage + "  memo: { layout: file, path: memos }\n  calm: { layout: file, path: calm }\n  prd: { layout: singleton, path: prd.md }\n",
			".khub/policy.yaml":   "policy:\n  prd: { required: true }\n",
			"memos/one.md":        "---\ntype: memo\n" + stamped + "---\n",
			"calm/one.md":         "---\ntype: calm\n" + stamped + "---\n",
		}, map[string]string{"added memo": "needs_data 1", "added calm": "safe 0", "added prd": "needs_data 0"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, old := ratedWorkspace(t)
			for name, text := range c.files {
				writeRaw(t, root, name, text)
			}
			changes, err := RateChanges(root, old)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, c := range changes {
				got[c.Op+" "+strings.Join(c.Path[1:], ".")] = strings.TrimSuffix(strings.TrimSuffix(c.Rating+" "+count(c.Entities, "x", "x"), "x"), " ")
			}
			for k, v := range c.want {
				if got[k] != v {
					t.Errorf("%s = %q, want %q", k, got[k], v)
				}
			}
			if len(got) != len(c.want) {
				t.Errorf("rows = %v", got)
			}
		})
	}
}

// What khub cannot read in a removed type's storage, or at the place a type
// moved from, is lost with the entities there.
func TestRateChangesCountsWhatItCannotRead(t *testing.T) {
	const ontology = "ontology:\n  entities:\n    memo: {}\n"
	const storage = "storage:\n  memo: { layout: file, path: memos }\n"
	workspace := func(t *testing.T) (string, *schema.ResolvedSchema) {
		root := t.TempDir()
		for name, text := range map[string]string{
			".khub/ontology.yaml": ontology + "    note: {}\n    vendor: {}\n",
			".khub/storage.yaml":  storage + "  note: { layout: file, path: notes }\n  vendor: { layout: collection, format: yaml, path: vendors.yaml }\n",
			"README.md":           "x\n",
			"notes/a.md":          "---\ntype: note\n" + stamped + "---\n",
			"notes/b.md":          "---\ntitle: a: b\n---\n",
			"memos/b.md":          "---\ntitle: a: b\n---\n",
			"vendors.yaml":        "a:\n  " + stamped + "b: oops\n",
		} {
			writeRaw(t, root, name, text)
		}
		if err := os.Symlink(filepath.FromSlash("../README.md"), filepath.Join(root, "notes", "far.md")); err != nil {
			t.Skip(err)
		}
		old, err := introspect.LoadSchemaAnyVocabulary(root)
		if err != nil {
			t.Fatal(err)
		}
		return root, old
	}
	for _, c := range []struct {
		name, ontology, storage string
		want                    []string
	}{
		{"removed types", ontology, storage, []string{
			"removed note loses_data 1 [notes/b.md notes/far.md]", "removed vendor loses_data 0 [vendors.yaml]",
		}},
		{"moved types", ontology + "    note: {}\n    vendor: {}\n", storage + "  note: { layout: file, path: new }\n  vendor: { layout: collection, format: yaml, path: new.yaml }\n", []string{
			"changed note.path loses_data 1 [notes/b.md notes/far.md]", "changed vendor.path loses_data 0 [vendors.yaml]",
		}},
		{"a type that moves where it is read now", "ontology:\n  entities:\n    vendor: {}\n    memo: {}\n", "storage:\n  memo: { layout: file, path: 'memos/{slug}.md' }\n  vendor: { layout: collection, format: yaml, path: vendors.yaml }\n", []string{
			"changed memo.path safe 0 []", "added memo.paths safe 0 []", "removed note loses_data 1 [notes/b.md notes/far.md]",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root, old := workspace(t)
			writeRaw(t, root, ".khub/ontology.yaml", c.ontology)
			writeRaw(t, root, ".khub/storage.yaml", c.storage)
			changes, err := RateChanges(root, old)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, c := range changes {
				got = append(got, fmt.Sprintf("%s %s %s %d %v", c.Op, strings.Join(c.Path[1:], "."), c.Rating, c.Entities, c.Unreadable))
			}
			if !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// Changes to the policy alone: a relation value that may no longer be a path,
// a singleton that is now required, and an orphan exemption.
func TestRateChangesOfThePolicy(t *testing.T) {
	root := t.TempDir()
	for name, text := range map[string]string{
		".khub/ontology.yaml": "ontology:\n  entities:\n    note: { relations: { cites: { to: any, many: true } } }\n    guide: {}\n    plan: {}\n",
		".khub/storage.yaml":  "storage:\n  note: { layout: file, path: notes }\n  guide: { layout: singleton, path: guide.md }\n  plan: { layout: singleton, path: plan.md }\n",
		".khub/policy.yaml":   "policy:\n  note: { path_refs: true }\n",
		"docs/brief.txt":      "brief\n",
		"guide.md":            "---\ntype: guide\n" + stamped + "---\n",
		"notes/a.md":          "---\ntype: note\n" + stamped + "cites: [docs/brief.txt]\n---\n",
		"notes/b.md":          "---\ntype: note\n" + stamped + "cites: [a]\n---\n",
	} {
		writeRaw(t, root, name, text)
	}
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, root, ".khub/policy.yaml", "policy:\n  note: { orphan: true }\n  guide: { required: true }\n  plan: { required: true }\n")
	got := ratedRows(t, root, old)
	want := []string{"changed note.orphan safe 0", "removed note.path_refs needs_data 1", "changed guide.required safe 0", "changed plan.required needs_data 0"}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// Each member of a by-value prefix is a row of its own.
func TestRateChangesOfPrefixMembers(t *testing.T) {
	const ontology = "ontology:\n  entities:\n    note:\n      attributes:\n        kind: { enum: [big, small, odd], required: true }\n        size: { enum: [big, small, odd], required: true }\n"
	storage := func(prefix string) string {
		return "storage:\n  note: { layout: file, path: notes, id_prefix: " + prefix + " }\n"
	}
	for _, c := range []struct {
		name, prefix string
		want         []string
	}{
		{"members", "{ by: kind, map: { big: bi, small: si, odd: od } }", []string{
			"changed note.id_prefix.map.big needs_data 1", "changed note.id_prefix.map.small safe 0",
		}},
		{"the deciding field", "{ by: size, map: { big: bg, small: sm, odd: ox } }", []string{
			"changed note.id_prefix.by needs_data 1", "changed note.id_prefix.map.odd safe 0",
		}},
		{"one prefix for all", "nt", []string{"changed note.id_prefix needs_data 1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeRaw(t, root, ".khub/ontology.yaml", ontology)
			writeRaw(t, root, ".khub/storage.yaml", storage("{ by: kind, map: { big: bg, small: sm, odd: od } }"))
			writeRaw(t, root, "notes/bg-one.md", "---\ntype: note\n"+stamped+"kind: big\nsize: small\n---\n")
			old, err := introspect.LoadSchema(root)
			if err != nil {
				t.Fatal(err)
			}
			writeRaw(t, root, ".khub/storage.yaml", storage(c.prefix))
			if got := ratedRows(t, root, old); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// A relation added while path references go away is behind its own findings.
func TestRateChangesOfAnAddedRelationWithoutPathRefs(t *testing.T) {
	root := t.TempDir()
	writeRaw(t, root, ".khub/ontology.yaml", "ontology:\n  entities:\n    note: {}\n")
	writeRaw(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n")
	writeRaw(t, root, ".khub/policy.yaml", "policy:\n  note: { path_refs: true }\n")
	writeRaw(t, root, "notes/a.md", "---\ntype: note\n"+stamped+"cites: [gone]\n---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, root, ".khub/ontology.yaml", "ontology:\n  entities:\n    note: { relations: { cites: { to: note, many: true } } }\n")
	writeRaw(t, root, ".khub/policy.yaml", "policy: {}\n")
	want := []string{"added note.relations.cites needs_data 1", "removed note.path_refs safe 0"}
	if got := ratedRows(t, root, old); !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// An edge into a removed type dangles whatever else changed on its relation.
func TestRateChangesBlamesNoFacetForARemovedTarget(t *testing.T) {
	root := t.TempDir()
	ontology := "ontology:\n  entities:\n    note: { relations: { cites: { to: any } } }\n"
	storage := "storage:\n  note: { layout: file, path: notes }\n"
	writeRaw(t, root, ".khub/ontology.yaml", ontology+"    gone: {}\n")
	writeRaw(t, root, ".khub/storage.yaml", storage+"  gone: { layout: file, path: gone }\n")
	writeRaw(t, root, "notes/a.md", "---\ntype: note\n"+stamped+"cites: g\n---\n")
	writeRaw(t, root, "gone/g.md", "---\ntype: gone\n"+stamped+"---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	writeRaw(t, root, ".khub/ontology.yaml", strings.Replace(ontology, "to: any", "to: any, many: true", 1))
	writeRaw(t, root, ".khub/storage.yaml", storage)
	want := []string{"changed note.relations.cites.many safe 0", "removed gone loses_data 1"}
	if got := ratedRows(t, root, old); !slices.Equal(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

// check looks for a cycle in the edges of every type that has the predicate, so
// a change that makes it acyclic on one type answers for the others too.
func TestRateChangesCountsACycleInEveryType(t *testing.T) {
	const memo = "    memo: { relations: { cites: { to: any }, next: { to: any } } }\n"
	both := func(note string) string { return "ontology:\n  entities:\n" + note + memo }
	plain := both("    note: { relations: { cites: { to: any } } }\n")
	for _, c := range []struct {
		name, old, cur string
		want           []string
	}{
		{"a facet", plain, both("    note: { relations: { cites: { to: any, acyclic: true } } }\n"),
			[]string{"changed note.relations.cites.acyclic needs_data 2"}},
		{"an added relation", both("    note: {}\n"), both("    note: { relations: { cites: { to: any, acyclic: true } } }\n"),
			[]string{"added note.relations.cites needs_data 2"}},
		{"an added type", both(""), both("    note: { relations: { cites: { to: any, acyclic: true } } }\n"),
			[]string{"added note needs_data 2"}},
		{"another predicate", plain, both("    note: { relations: { cites: { to: any }, backs: { to: any, acyclic: true } } }\n"),
			[]string{"added note.relations.backs safe 0"}},
		{"a cycle another type already reports", strings.Replace(plain, "cites: { to: any }, next", "cites: { to: any, acyclic: true }, next", 1),
			strings.ReplaceAll(plain, "cites: { to: any }", "cites: { to: any, acyclic: true }"),
			[]string{"changed note.relations.cites.acyclic safe 0"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			schemaOf := func(ontology string) {
				storage := "storage:\n  memo: { layout: file, path: memos }\n"
				if strings.Contains(ontology, "    note:") {
					storage += "  note: { layout: file, path: notes }\n"
				}
				writeRaw(t, root, ".khub/ontology.yaml", ontology)
				writeRaw(t, root, ".khub/storage.yaml", storage)
			}
			schemaOf(c.old)
			writeRaw(t, root, "memos/a.md", "---\ntype: memo\n"+stamped+"cites: b\nnext: b\n---\n")
			writeRaw(t, root, "memos/b.md", "---\ntype: memo\n"+stamped+"cites: a\nnext: a\n---\n")
			old, err := introspect.LoadSchema(root)
			if err != nil {
				t.Fatal(err)
			}
			schemaOf(c.cur)
			if got := ratedRows(t, root, old); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// A value that dangled can become an edge, and that edge can close a cycle.
func TestRateChangesCountsACycleThatNewEdgesClose(t *testing.T) {
	ontology := func(to string) string {
		return "ontology:\n  entities:\n    vendor: {}\n    note: { relations: { cites: { to: " + to + ", acyclic: true } } }\n"
	}
	const pathRefs = "policy:\n  note: { path_refs: true }\n"
	for _, c := range []struct {
		name, oldTo, policy, a, b string
		want                      []string
	}{
		{"to", "vendor", "policy: {}\n", "b", "a", []string{"changed note.relations.cites.to needs_data 2"}},
		{"path_refs", "note", pathRefs, "notes/b.md", "notes/a.md", []string{"added note.path_refs needs_data 2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeRaw(t, root, ".khub/ontology.yaml", ontology(c.oldTo))
			writeRaw(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n  vendor: { layout: file, path: vendors }\n")
			writeRaw(t, root, "notes/a.md", "---\ntype: note\n"+stamped+"cites: "+c.a+"\n---\n")
			writeRaw(t, root, "notes/b.md", "---\ntype: note\n"+stamped+"cites: "+c.b+"\n---\n")
			old, err := introspect.LoadSchema(root)
			if err != nil {
				t.Fatal(err)
			}
			writeRaw(t, root, ".khub/ontology.yaml", ontology("note"))
			writeRaw(t, root, ".khub/policy.yaml", c.policy)
			if got := ratedRows(t, root, old); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// The entity whose edge closes a new cycle may sit in one that check reported
// before, so the entities of other types say what is new.
func TestRateChangesCountsANewCycleThroughAnOldOne(t *testing.T) {
	ontology := func(note string) string {
		return "ontology:\n  entities:\n    memo: { relations: { cites: { to: any, many: true, acyclic: true } } }\n    note: { relations: { cites: { to: " + note + ", many: true, acyclic: true } } }\n"
	}
	for _, c := range []struct {
		name, oldTo, policy, target string
		want                        []string
	}{
		{"to", "note", "policy: {}\n", "b", []string{"changed note.relations.cites.to needs_data 1"}},
		{"path_refs", "any", "policy:\n  note: { path_refs: true }\n", "memos/b.md", []string{"added note.path_refs needs_data 1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := t.TempDir()
			writeRaw(t, root, ".khub/ontology.yaml", ontology(c.oldTo))
			writeRaw(t, root, ".khub/storage.yaml", "storage:\n  note: { layout: file, path: notes }\n  memo: { layout: file, path: memos }\n")
			writeRaw(t, root, "notes/n.md", "---\ntype: note\n"+stamped+"cites: ["+c.target+", m]\n---\n")
			writeRaw(t, root, "notes/m.md", "---\ntype: note\n"+stamped+"cites: [n]\n---\n")
			writeRaw(t, root, "memos/b.md", "---\ntype: memo\n"+stamped+"cites: [n]\n---\n")
			old, err := introspect.LoadSchema(root)
			if err != nil {
				t.Fatal(err)
			}
			writeRaw(t, root, ".khub/ontology.yaml", ontology("any"))
			writeRaw(t, root, ".khub/policy.yaml", c.policy)
			if got := ratedRows(t, root, old); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

func ratedRows(t *testing.T, root string, old *schema.ResolvedSchema) []string {
	t.Helper()
	changes, err := RateChanges(root, old)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, c := range changes {
		out = append(out, fmt.Sprintf("%s %s %s %d", c.Op, strings.Join(c.Path[1:], "."), c.Rating, c.Entities))
	}
	return out
}

const renamedRated = `ontology:
  entities:
    note:
      attributes:
        color: { type: text, renamed_from: [label] }
        size: { type: number }
        kind: { enum: [large, small], renamed_values: { big: large } }
        marks: { type: list, items: { type: text } }
        parts: { type: list, items: { type: object, fields: { do: { type: text } } }, renamed_from: [steps] }
      relations:
        quotes: { to: note, many: true, renamed_from: [cites] }
        next: { to: note }
    vendor: {}
    gone: {}
    empty: {}
`

// A declared rename needs data while entities use the former name. Every other
// row is rated as if they had moved, so nothing is counted twice, and the
// workspace stays as it is.
func TestRateDeclaredRenames(t *testing.T) {
	root, old := ratedWorkspace(t)
	writeRaw(t, root, ".khub/ontology.yaml", renamedRated)
	writeRaw(t, root, "notes/bad.md", "---\ntype: note\n"+stamped+"size: big\nkind: big\ntopic: red\n---\n")
	before, err := os.ReadFile(filepath.Join(root, "notes", "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	rated := func() map[string]string {
		t.Helper()
		rows, err := RateChanges(root, old)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]string{}
		for _, r := range rows {
			key := r.Op + " " + strings.Join(r.Path[1:], ".")
			got[key] = fmt.Sprintf("%s %d", r.Rating, r.Entities)
			if r.NeedsMigrate() {
				got[key] += " migrate"
			}
		}
		return got
	}
	want := map[string]string{
		"renamed note.attributes.color":              "needs_data 2 migrate",
		"renamed note.attributes.kind.enum":          "needs_data 2 migrate",
		"renamed note.attributes.parts":              "needs_data 1 migrate",
		"renamed note.relations.quotes":              "needs_data 2 migrate",
		"changed note.attributes.size.type":          "needs_data 1",
		"changed note.attributes.parts.items.fields": "loses_data 1",
	}
	if got := rated(); !maps.Equal(got, want) {
		t.Errorf("\n got %v\nwant %v", got, want)
	}
	if now, _ := os.ReadFile(filepath.Join(root, "notes", "a.md")); string(now) != string(before) {
		t.Error("the diff wrote to the workspace")
	}

	// Once the entities have moved, the renames are safe.
	for _, f := range []string{"a", "b", "bad"} {
		rel := "notes/" + f + ".md"
		text, _ := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		writeRaw(t, root, rel, strings.NewReplacer("label:", "color:", "kind: big", "kind: large", "steps:", "parts:", "cites:", "quotes:").Replace(string(text)))
	}
	for key := range want {
		if strings.HasPrefix(key, "renamed") {
			want[key] = "safe 0"
		}
	}
	if got := rated(); !maps.Equal(got, want) {
		t.Errorf("after the move\n got %v\nwant %v", got, want)
	}
}

// A rename declared after the change itself was committed, and one dropped
// while an entity still needs it.
func TestRateRenameFacets(t *testing.T) {
	root, _ := ratedWorkspace(t)
	bare := strings.Replace(ratedOntology, "label: { type: text }", "color: { type: text }", 1)
	declared := strings.Replace(bare, "color: { type: text }", "color: { type: text, renamed_from: [label] }", 1)
	at := func(ontology string) *schema.ResolvedSchema {
		writeRaw(t, root, ".khub/ontology.yaml", ontology)
		s, err := introspect.LoadSchema(root)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	for _, c := range []struct{ name, from, to, want string }{
		{"added", bare, declared, "added needs_data 2"},
		{"dropped", declared, bare, "removed loses_data 2"},
		{"dropped with its field", declared, strings.Replace(bare, "        color: { type: text }\n", "", 1), "removed loses_data 2"},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := at(c.from)
			at(c.to)
			rows, err := RateChanges(root, old)
			if err != nil || len(rows) != 1 {
				t.Fatalf("%+v, %v", rows, err)
			}
			if got := fmt.Sprintf("%s %s %d", rows[0].Op, rows[0].Rating, rows[0].Entities); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// The diff is a read. It counts from the scan, so a file outside storage that
// khub cannot read is none of its business.
func TestRateRenamesWithoutCopyingTheWorkspace(t *testing.T) {
	root, old := ratedWorkspace(t)
	writeRaw(t, root, ".khub/ontology.yaml", renamedRated)
	private := filepath.Join(root, "private", "notes.txt")
	writeRaw(t, root, "private/notes.txt", "mine")
	if err := os.Chmod(private, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(private); err == nil {
		t.Skip("this account reads every file")
	}
	if rows, err := RateChanges(root, old); err != nil || len(rows) == 0 {
		t.Errorf("%d rows, %v", len(rows), err)
	}
}

// A path template that follows a renamed field moves no file.
func TestRateARenamedPathTemplate(t *testing.T) {
	root, _ := ratedWorkspace(t)
	const schemaText = "ontology:\n  entities:\n    memo:\n      attributes: { %s }\n"
	write := func(field, path string) {
		writeRaw(t, root, ".khub/ontology.yaml", fmt.Sprintf(schemaText, field))
		writeRaw(t, root, ".khub/storage.yaml", "storage:\n  memo: { layout: file, path: '"+path+"' }\n")
	}
	write("owner: { type: text }", "memos/{owner}/{slug}.md")
	writeRaw(t, root, "memos/ana/a.md", "---\ntype: memo\n"+stamped+"owner: ana\n---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	write("team: { type: text, renamed_from: [owner] }", "memos/{team}/{slug}.md")
	rows, err := RateChanges(root, old)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, r := range rows {
		got = append(got, fmt.Sprintf("%s %s %s %d", r.Op, strings.Join(r.Path[1:], "."), r.Rating, r.Entities))
	}
	want := []string{"renamed memo.attributes.team needs_data 1", "renamed memo.paths safe 0"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
