package canon

import (
	"errors"
	"testing"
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
