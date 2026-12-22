package schema

// The policy and storage JSON Schema against the vocabulary walk it describes:
// the committed copy is what LayerJSONSchema builds, every shipped preset
// passes it, its keys are the lists the walk forbids extras with, and on a
// table of probes it agrees with the walk. A draft-07 validator judges every
// document.

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

var updateJSONSchema = flag.Bool("update-jsonschema", false,
	"rewrite schemas/policy-storage.schema.json from LayerJSONSchema")

const jsonSchemaFile = "../../schemas/policy-storage.schema.json"

func TestLayerJSONSchemaFileIsCurrent(t *testing.T) {
	want, err := canon.EncodeDisk(LayerJSONSchema())
	if err != nil {
		t.Fatal(err)
	}
	if *updateJSONSchema {
		if err := os.WriteFile(jsonSchemaFile, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(jsonSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("%s is stale; regenerate it with\n"+
			"  go test ./internal/schema -run TestLayerJSONSchemaFileIsCurrent -update-jsonschema",
			jsonSchemaFile)
	}
}

// committedSchema decodes the committed file, so the checks below hold for the
// bytes an editor reads.
func committedSchema(t *testing.T) *omap.Map {
	t.Helper()
	raw, err := os.ReadFile(jsonSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	v, err := canon.DecodeOrderedJSONStrict(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v.(*omap.Map)
}

// keyLists pairs every closed mapping of the schema with its key list and, for
// a list the walk checks, the vocab.go function that checks it.
var keyLists = []struct {
	name   string
	keys   []string
	node   []string
	walker string
}{
	{"layerDocKeys", layerDocKeys, []string{}, ""},
	{"policyTypeKeys", policyTypeKeys, []string{"definitions", "policy"}, "applyPolicyDecl"},
	{"retentionKeys", retentionKeys, []string{"definitions", "policy", "properties", "retention"}, "buildRetentionDecl"},
	{"WaivableFindings", WaivableFindings, []string{"definitions", "waiver"}, ""},
	{"storageTypeKeys", storageTypeKeys, []string{"definitions", "storage"}, "applyStorageDecl"},
	{"idPrefixDeclKeys", idPrefixDeclKeys, []string{"definitions", "id_prefix_by"}, "buildIDPrefixDecl"},
}

// TestLayerJSONSchemaCoversVocabulary pins each closed mapping of the committed
// file to the key list the walk forbids extras with.
func TestLayerJSONSchemaCoversVocabulary(t *testing.T) {
	s := committedSchema(t)
	for _, l := range keyLists {
		node := dig(t, s, l.node)
		props, _ := node.Get("properties")
		if got := props.(*omap.Map).Keys(); !slices.Equal(got, l.keys) {
			t.Errorf("%s: properties %v, vocabulary %v", l.name, got, l.keys)
		}
		if ap, _ := node.Get("additionalProperties"); ap != false {
			t.Errorf("%s: additionalProperties = %v, want false (the walk forbids extras)", l.name, ap)
		}
	}
}

// TestTheWalkChecksTheKeyLists reads vocab.go, so a key cannot reach the walk
// without reaching the schema: each function that reads a policy or storage
// mapping passes addExtras its key list and nothing else.
func TestTheWalkChecksTheKeyLists(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "vocab.go", nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		ast.Inspect(fd, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); ok && fn.Name == "addExtras" {
				arg := "a list of its own"
				if id, ok := call.Args[len(call.Args)-1].(*ast.Ident); ok && call.Ellipsis.IsValid() {
					arg = id.Name
				}
				got[fd.Name.Name] = append(got[fd.Name.Name], arg)
			}
			return true
		})
	}
	for _, l := range keyLists {
		if l.walker != "" && !slices.Equal(got[l.walker], []string{l.name}) {
			t.Errorf("%s passes addExtras %v, want [%s]", l.walker, got[l.walker], l.name)
		}
	}
}

// TestShippedPresetLayersPassTheJSONSchema validates policy.yaml and
// storage.yaml of every preset directory. core holds the embedded base alone.
func TestShippedPresetLayersPassTheJSONSchema(t *testing.T) {
	s := compiledSchema(t)
	presets := presetsDir(t)
	entries, err := os.ReadDir(presets)
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "core" {
			continue
		}
		for _, file := range []string{"policy.yaml", "storage.yaml"} {
			p := filepath.Join(presets, e.Name(), file)
			if err := validateDoc(t, s, parseLayerFile(t, p)); err != nil {
				t.Errorf("%s fails the JSON Schema:\n%v", p, err)
			}
		}
		checked++
	}
	if checked < 2 {
		t.Fatalf("checked %d presets; want build-hub and firm-ops at least", checked)
	}
}

