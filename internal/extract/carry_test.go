package extract

// Conform promises the record `khub add` writes. These cases are the ones
// where the envelope's JSON and an add call part: a comma inside a list item,
// a slug an earlier entry makes ambiguous, a key no field declares.

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/values"
)

// addEntry captures an entry the way docs/ingestion.md spells it: one option
// per field and predicate, a list joined with commas.
func addEntry(root string, ent Extracted) (*entity.CreateResult, error) {
	f := omap.New()
	for _, key := range ent.Fields.Keys() {
		f.Set(key, optionText(value(ent.Fields, key)))
	}
	for _, predicate := range ent.Relations.Keys() {
		f.Set(predicate, strings.Join(value(ent.Relations, predicate).([]string), ","))
	}
	return entity.Create(root, ent.Type, entity.CreateOpts{Fields: f, UseTemplate: true, Draft: true})
}

func optionText(v any) string {
	items, isList := v.([]any)
	if !isList {
		return values.Str(v)
	}
	parts := make([]string, len(items))
	for i, item := range items {
		parts[i] = values.Str(item)
	}
	return strings.Join(parts, ",")
}

func errorOn(er EntityReport, field string) string {
	for _, fe := range er.Errors {
		if fe.Field == field {
			return fe.Reason
		}
	}
	return ""
}

// Entries added in order land exactly when conform passed them, and a list
// lands with the items the envelope gave.
func TestConformAgreesWithAdd(t *testing.T) {
	for name, doc := range map[string]string{
		"lists": `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "aliases": ["HL", " crm:9 "], "tags": ["a", "b"]}},
		  {"type": "client", "fields": {"name": "Umbrella", "aliases": "UC,crm:10"}},
		  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": "crm:9", "owner": "noor", "related": ["umbrella", "UC", "initech"]}}
		]}`,
		"a slug an earlier entry shares with the workspace": `{"entities": [
		  {"type": "client", "fields": {"name": "Noor"}},
		  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["person/noor", "client/noor"]}}
		]}`,
		"a slug two earlier entries share": `{"entities": [
		  {"type": "client", "fields": {"name": "Sam"}},
		  {"type": "person", "fields": {"name": "Sam", "role": "partner"}},
		  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["sam"]}},
		  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": "sam", "owner": "sam"}}
		]}`,
		"an alias two entries claim": `{"entities": [
		  {"type": "client", "fields": {"name": "Hooli", "aliases": ["intc"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["INTC"]}}
		]}`,
		"a slug before an alias": `{"entities": [
		  {"type": "person", "fields": {"name": "Pied", "role": "partner", "aliases": ["hooli"]}},
		  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["hooli"]}},
		  {"type": "client", "fields": {"name": "Hooli"}}
		]}`,
		"undeclared text": `{"entities": [{"type": "client", "fields": {"name": "Hooli", "indstry": "retail"}}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := seeded(t)
			env, err := ParseEnvelope([]byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			report := conform(t, root, doc)
			for i, ent := range env.Entities {
				er := report.Entities[i]
				res, err := addEntry(root, ent)
				if er.OK != (err == nil) {
					t.Fatalf("#%d conform ok=%v, add says %v: %+v", i, er.OK, err, er)
				}
				if err != nil {
					continue
				}
				if got := ent.Type + "/" + res.Slug; got != er.ID {
					t.Errorf("#%d conform named %s, add wrote %s", i, er.ID, got)
				}
				view, err := entity.Get(root, er.ID, false)
				if err != nil {
					t.Fatal(err)
				}
				for _, key := range ent.Fields.Keys() {
					want, isList := value(ent.Fields, key).([]any)
					if !isList {
						continue
					}
					for j := range want {
						want[j] = strings.TrimSpace(want[j].(string))
					}
					if got := value(view.Meta, key); !reflect.DeepEqual(got, any(want)) {
						t.Errorf("#%d %s = %v, want %v", i, key, got, want)
					}
				}
			}
		})
	}
}

// A list item add would split or blank out is an error, as is a value of a
// shape no option carries. The same holds for a relation target.
func TestConformRefusesWhatAddCannotCarry(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "aliases": ["Comma, Inc", "CC"]}},
	  {"type": "client", "fields": {"name": "Umbrella", "aliases": ["UC", " "]}},
	  {"type": "client", "fields": {"name": "Soylent", "aliases": ["SC", null]}},
	  {"type": "client", "fields": {"name": "Cyberdyne", "aliases": [["CD"]]}},
	  {"type": "client", "fields": {"name": "Tyrell", "industry": ["retail", "energy"]}},
	  {"type": "client", "fields": {"name": "Wonka", "industry": {"a": 1}}},
	  {"type": "client", "fields": {"name": "Stark", "topics": ["a", "b"]}},
	  {"type": "client", "fields": {"name": "Wayne", "topics": {"a": 1}}},
	  {"type": "client", "fields": {"name": "Acme"}, "relations": {"related": ["initech,globex"]}}
	]}`)
	for i, want := range []struct{ field, reason string }{
		{"aliases", "aliases[0] 'Comma, Inc' holds a comma"},
		{"aliases", "aliases[1] is blank"},
		{"aliases", "aliases[1] must be a string"},
		{"aliases", "aliases[0] must be a string"},
		{"industry", "industry takes one value, not a list"},
		{"industry", "industry takes no object"},
		{"topics", "the type declares no field 'topics'"},
		{"topics", "the type declares no field 'topics'"},
	} {
		er := report.Entities[i]
		if er.OK || len(er.Errors) != 1 || !strings.HasPrefix(errorOn(er, want.field), want.reason) {
			t.Errorf("#%d = %+v, want %s: %s", i, er, want.field, want.reason)
		}
	}
	last := report.Entities[8]
	if last.OK || len(last.Unresolved) != 1 || !strings.Contains(last.Unresolved[0].Reason, "splits a relation value on commas") {
		t.Errorf("a target holding a comma: %+v", last)
	}
}

