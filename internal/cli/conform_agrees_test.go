package cli

// `schema conform` promises what `khub add` does. This test holds the two
// together through the real command line, because the arguments of an add call
// are parsed before any entity code runs: a '-' in a name becomes a '_', an
// option takes its value, a comma splits a list.

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/extract"
	"github.com/endgame-build/khub/internal/introspect/introspecttest"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/values"
)

// agreeSchema covers what firm-ops does not: two types that store at one path,
// a collection, and a type whose file sits in a directory of its own.
const agreeSchema = `version: "1.0.0"
ontology:
  entities:
    alpha:
      attributes:
        name: { type: text, required: true }
        sizes: { type: list, items: { enum: [s, m] } }
        counts: { type: list, items: { type: number } }
    beta:
      attributes:
        name: { type: text, required: true }
    row:
      attributes:
        name: { type: text, required: true }
storage:
  alpha: { layout: file, path: "work/{slug}/{slug}.md" }
  beta: { layout: file, path: "work/{slug}/{slug}.md" }
  row: { layout: collection, format: yaml, path: rows.yaml }
`

type agreeCase struct {
	name   string
	schema string            // agreeSchema, or "" for firm-ops with three entities
	files  map[string]string // written before conform reads the workspace
	doc    string

	// ok is the verdict on each entry, in order.
	ok []bool

	// validateOnly names the entries add takes and validate then fails, because
	// a later entry makes their target ambiguous.
	validateOnly []int
}