// TestJSONSchemaIsNotForTheOntology holds the schema off ontology.yaml, whose
// format is Ossie's: neither a preset's ontology nor an ontology block in a
// policy or storage file passes.
func TestJSONSchemaIsNotForTheOntology(t *testing.T) {
	s := compiledSchema(t)
	doc := parseLayerFile(t, filepath.Join(presetsDir(t), "build-hub", "ontology.yaml"))
	if validateDoc(t, s, doc) == nil {
		t.Error("build-hub/ontology.yaml passes the policy and storage schema")
	}
	if validateDoc(t, s, mustParseDoc(t, "ontology:\n  entities: {}\npolicy: {}\n")) == nil {
		t.Error("an ontology block passes the policy and storage schema")
	}
}

// TestJSONSchemaNamesATypoAndABadValue holds the two errors an editor exists
// to catch to the place it points at.
func TestJSONSchemaNamesATypoAndABadValue(t *testing.T) {
	s := compiledSchema(t)
	for _, tc := range []struct{ text, want string }{
		{"policy:\n  a: { orphans: true }\n", "orphans"},
		{"storage:\n  a: { layout: files }\n", "/storage/a/layout"},
	} {
		err := validateDoc(t, s, mustParseDoc(t, tc.text))
		if err == nil {
			t.Errorf("the JSON Schema accepts:\n%s", tc.text)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("error does not name %q:\n%v", tc.want, err)
		}
	}
}