// An alias with a comma, which a hand-written file may hold, resolves for no
// add call.
func TestConformRefusesAnAliasAddWouldSplit(t *testing.T) {
	root := seeded(t)
	path := filepath.Join(root, "clients", "globex.md")
	raw, err := canon.ReadText(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(raw, "name: Globex\n", "name: Globex\naliases:\n- Globex, Inc\n", 1)
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["Globex, Inc"]}}]}`)
	if er := report.Entities[0]; er.OK || len(er.Unresolved) != 1 {
		t.Errorf("target spelled with a comma: %+v", er)
	}
}

// A bare slug that names two entities is refused with both, as add refuses it.
func TestConformReportsAnAmbiguousTarget(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Noor"}},
	  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}}
	]}`)
	want := "Slug 'noor' is ambiguous: client/noor, person/noor. Qualify as type/slug"
	if er := report.Entities[1]; er.OK || len(er.Unresolved) != 1 || er.Unresolved[0].Reason != want {
		t.Errorf("ambiguous target: %+v", er)
	}
}

// A later entry can make an earlier one's bare target ambiguous. add writes
// both, and validate then fails the earlier edge.
func TestConformReportsATargetALaterEntryMakesAmbiguous(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}},
	  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["person/noor"]}},
	  {"type": "client", "fields": {"name": "Noor"}}
	]}`)
	e := report.Entities
	if e[0].OK || !strings.Contains(errorOn(e[0], "related"), "'noor' is ambiguous") {
		t.Errorf("a bare target: %+v", e[0])
	}
	if !e[1].OK || !e[2].OK || report.Conformant != 2 {
		t.Errorf("a qualified target and the later entry: %+v / %+v, %d conformant", e[1], e[2], report.Conformant)
	}
}

// A key the type does not declare is listed and never fails the gate: add
// stores it, and a misspelt field would otherwise vanish without a word.
func TestConformListsUndeclaredKeys(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "industri": "x", "industry": "retail", "indstry": null}},
	  {"type": "client", "fields": {"name": "Umbrella"}}
	]}`)
	e := report.Entities
	if !e[0].OK || strings.Join(e[0].Undeclared, ",") != "industri,indstry" {
		t.Errorf("undeclared keys: %+v", e[0])
	}
	if e[1].Undeclared == nil || len(e[1].Undeclared) != 0 {
		t.Errorf("no undeclared key: %+v", e[1])
	}
}

