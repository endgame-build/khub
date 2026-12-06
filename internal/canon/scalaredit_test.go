package canon

import (
	"errors"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

// EditTokens rewrites only the addressed tokens: quoting, flow style,
// comments and a line past eighty columns stay, and a sequence item and a
// flow-mapping key are addressable.
func TestEditTokensKeepsEveryOtherByte(t *testing.T) {
	long := "- { concept: S, type: ValueType, requires: [\"S IN ('proposed', 'accepted', 'rejected', 'superseded-by-another')\"] }\n"
	src := "# head\nontology:\n" + long +
		"- concept: use-case\n  type: EntityType   # keep\n  requires:\n  - '\"use-case\".status'\n" +
		"  relationships:\n  # about status\n  - { name: status, verbalizes: [\"{use-case} has status {S}\"] }\n" +
		"  when: {status: proposed}\n"
	want := "# head\nontology:\n" + long +
		"- concept: use-case\n  type: EntityType   # keep\n  requires:\n  - '\"use-case\".state'\n" +
		"  relationships:\n  # about status\n  - { name: state, verbalizes: [\"{use-case} has status {S}\"] }\n" +
		"  when: {state: proposed}\n"
	got, err := EditTokens(src, []TokenEdit{
		{Path: []string{"ontology", "1", "requires", "0"}, Old: "status", New: "state", Want: `"use-case".state`},
		{Path: []string{"ontology", "1", "relationships", "0", "name"}, Old: "status", New: "state", Want: "state"},
		{Path: []string{"ontology", "1", "when", "status"}, Key: true, Old: "status", New: "state", Want: "state"},
	})
	if err != nil || got != want {
		t.Fatalf("err %v\n got: %q\nwant: %q", err, got, want)
	}
	// An edit that does not read as Want, or addresses nothing, changes nothing.
	for _, e := range []TokenEdit{
		{Path: []string{"ontology", "1", "requires", "0"}, Old: "status", New: "state", Want: "wrong"},
		{Path: []string{"ontology", "9", "requires", "0"}, Old: "status", New: "state", Want: "state"},
	} {
		if _, err := EditTokens(src, []TokenEdit{e}); !errors.Is(err, ErrNoSplice) {
			t.Errorf("%+v: err %v, want ErrNoSplice", e, err)
		}
	}
}

// khub reads a file's first YAML document only. A splice edits that one and
// keeps the rest byte for byte; a change that would need the first re-emitted
// refuses rather than drop the rest. A token edit leaves the rest alone too.
func TestSpliceKeepsLaterDocuments(t *testing.T) {
	src := "a: 1  # one\nb: x\n---\na: 2\n"
	m, _, err := LoadDocMap(src, Mode12)
	if err != nil {
		t.Fatal(err)
	}
	m.Set("b", "z")
	got, err := SpliceMapping([]byte(src), m, Mode12)
	if err != nil || string(got) != "a: 1  # one\nb: z\n---\na: 2\n" {
		t.Fatalf("err %v\n%q", err, got)
	}
	reordered := omap.New() // a reorder is never spliced, so it would need a re-emit
	reordered.Set("b", "x")
	reordered.Set("a", int64(1))
	if _, err := SpliceMapping([]byte(src), reordered, Mode12); err == nil || errors.Is(err, ErrNoSplice) {
		t.Fatalf("an inexpressible change to a multi-document file should refuse, got %v", err)
	}
	out, err := EditTokens(src, []TokenEdit{{Path: []string{"b"}, Old: "x", New: "y", Want: "y"}})
	if err != nil || out != "a: 1  # one\nb: y\n---\na: 2\n" {
		t.Fatalf("err %v\n%q", err, out)
	}
}

// An anchored node and a tagged scalar are addressable, and their anchor and
// tag keep their bytes; an explicit `? key` refuses, as the splice does.
func TestEditTokensThroughAnchorsAndTags(t *testing.T) {
	src := "ontology:\n- &api_concept\n  concept: api\n  relationships:\n  - name: !!str status\n"
	want := "ontology:\n- &api_concept\n  concept: api\n  relationships:\n  - name: !!str state\n"
	got, err := EditTokens(src, []TokenEdit{{Path: []string{"ontology", "0", "relationships", "0", "name"},
		Old: "status", New: "state", Want: "state"}})
	if err != nil || got != want {
		t.Fatalf("err %v\n got: %q\nwant: %q", err, got, want)
	}
	if _, err := EditTokens("? a\n: status\n", []TokenEdit{{Path: []string{"a"}, Old: "status", New: "state", Want: "state"}}); !errors.Is(err, ErrNoSplice) {
		t.Fatalf("an explicit key should refuse, got %v", err)
	}
}