// TestJSONSchemaAgreesWithTheWalk runs probes through both. A probe the walk
// accepts must pass the schema, falsy layer blocks aside; a probe the walk rejects on a single-field rule must fail it.
func TestJSONSchemaAgreesWithTheWalk(t *testing.T) {
	s := compiledSchema(t)
	// An empty, comment-only, `~` or bare `---` document is null to an editor
	// and an empty layer file to khub.
	for _, text := range []string{"", "# notes only\n", "~\n", "---\n"} {
		if msg := walkError(t, text); msg != "" {
			t.Errorf("null document %q is refused by the walk: %s", text, msg)
		}
	}
	if err := validateDoc(t, s, nil); err != nil {
		t.Errorf("a null document fails the JSON Schema: %v", err)
	}
	// khub reads a document that is just `0` or `false` as empty too (ParseDoc
	// collapses it before the walk); the schema asks for a mapping or null.
	for _, v := range []any{int64(0), false} {
		if msg := walkError(t, fmt.Sprintf("%v\n", v)); msg != "" {
			t.Errorf("document %v is refused by the walk: %s", v, msg)
		}
		if validateDoc(t, s, v) == nil {
			t.Errorf("document %v passes the JSON Schema", v)
		}
	}
	accepted := []string{
		"",
		"version: '1.0'\n",
		"policy:\n  a: { required: 'No', orphan: 'On', path_refs: 0 }\n  b: { required: false, orphan: F, path_refs: y }\n",
		"policy:\n  a: { retention: { days: 30, no_outbound: 'yes' }, locked: true, locked_relations: [] }\n",
		"policy:\n  a: { retention: { days: 1 }, waive: null, locked_relations: null }\n",
		"policy:\n  a:\n    waive:\n      some-slug: { orphans: Retired., thin: 'A stub on purpose.' }\n",
		"storage:\n  a: { layout: file }\n",
		"storage:\n  a: { layout: file, path: null, format: md, id_prefix: null, template: null }\n",
		"storage:\n  a: { layout: file, path: 'w/{slug}.md' }\n",
		"storage:\n  a: { layout: file, path: ['w/{slug}.md', 'v/{slug}.md'] }\n",
		"storage:\n  a: { layout: collection, format: jsonl }\n",
		"storage:\n  a: { layout: file, id_prefix: ad, id_date: TRUE, id_ordinal: n }\n",
		"storage:\n  a: { layout: file, id_prefix: { by: kind, map: { x: xa, y: ya } } }\n",
		"storage:\n  a: { layout: file, template: false }\n",
		"storage:\n  a: { layout: file, template: note-body }\n",
	}
	rejected := []string{
		"nope: 1\n",
		"policy:\n  a: { nope: true }\n",
		"policy:\n  a: { orphan: null }\n",
		"policy:\n  a: null\n",
		"policy:\n  a: { retention: null }\n",
		"policy:\n  a: { retention: { no_outbound: true } }\n",
		"policy:\n  a: { retention: { days: 0 } }\n",
		"policy:\n  a: { retention: { days: '30' } }\n",
		"policy:\n  a: { retention: { days: 3, nope: 1 } }\n",
		"policy:\n  a: { waive: [] }\n",
		"policy:\n  a: { waive: { s: {} } }\n",
		"policy:\n  a: { waive: { s: [orphans] } }\n",
		"policy:\n  a: { waive: { s: { nope: Because. } } }\n",
		"policy:\n  a: { waive: { s: { orphans: '  ' } } }\n",
		"policy:\n  a: { waive: { s: { orphans: 3 } } }\n",
		"policy:\n  a: { waive: { '': { orphans: Because. } } }\n",
		"policy:\n  a: { waive: { ~: { orphans: Because. } } }\n",
		"policy:\n  a: { locked: maybe }\n",
		"policy:\n  a: { locked_relations: r }\n",
		"policy:\n  a: { locked_relations: [1] }\n",
		"storage:\n  a: { path: as }\n",
		"storage:\n  a: { layout: nope }\n",
		"storage:\n  a: { layout: file, format: gjson }\n",
		"storage:\n  a: { layout: file, format: null }\n",
		"storage:\n  a: { layout: file, path: [] }\n",
		"storage:\n  a: { layout: file, path: [1] }\n",
		"storage:\n  a: { layout: file, id_prefix: AD }\n",
		"storage:\n  a: { layout: file, id_prefix: { by: kind } }\n",
		"storage:\n  a: { layout: file, id_prefix: { map: { x: xa, y: ya } } }\n",
		"storage:\n  a: { layout: file, id_prefix: { by: kind, map: { x: X } } }\n",
		"storage:\n  a: { layout: file, id_prefix: { by: kind, map: {}, nope: 1 } }\n",
		"storage:\n  a: { layout: file, template: true }\n",
		"storage:\n  a: { layout: file, template: ../x }\n",
		"storage:\n  a: { layout: file, id_date: later }\n",
	}
	// The walk reads a falsy layer block as empty; the schema asks for a
	// mapping or null there.
	stricter := []string{
		"policy: false\n",
		"storage: ''\n",
	}
	for _, text := range stricter {
		doc := mustParseDoc(t, text)
		if msg := walkError(t, text); msg != "" {
			t.Errorf("falsy-block probe is refused by the walk (%s):\n%s", msg, text)
		}
		if validateDoc(t, s, doc) == nil {
			t.Errorf("falsy-block probe passes the JSON Schema:\n%s", text)
		}
	}
	for _, text := range accepted {
		doc := mustParseDoc(t, text)
		if msg := walkError(t, text); msg != "" {
			t.Errorf("probe meant to be accepted is refused by the walk (%s):\n%s", msg, text)
			continue
		}
		if err := validateDoc(t, s, doc); err != nil {
			t.Errorf("the walk accepts this but the JSON Schema refuses it (%v):\n%s", err, text)
		}
	}
	for _, text := range rejected {
		doc := mustParseDoc(t, text)
		if walkError(t, text) == "" {
			t.Errorf("probe meant to be refused is accepted by the walk:\n%s", text)
			continue
		}
		if validateDoc(t, s, doc) == nil {
			t.Errorf("the walk refuses this but the JSON Schema accepts it:\n%s", text)
		}
	}
}