// A key that is an option of `khub add` goes to the option, so the entity
// never holds it: `id` would even change the slug.
func TestConformRefusesAnAddOptionAsAField(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "id": "pied-piper"}},
	  {"type": "client", "fields": {"name": "Umbrella", "body-file": "/etc/hosts"}},
	  {"type": "client", "fields": {"name": "Soylent", "dry_run": "x"}},
	  {"type": "client", "fields": {"name": "Tyrell", "body": "Prose."}}
	]}`)
	for i, field := range []string{"id", "body-file", "dry_run"} {
		if er := report.Entities[i]; er.OK || !strings.Contains(errorOn(er, field), "is an option of `khub add`") {
			t.Errorf("%s: %+v", field, er)
		}
	}
	if er := report.Entities[3]; er.OK || !strings.Contains(errorOn(er, "body"), "put it in the entry's body") {
		t.Errorf("body among the fields: %+v", er)
	}
}

// The path an entry would take may hold a file the index has no entity for,
// such as one whose type says otherwise. add refuses it, so conform does.
func TestConformRefusesAPathAFileHolds(t *testing.T) {
	root := seeded(t)
	stray := filepath.Join(root, "clients", "hooli.md")
	if err := os.WriteFile(stray, []byte("---\ntype: person\nname: Hooli\n---\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	doc := `{"entities": [{"type": "client", "fields": {"name": "Hooli"}}]}`
	er := conform(t, root, doc).Entities[0]
	if er.OK || er.ID != "" || !strings.HasPrefix(errorOn(er, "id"), "Slug 'hooli' already exists in client") {
		t.Errorf("a path a stray file holds: %+v", er)
	}
	env, err := ParseEnvelope([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := addEntry(root, env.Entities[0]); err == nil {
		t.Error("add wrote over the stray file")
	}
}

// An envelope has no --id, so no id error tells the extractor to pass one.
func TestConformAdviceFitsAnEnvelope(t *testing.T) {
	firm := conform(t, seeded(t), `{"entities": [
	  {"type": "client", "fields": {"industry": "x"}},
	  {"type": "client", "fields": {"name": "con"}},
	  {"type": "client", "fields": {"name": "index"}},
	  {"type": "client", "fields": {"name": "Initech"}},
	  {"type": "client", "fields": {"name": "INTC"}}
	]}`)
	root := wsFor(t, "build-hub")
	storage := filepath.Join(root, ".khub", "storage.yaml")
	raw, err := os.ReadFile(storage)
	if err != nil {
		t.Fatal(err)
	}
	byKind := strings.Replace(string(raw), "id_prefix: req\n", "id_prefix: { by: kind, map: { functional: fr, non-functional: nfr, constraint: cst, business-rule: br } }\n", 1)
	if byKind == string(raw) {
		t.Fatal("storage.yaml line for requirement not found")
	}
	if err := os.WriteFile(storage, []byte(byKind), 0o600); err != nil {
		t.Fatal(err)
	}
	hub := conform(t, root, `{"entities": [{"type": "requirement", "fields": {"title": "Settle fast"}}]}`)
	for _, er := range append(firm.Entities, hub.Entities...) {
		reason := errorOn(er, "id")
		if reason == "" || strings.Contains(reason, "--") {
			t.Errorf("#%d %s id error = %q", er.Index, er.Type, reason)
		}
	}
}
