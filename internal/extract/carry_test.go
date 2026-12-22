package extract

// Conform promises the record `khub add` writes. These cases are the ones
// where the envelope's JSON and an add call part: a comma inside a list item,
// a slug an earlier entry makes ambiguous, a key no field declares.
// TestConformAgreesWithAdd in internal/cli runs the add calls themselves.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
)

func errorOn(er EntityReport, field string) string {
	for _, fe := range er.Errors {
		if fe.Field == field {
			return fe.Reason
		}
	}
	return ""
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
	  {"type": "client", "fields": {"name": "Soylent"}, "relations": {"dry-run": ["noor"]}},
	  {"type": "client", "fields": {"name": "Tyrell", "body": "Prose."}}
	]}`)
	for i, field := range []string{"id", "body-file", "dry-run"} {
		if er := report.Entities[i]; er.OK || !strings.Contains(errorOn(er, field), "is an option of `khub add`") {
			t.Errorf("%s: %+v", field, er)
		}
	}
	if er := report.Entities[3]; er.OK || !strings.Contains(errorOn(er, "body"), "put it in the entry's body") {
		t.Errorf("body among the fields: %+v", er)
	}
}

// conform reads a key as add reads the option it becomes: every '-' is a '_'.
// The record is judged under that name, and two keys that become one name, or a
// key no option can spell, are errors.
func TestConformReadsAKeyAsAddDoes(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "stale-after": "next week"}},
	  {"type": "client", "fields": {"name": "Umbrella", "depends-on": "ghost"}},
	  {"type": "client", "fields": {"name": "Soylent", "head-count": 3}},
	  {"type": "client", "fields": {"name": "Tyrell", "stale-after": "2030-01-01", "stale_after": "2031-01-01"}},
	  {"type": "client", "fields": {"name": "Wonka"}, "relations": {"depends-on": "noor", "depends_on": "globex"}},
	  {"type": "client", "fields": {"name": "Stark", "note=x": "y"}},
	  {"type": "client", "fields": {"name": "Wayne", "no\u0000te": "y"}},
	  {"type": "client", "fields": {"name": "Acme", "tags": ["a", "b\u0000"]}},
	  {"type": "client", "fields": {"name": "Pied"}, "relations": {"related": ["noor\u0000"]}}
	]}`)
	e := report.Entities
	if e[0].OK || errorOn(e[0], "stale_after") == "" || len(e[0].Undeclared) != 0 {
		t.Errorf("a declared field: %+v", e[0])
	}
	if e[1].OK || len(e[1].Unresolved) != 1 || e[1].Unresolved[0].Predicate != "depends_on" || len(e[1].Undeclared) != 0 {
		t.Errorf("a declared relation: %+v", e[1])
	}
	if !e[2].OK || strings.Join(e[2].Undeclared, ",") != "head_count" {
		t.Errorf("an undeclared field goes by the name add stores: %+v", e[2])
	}
	for i, want := range map[int]struct{ field, reason string }{
		3: {"stale_after", "'stale-after' and 'stale_after' both set 'stale_after'"},
		4: {"depends_on", "'depends-on' and 'depends_on' both set 'depends_on'"},
		5: {"note=x", "`khub add` ends an option's name at '='"},
		6: {"no\x00te", "holds a NUL character"},
		7: {"tags", "holds a NUL character"},
	} {
		if e[i].OK || len(e[i].Errors) != 1 || !strings.HasPrefix(errorOn(e[i], want.field), want.reason) {
			t.Errorf("#%d = %+v, want %s: %s", i, e[i], want.field, want.reason)
		}
	}
	if e[8].OK || len(e[8].Unresolved) != 1 || !strings.HasPrefix(e[8].Unresolved[0].Reason, "holds a NUL character") {
		t.Errorf("a target holding a NUL: %+v", e[8])
	}
}

// Two spellings of one entity are one target, so they fit a single-valued
// relation, as they do on add.
func TestConformFoldsSpellingsOfOneTarget(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [{"type": "project", "fields": {"title": "Box"},
	  "relations": {"client": ["initech", "INTC", "client/initech"], "owner": "noor"}}]}`)
	if er := report.Entities[0]; !er.OK {
		t.Errorf("one entity spelled three ways: %+v", er)
	}
}

// Two types may store at one path. The second entry to take a file is refused
// and told which entry holds it.
func TestConformRefusesAPathAnEarlierEntryTakes(t *testing.T) {
	root := custom(t, `version: "1.0.0"
ontology:
  entities:
    alpha: { attributes: { name: { type: text } } }
    beta: { attributes: { name: { type: text } } }
storage:
  alpha: { layout: file, path: "work/{slug}/{slug}.md" }
  beta: { layout: file, path: "work/{slug}/{slug}.md" }
`)
	report := conform(t, root, `{"entities": [
	  {"type": "alpha", "fields": {"name": "Same"}},
	  {"type": "beta", "fields": {"name": "Same"}}
	]}`)
	e := report.Entities
	want := "envelope entry #0 takes work/same/same.md, the file beta/same would be written to; name one of them differently"
	if !e[0].OK || e[1].OK || errorOn(e[1], "id") != want {
		t.Errorf("two entries, one file: %+v / %+v", e[0], e[1])
	}
}

// An entry a later one makes ambiguous does not conform, so neither does an
// entry that points at it.
func TestConformFollowsAnEntryALaterOneBreaks(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli"}, "relations": {"related": ["noor"]}},
	  {"type": "client", "fields": {"name": "Umbrella"}, "relations": {"related": ["hooli"]}},
	  {"type": "client", "fields": {"name": "Soylent"}, "relations": {"related": ["umbrella"]}},
	  {"type": "client", "fields": {"name": "Noor"}}
	]}`)
	e := report.Entities
	if e[0].OK || len(e[0].Errors) != 1 || !strings.Contains(errorOn(e[0], "related"), "'noor' is ambiguous") {
		t.Errorf("the ambiguous entry: %+v", e[0])
	}
	for i, holder := range map[int]string{1: "#0 mints client/hooli", 2: "#1 mints client/umbrella"} {
		if e[i].OK || len(e[i].Unresolved) != 1 || !strings.Contains(e[i].Unresolved[0].Reason, holder+", which does not conform") {
			t.Errorf("#%d: %+v", i, e[i])
		}
	}
	if !e[3].OK || report.Conformant != 1 {
		t.Errorf("the later entry: %+v, %d conformant", e[3], report.Conformant)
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
	er := conform(t, root, `{"entities": [{"type": "client", "fields": {"name": "Hooli"}}]}`).Entities[0]
	if er.OK || er.ID != "" || !strings.HasPrefix(errorOn(er, "id"), "Slug 'hooli' already exists in client") {
		t.Errorf("a path a stray file holds: %+v", er)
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
