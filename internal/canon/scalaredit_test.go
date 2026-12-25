package canon

import (
	"errors"
	"slices"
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

// SetItems writes an item as the emitter would, and refuses one whose text
// would read as another value where it stands.
func TestSetItems(t *testing.T) {
	for _, c := range []struct{ name, text, value, want string }{
		{"plain", "a:\n- x # c\n", "y", "a:\n- y # c\n"},
		{"needs quotes", "a:\n- x # c\n", "1", "a:\n- '1' # c\n"},
		{"needs quotes in YAML 1.1", "a: [x, z]\n", "yes", "a: ['yes', z]\n"},
		{"a comma in a flow list", "a: [x, z]\n", "y, w", ""},
		{"an alias", "b: &b x\na: [*b]\n", "y", ""},
		{"no such item", "a: []\n", "y", ""},
		{"a text over two lines", "a:\n- x\n  y\n", "z", ""},
		{"a later document", "a: [x]\n---\na: [x]\n", "y", "a: [y]\n---\na: [x]\n"},
	} {
		got, err := SetItems(c.text, "yaml", []ItemEdit{{Path: []string{"a", "0"}, Value: c.value}})
		if refused := errors.Is(err, ErrNoSplice); got != c.want || refused != (c.want == "") {
			t.Errorf("%s: err %v, got %q, want %q", c.name, err, got, c.want)
		}
	}
}

// Only the comments a rewrite of the value would drop count, in the first
// document alone.
func TestCommentsLost(t *testing.T) {
	text := "a: # on the key's line\n- x\n# inside\n- y\nb: 1 # b\n# between\nc: { d: [x] }\n---\nb:\n- x\n# later\n- y\n"
	paths := [][]string{{"a"}, {"b"}, {"c"}, {"c", "d"}, {"e"}}
	for _, tt := range []struct {
		key  bool
		want []bool
	}{{false, []bool{true, false, false, false, false}}, {true, []bool{true, true, false, false, false}}} {
		var removals []Removal
		for _, p := range paths {
			removals = append(removals, Removal{p, tt.key})
		}
		if got := CommentsLost(text, "yaml", removals); !slices.Equal(got, tt.want) {
			t.Errorf("key %v: got %v, want %v", tt.key, got, tt.want)
		}
	}
	if got := CommentsLost("---\na:\n- x # c\n---\nBody\n", "md", []Removal{{Path: paths[0]}}); !got[0] {
		t.Error("the comment in the frontmatter was missed")
	}
}

// khub reads a file's first YAML document only. A splice edits that one and
// keeps the rest byte for byte; a change that would need the first re-emitted
// refuses rather than drop the rest. A token edit leaves the rest alone too.
func TestSpliceKeepsLaterDocuments(t *testing.T) {
	src := "a: 1  # one\nb: x\n---\na: 2\n"
	m, _, err := LoadDocMap(src)
	if err != nil {
		t.Fatal(err)
	}
	m.Set("b", "z")
	got, err := SpliceMapping([]byte(src), m)
	if err != nil || string(got) != "a: 1  # one\nb: z\n---\na: 2\n" {
		t.Fatalf("err %v\n%q", err, got)
	}
	reordered := omap.New() // a reorder is never spliced, so it would need a re-emit
	reordered.Set("b", "x")
	reordered.Set("a", int64(1))
	if _, err := SpliceMapping([]byte(src), reordered); err == nil || errors.Is(err, ErrNoSplice) {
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