// TestJSONSchemaAgreesOnNullForEveryKey writes `<key>: null` for every key of
// every closed mapping, beside the keys a valid mapping needs, and asks the
// walk and the schema for one verdict, so no key's nullability drifts.
func TestJSONSchemaAgreesOnNullForEveryKey(t *testing.T) {
	s := compiledSchema(t)
	// Per mapping: the keys a valid one needs, and where it sits (%s is its body).
	type nullCtx struct {
		needs map[string]string
		wrap  string
	}
	contexts := map[string]nullCtx{
		"WaivableFindings": {nil, "policy:\n  a:\n    waive:\n      s: { %s }\n"},
		"layerDocKeys":     {nil, "%s\n"},
		"policyTypeKeys":   {nil, "policy:\n  a: { %s }\n"},
		"retentionKeys":    {map[string]string{"days": "1"}, "policy:\n  a:\n    retention: { %s }\n"},
		"storageTypeKeys":  {map[string]string{"layout": "file"}, "storage:\n  a: { %s }\n"},
		"idPrefixDeclKeys": {map[string]string{"by": "kind", "map": "{ x: xa, y: ya }"},
			"storage:\n  a:\n    layout: file\n    id_prefix: { %s }\n"},
	}
	for _, l := range keyLists {
		c, ok := contexts[l.name]
		if !ok {
			t.Errorf("%s has no null-probe context", l.name)
			continue
		}
		for _, k := range l.keys {
			var pairs []string
			for _, other := range l.keys {
				if v, needed := c.needs[other]; needed && other != k {
					pairs = append(pairs, other+": "+v)
				}
			}
			text := fmt.Sprintf(c.wrap, strings.Join(append(pairs, k+": null"), ", "))
			walkOK := walkError(t, text) == ""
			schemaOK := validateDoc(t, s, mustParseDoc(t, text)) == nil
			if walkOK != schemaOK {
				t.Errorf("%s: walk accepts %v, JSON Schema accepts %v:\n%s", k, walkOK, schemaOK, text)
			}
		}
	}
}

// TestJSONSchemaKnownGaps pins the single-value rules JSON Schema cannot say,
// which docs/schema.md lists: the walk refuses each, the schema lets it by.
// A probe that starts failing here moved to one side; file it where it now
// belongs.
func TestJSONSchemaKnownGaps(t *testing.T) {
	s := compiledSchema(t)
	for _, text := range []string{
		"policy:\n  a: { retention: { days: 30.0 } }\n",
		"storage:\n  a: { layout: file, path: ../outside }\n",
		"storage:\n  a: { layout: file, path: /tmp/a }\n",
		"storage:\n  a: { layout: file, path: .khub/a }\n",
		"storage:\n  a: { layout: file, path: ['w/{nope}.md'] }\n",
	} {
		if walkError(t, text) == "" {
			t.Errorf("the walk now accepts this known gap:\n%s", text)
		}
		if validateDoc(t, s, mustParseDoc(t, text)) != nil {
			t.Errorf("the JSON Schema now refuses this known gap:\n%s", text)
		}
	}
}

// TestJSONSchemaOnTextKhubReadsAsANumber pins the values docs/schema.md lists
// as read differently: khub takes an unquoted 1_0 or 0b11 as a number
// and 2026-01-01 as a date, and an editor takes each as text, which the quoted
// document stands for.
func TestJSONSchemaOnTextKhubReadsAsANumber(t *testing.T) {
	s := compiledSchema(t)
	for _, c := range []struct {
		doc          string
		values       []string
		khub, editor bool
	}{
		{"policy:\n  a: { retention: { days: %s } }\n", []string{"1_0", "0b11"}, true, false},
		{"policy:\n  a: { orphan: %s }\n", []string{"0b1"}, true, false},
		{"policy:\n  a: { waive: { x: { orphans: %s } } }\n", []string{"2026-01-01", "1_0", "0b11"}, false, true},
		{"policy:\n  a: { locked_relations: [%s] }\n", []string{"2026-01-01", "1_0", "0b11"}, false, true},
		{"storage:\n  a: { layout: file, path: %s }\n", []string{"2026-01-01", "1_0", "0b11"}, false, true},
		{"storage:\n  a: { layout: file, id_prefix: { by: %s, map: { x: p, y: q } } }\n",
			[]string{"2026-01-01", "1_0", "0b11"}, false, true},
	} {
		for _, value := range c.values {
			text := fmt.Sprintf(c.doc, value)
			if reason := walkError(t, text); (reason == "") != c.khub {
				t.Errorf("khub accepts = %v, want %v (%s):\n%s", reason == "", c.khub, reason, text)
			}
			err := validateDoc(t, s, mustParseDoc(t, fmt.Sprintf(c.doc, "'"+value+"'")))
			if (err == nil) != c.editor {
				t.Errorf("an editor accepts = %v, want %v (%v):\n%s", err == nil, c.editor, err, text)
			}
		}
	}
}