var agreeCases = []agreeCase{
	{
		name: "lists",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "aliases": ["HL", " crm:9 "], "tags": ["a", "b"]}},
		  {"type": "client", "fields": {"name": "Umbrella", "aliases": "UC,crm:10"}},
		  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": "crm:9", "owner": "noor", "related": ["umbrella", "UC", "initech"]}}
		]}`,
		ok: []bool{true, true, true},
	},
	{
		name: "a slug an earlier entry shares with the workspace",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Noor"}},
		  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["person/noor", "client/noor"]}}
		]}`,
		ok: []bool{true, false, true},
	},
	{
		name: "a slug two earlier entries share",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Sam"}},
		  {"type": "person", "fields": {"name": "Sam", "role": "partner"}},
		  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["sam"]}},
		  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": "sam", "owner": "sam"}}
		]}`,
		ok: []bool{true, true, false, true},
	},
	{
		name: "an alias two entries claim",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "aliases": ["intc"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["INTC"]}}
		]}`,
		ok: []bool{true, false},
	},
	{
		name: "a slug before an alias",
		doc: `{"entities": [
		  {"type": "person", "fields": {"name": "Pied", "role": "partner", "aliases": ["hooli"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["hooli"]}},
		  {"type": "client", "fields": {"name": "Hooli"}}
		]}`,
		ok: []bool{true, true, false},
	},
	{
		name: "two spellings of one target",
		doc: `{"entities": [
		  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": ["initech", "INTC"], "owner": "noor"}},
		  {"type": "project", "fields": {"title": "Crate"}, "relations": {"client": ["initech", "globex"], "owner": "noor"}}
		]}`,
		ok: []bool{true, false},
	},
	{
		name: "a name another entity holds",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "title": "GLOBEX"}},
		  {"type": "client", "fields": {"name": "Umbrella", "aliases": ["Umbrella Corporation"]}},
		  {"type": "client", "fields": {"name": "umbrella corporation"}},
		  {"type": "person", "fields": {"name": "Umbrella Corporation", "role": "partner"}}
		]}`,
		ok: []bool{false, true, false, true},
	},
	{
		name: "undeclared text",
		doc:  `{"entities": [{"type": "client", "fields": {"name": "Hooli", "indstry": "retail", "dry_run": "x"}}]}`,
		ok:   []bool{true},
	},
	{
		name: "names spelled with a dash",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "stale-after": "next week"}},
		  {"type": "client", "fields": {"name": "Umbrella", "stale-after": "2030-01-01"}},
		  {"type": "client", "fields": {"name": "Soylent", "depends-on": "ghost"}},
		  {"type": "client", "fields": {"name": "Tyrell", "depends-on": "noor"}},
		  {"type": "client", "fields": {"name": "Wonka"}, "relations": {"depends-on": ["noor", "tyrell"]}},
		  {"type": "client", "fields": {"name": "Stark", "head-count": "12"}}
		]}`,
		ok: []bool{false, true, false, true, true, true},
	},
	{
		name: "a value that starts like an option",
		doc:  `{"entities": [{"type": "client", "fields": {"name": "Hooli", "industry": "--draft", "tags": ["-x"]}}]}`,
		ok:   []bool{true},
	},
	{
		name: "null and blank values",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "industry": null, "verified": null, "sources": " "}}
		]}`,
		ok: []bool{true},
	},
	{
		name: "a NUL character",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Nul\u0000x"}},
		  {"type": "client", "fields": {"name": "Hooli", "tags": ["a", "b\u0000"]}},
		  {"type": "client", "fields": {"name": "Umbrella", "no\u0000te": "x"}},
		  {"type": "client", "fields": {"name": "Soylent"}, "relations": {"related": ["noor\u0000"]}}
		]}`,
		ok: []bool{false, false, false, false},
	},
	{
		name: "a target a later entry makes ambiguous, and an entry pointing at its holder",
		doc: `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["hooli"]}},
		  {"type": "client", "fields": {"name": "Soylent"}, "relations": {"related": ["umbrella"]}},
		  {"type": "client", "fields": {"name": "Noor"}}
		]}`,
		ok:           []bool{false, false, false, true},
		validateOnly: []int{0},
	},
	{
		name:  "a path a file of another type holds",
		files: map[string]string{"clients/hooli.md": "---\ntype: person\nname: Hooli\n---\n"},
		doc:   `{"entities": [{"type": "client", "fields": {"name": "Hooli"}}]}`,
		ok:    []bool{false},
	},
	{
		name:   "two types that store at one path",
		schema: agreeSchema,
		doc: `{"entities": [
		  {"type": "alpha", "fields": {"name": "Same"}},
		  {"type": "beta", "fields": {"name": "Same"}},
		  {"type": "beta", "fields": {"name": "Other"}}
		]}`,
		ok: []bool{true, false, true},
	},
	{
		name:   "a file where the entity's directory goes",
		schema: agreeSchema,
		files:  map[string]string{"work/same": "not a directory\n"},
		doc:    `{"entities": [{"type": "alpha", "fields": {"name": "Same"}}]}`,
		ok:     []bool{false},
	},
	{
		name:   "rules on list items",
		schema: agreeSchema,
		doc: `{"entities": [
		  {"type": "alpha", "fields": {"name": "One", "sizes": ["s", "m"], "counts": "1,2"}},
		  {"type": "alpha", "fields": {"name": "Two", "sizes": ["xl"]}}
		]}`,
		ok: []bool{true, false},
	},
	{
		name:   "a collection that does not parse",
		schema: agreeSchema,
		files:  map[string]string{"rows.yaml": "<<<<<<< ours\na:\n  name: A\n=======\n>>>>>>> theirs\n"},
		doc:    `{"entities": [{"type": "row", "fields": {"name": "B"}}]}`,
		ok:     []bool{false},
	},
	{
		name:   "a collection row of another type",
		schema: agreeSchema,
		files:  map[string]string{"rows.yaml": "d:\n  type: alpha\n  name: D\n"},
		doc: `{"entities": [
		  {"type": "row", "fields": {"name": "D"}},
		  {"type": "row", "fields": {"name": "E"}}
		]}`,
		ok: []bool{false, true},
	},
}