// TestEveryBooleanShowsItsOwnMeaning holds each boolean key to its own
// description beside an inline rule. An editor resolves a $ref first and shows
// the shared definition's text on hover, in place of the key's.
func TestEveryBooleanShowsItsOwnMeaning(t *testing.T) {
	root := committedSchema(t)
	defs := []string{"definitions", "policy", "properties"}
	storage := []string{"definitions", "storage", "properties"}
	seen := map[string]string{}
	for _, c := range []struct {
		at         []string
		key, about string
	}{
		{defs, "required", "check reports the type's file when it is missing"},
		{defs, "orphan", "never reported as an orphan"},
		{defs, "path_refs", "may name a workspace file by its path"},
		{defs, "locked", "refuses a schema that drops this type"},
		{append(slices.Clone(defs), "retention", "properties"), "no_outbound", "no outbound edge"},
		{storage, "id_date", "carries the day it was minted"},
		{storage, "id_ordinal", "may open with an NNN- ordinal"},
	} {
		property := dig(t, root, append(slices.Clone(c.at), c.key))
		if keys := strings.Join(property.Keys(), ","); keys != "description,anyOf" {
			t.Errorf("%s holds %s, want its description beside an inline rule", c.key, keys)
		}
		text, _ := property.Value("description").(string)
		if !strings.Contains(text, c.about) {
			t.Errorf("%s says %q, want it to mention %q", c.key, text, c.about)
		}
		if other, dup := seen[text]; dup {
			t.Errorf("%s and %s share one description", c.key, other)
		}
		seen[text] = c.key
	}
	raw, err := os.ReadFile(jsonSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(raw, []byte(`"type": "boolean"`)); n != len(seen) {
		t.Errorf("the schema holds %d booleans, this test %d", n, len(seen))
	}
	if bytes.Contains(raw, []byte(`"allOf"`)) {
		t.Error("a $ref is wrapped to carry a description, which an editor does not show")
	}
}

// TestNonBlankIsTrimSpace holds nonBlank to strings.TrimSpace, rune by rune.
func TestNonBlankIsTrimSpace(t *testing.T) {
	re := regexp.MustCompile("^" + nonBlank + "$")
	for r := rune(0); r <= unicode.MaxRune; r++ {
		if utf8.ValidRune(r) && re.MatchString(string(r)) == unicode.IsSpace(r) {
			t.Errorf("nonBlank and unicode.IsSpace disagree on %U", r)
		}
	}
}

// probeOntology declares the types the probes configure: a, with an enum
// attribute an id prefix can be chosen by, and b.
const probeOntology = `version: 0.3.0.dev0
name: probe
ontology:
- concept: Kind
  type: ValueType
  extends: [String]
  requires: ["Kind IN ('x', 'y')"]
- concept: a
  type: EntityType
  relationships:
  - name: kind
    roles: [{ concept: Kind }]
    multiplicity: ManyToOne
    verbalizes: ['{a} is of kind {Kind}']
- concept: b
  type: EntityType
`

// walkError resolves one probe document beside probeOntology, every check of
// Resolve included. "" means accepted.
func walkError(t *testing.T, text string) string {
	t.Helper()
	if _, err := ResolveWith(nil, writeSchemaFiles(t, probeOntology, text)); err != nil {
		return err.Error()
	}
	return ""
}

// compiledSchema compiles the committed file with a draft-07 validator, which
// also checks it against the draft-07 meta-schema.
func compiledSchema(t *testing.T) *jsonschema.Schema {
	t.Helper()
	raw, err := os.ReadFile(jsonSchemaFile)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("policy-storage.schema.json", doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile("policy-storage.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// validateDoc validates a loaded layer document as an editor sees it: the
// JSON form of what khub read, so a YAML date is the string it spells.
func validateDoc(t *testing.T, s *jsonschema.Schema, doc any) error {
	t.Helper()
	text, err := canon.EncodeDisk(doc)
	if err != nil {
		t.Fatal(err)
	}
	v, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(v)
}

func mustParseDoc(t *testing.T, text string) *omap.Map {
	t.Helper()
	m, err := ParseDoc("probe.yaml", text)
	if err != nil {
		t.Fatalf("parse probe: %v\n%s", err, text)
	}
	return m
}

func parseLayerFile(t *testing.T, path string) *omap.Map {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return mustParseDoc(t, string(raw))
}

func dig(t *testing.T, m *omap.Map, path []string) *omap.Map {
	t.Helper()
	var cur any = m
	for _, p := range path {
		switch x := cur.(type) {
		case *omap.Map:
			cur, _ = x.Get(p)
		case []any:
			i, err := strconv.Atoi(p)
			if err != nil {
				t.Fatalf("bad index %q in %v", p, path)
			}
			cur = x[i]
		}
	}
	out, ok := cur.(*omap.Map)
	if !ok {
		t.Fatalf("no mapping at %v", path)
	}
	return out
}