// Entries conform passes are added in order, each under the id conform named,
// with the list items and undeclared fields it reported. add refuses the rest.
// validate then passes.
func TestConformAgreesWithAdd(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range agreeCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ws := agreeWorkspace(t, self, c)
			run := func(args ...string) runResult { return runCLI(t, self, ws, false, args...) }

			envelope := filepath.Join(t.TempDir(), "envelope.json")
			if err := os.WriteFile(envelope, []byte(c.doc), 0o600); err != nil {
				t.Fatal(err)
			}
			env, err := extract.ParseEnvelope([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			scored := run("schema", "conform", envelope, "--format", "json")
			reports := listAt(decoded(t, scored), "entities")
			if len(reports) != len(c.ok) {
				t.Fatalf("%d entries, %d verdicts: %s", len(reports), len(c.ok), scored)
			}
			for i, ent := range env.Entities {
				report := reports[i].(*omap.Map)
				if get(report, "ok") != c.ok[i] {
					t.Errorf("#%d ok = %v, want %v: %s", i, get(report, "ok"), c.ok[i], scored)
					continue
				}
				args := addArgs(ent)
				if !c.ok[i] {
					// The operating system ends an argument at a NUL, so no
					// process gets one.
					if slices.ContainsFunc(args, func(a string) bool { return strings.ContainsRune(a, 0) }) {
						continue
					}
					tried := run(append(args, "--dry-run")...)
					if accepts := slices.Contains(c.validateOnly, i); (tried.code == 0) != accepts {
						t.Errorf("#%d conform refuses it, add says %s", i, tried)
					}
					continue
				}
				added := run(args...)
				if added.code != 0 {
					t.Fatalf("#%d conforms, add says %s", i, added)
				}
				id := get(decoded(t, added), "id")
				if id != get(report, "id") {
					t.Errorf("#%d conform named %v, add wrote %v", i, get(report, "id"), id)
				}
				stored := mapAt(decoded(t, run("get", id.(string), "--format", "json")), "frontmatter")
				for _, name := range listAt(report, "undeclared") {
					if _, has := stored.Get(name.(string)); !has {
						t.Errorf("#%d reports undeclared %v, add stored %v", i, name, stored.Keys())
					}
				}
				for _, key := range ent.Fields.Keys() {
					items, isList := get(ent.Fields, key).([]any)
					if !isList {
						continue
					}
					want := make([]any, len(items))
					for j, item := range items {
						want[j] = strings.TrimSpace(item.(string))
					}
					if got := get(stored, key); !reflect.DeepEqual(got, want) {
						t.Errorf("#%d %s = %v, want %v", i, key, got, want)
					}
				}
			}
			if len(c.files) == 0 {
				if r := run("validate"); r.code != 0 {
					t.Errorf("validate after the adds: %s", r)
				}
			}
		})
	}
}

func agreeWorkspace(t *testing.T, self string, c agreeCase) string {
	t.Helper()
	ws := t.TempDir()
	steps := [][]string{{"init", "firm-ops", ".", "--no-wire"}}
	if c.schema == "" {
		steps = append(steps,
			[]string{"add", "client", "--name=Initech", "--aliases=INTC"},
			[]string{"add", "client", "--name=Globex"},
			[]string{"add", "person", "--name=Noor", "--role=partner"})
	}
	for _, step := range steps {
		if r := runCLI(t, self, ws, false, step...); r.code != 0 {
			t.Fatalf("khub %v: %s", step, r)
		}
	}
	if c.schema != "" {
		for _, layer := range []string{"ontology.yaml", "policy.yaml", "storage.yaml"} {
			if err := os.Remove(filepath.Join(ws, ".khub", layer)); err != nil {
				t.Fatal(err)
			}
		}
		introspecttest.WriteSchema(t, filepath.Join(ws, ".khub"), c.schema)
	}
	for name, text := range c.files {
		path := filepath.Join(ws, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return ws
}

// addArgs is the add call docs/ingestion.md spells for an entry: one option
// per field and predicate, a list joined with commas.
func addArgs(ent extract.Extracted) []string {
	args := []string{"add", ent.Type}
	for _, key := range ent.Fields.Keys() {
		items, isList := get(ent.Fields, key).([]any)
		if !isList {
			items = []any{get(ent.Fields, key)}
		}
		texts := make([]string, len(items))
		for i, item := range items {
			if item != nil { // null is an empty option
				texts[i] = values.Str(item)
			}
		}
		args = append(args, "--"+key+"="+strings.Join(texts, ","))
	}
	for _, predicate := range ent.Relations.Keys() {
		args = append(args, "--"+predicate+"="+strings.Join(get(ent.Relations, predicate).([]string), ","))
	}
	return append(args, "--draft", "--author=notes:kickoff", "--format=json")
}

func decoded(t *testing.T, r runResult) *omap.Map {
	t.Helper()
	doc, err := canon.DecodeOrderedJSONStrict([]byte(r.stdout))
	if err != nil {
		t.Fatalf("%v: %s", err, r)
	}
	return doc.(*omap.Map)
}
