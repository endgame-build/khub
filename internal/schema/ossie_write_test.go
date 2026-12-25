package schema

import (
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/ossie/ossietest"
)

// toOssie translates a khub-vocabulary ontology document over coreBase and
// returns the Ossie document as it is written to disk. It fails the test when
// the upstream Ossie schema rejects the document.
func toOssie(t *testing.T, legacy string) string {
	t.Helper()
	doc, err := OssieOntology(loadYAMLDoc(t, coreBase), loadYAMLDoc(t, legacy), "t")
	if err != nil {
		t.Fatalf("OssieOntology failed: %v", err)
	}
	text, err := canon.DumpWide(doc)
	if err != nil {
		t.Fatal(err)
	}
	asJSON, err := canon.EncodeCLI(doc)
	if err != nil {
		t.Fatal(err)
	}
	ossietest.Ontology(t, asJSON)
	return text
}

var translateCases = []struct{ name, legacy string }{
	{"types with nothing declared", "ontology:\n  entities:\n    actor: {}\n    component: {}\n"},
	{"scalars, a default and a capture cue", `
ontology:
  entities:
    note:
      when: a thing worth noting happens
      attributes:
        weight:  { type: number }
        due:     { type: date }
        seen:    { type: datetime }
        done:    { type: bool, default: true }
        rank:    { type: number, default: 3 }
        mood:    { default: calm }
        summary: { type: text, required: true }
        extra:   { required: false }
`},
	{"enums and patterns", `
ontology:
  entities:
    use-case:
      attributes:
        trigger: { enum: [human, scheduled], required: true }
        kind:    { enum: [a, b] }
        code:    { pattern: '[A-Z]{3}-\d+' }
        quoted:  { pattern: "it's", enum: ["it's", ''] }
        level:   { type: number, enum: ['1', '2'] }
    flow:
      attributes:
        trigger: { enum: [human, scheduled] }
        kind:    { enum: [x, y] }
`},
	{"relations", `
ontology:
  entities:
    actor: {}
    component: {}
    use-case:
      relations:
        actor:     { to: actor, required: true }
        served_by: { to: component, many: true, inverse: serves }
        about:     { to: any }
        anything:  { to: any, many: true, required: true }
        owner:     { to: [actor, component] }
        owners:    { to: [component, actor], many: true }
        parent:    { to: use-case, acyclic: true }
`},
	{"lists and objects", `
ontology:
  entities:
    note:
      attributes:
        labels: { type: list }
        scores: { type: list, items: { type: number } }
        words:  { type: list, items: { type: text } }
        moods:  { type: list, items: { enum: [calm, loud] } }
        steps:
          type: list
          required: true
          items: { type: object, fields: { at: { type: datetime }, by: { required: true } } }
        window:
          type: object
          fields:
            from: { type: date }
            to:   { type: date, default: 2026-01-01 }
            nested: { type: object, fields: { deep: { type: list, items: { pattern: '\d+' } } } }
`},
	{"base attributes overridden", `
ontology:
  entities:
    meeting:
      attributes:
        title:   { required: true }
        created: { required: false }
        updated: { required: true }
        tags:    { required: true }
    report:
      attributes:
        title:   { type: number }
        created: { pattern: '\d{4}-.*' }
        draft:   { default: true }
        author:  { enum: [ana, ben] }
        tags:    { type: list, items: { enum: [red, blue] } }
`},
	{"a base relation redeclared", `
ontology:
  entities:
    note:
      relations:
        related: { to: note, required: true }
`},
	{"value types that differ only in an empty enum member or a control byte", `
ontology:
  entities:
    note:
      attributes:
        a: { pattern: 'x' }
        b: { enum: [''], pattern: 'x' }
        c: { enum: ["p\u0002q"] }
        d: { enum: [p, q] }
`},
	{"names spelled like a built-in but for case", `
ontology:
  entities:
    string:
      attributes:
        STRING: { enum: [q], required: true }
        any:    { required: true }
    date: {}
`},
	{"a relation that is its own inverse on its own type", `
ontology:
  entities:
    y:
      relations:
        y: { to: y, inverse: y }
`},
	{"defaults of every YAML kind", `
ontology:
  entities:
    note:
      attributes:
        a: { default: "3" }
        b: { default: 3 }
        c: { default: false }
        d: { default: 0 }
        e: { type: list, default: [x, y] }
        f: { type: object, default: { k: v } }
        g: { type: date, default: 2026-01-01 }
`},
	{"renamed fields, relations and values", `
ontology:
  entities:
    note:
      attributes:
        team:  { renamed_from: [owner, lead] }
        kind:  { enum: [library, service], renamed_values: { lib: library } }
        plain: { enum: [library, service] }
        kinds: { type: list, renamed_from: [sorts], items: { enum: [library], renamed_values: { lib: library } } }
        seen:  { type: object, renamed_from: [met], fields: { at: { type: date } } }
      relations:
        platform: { to: note, renamed_from: [system] }
`},
	{"names an expression must quote", `
ontology:
  entities:
    order:
      attributes:
        date:  { required: true }
        Date:  { required: true }
        in:    { enum: [a], required: true }
        My Field: { required: true }
      relations:
        from:  { to: order, required: true }
    Order:
      attributes:
        title: { required: true }
    trigger:
      attributes:
        trigger: { enum: [a, b] }
`},
}

// TestTranslateRoundTrip holds a khub-vocabulary ontology and its Ossie
// translation resolving to the same schema.
func TestTranslateRoundTrip(t *testing.T) {
	for _, tc := range translateCases {
		t.Run(tc.name, func(t *testing.T) {
			want := describe(resolveWithCore(t, tc.legacy))
			text := toOssie(t, tc.legacy)
			got := resolveWithCore(t, text)
			if d := describe(got); d != want {
				t.Errorf("the translation resolves differently.\n--- khub vocabulary\n%s--- Ossie\n%s--- document\n%s", want, d, text)
			}
			if got.KhubVocabulary || len(got.Unevaluated) > 0 {
				t.Errorf("khub vocabulary=%v unevaluated=%v, want an Ossie schema khub evaluates in full\n%s", got.KhubVocabulary, got.Unevaluated, text)
			}
		})
	}
}

// TestTranslateIsStable holds the same input giving the same bytes.
func TestTranslateIsStable(t *testing.T) {
	for _, tc := range translateCases {
		if a, b := toOssie(t, tc.legacy), toOssie(t, tc.legacy); a != b {
			t.Errorf("%s: two translations differ", tc.name)
		}
	}
}

func TestTranslateShapesTheDocument(t *testing.T) {
	text := toOssie(t, translateCases[2].legacy)
	for _, want := range []string{
		"version: 0.3.0.dev0\n",
		"name: t\n",
		"- concept: Trigger\n",
		"  - Trigger IN ('human', 'scheduled')\n",
		"- concept: UseCaseKind\n",
		"- concept: FlowKind\n",
		`  - REGEXP_LIKE(Code, '[A-Z]{3}-\d+')`,
		`  - '"use-case".trigger'`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the document lacks %q\n%s", want, text)
		}
	}
	if n := strings.Count(text, "\n- concept: Trigger\n"); n != 1 {
		t.Errorf("two types with the same enum share one value type, got %d", n)
	}
}

// TestTranslateRefusesWhatOssieCannotSay covers the documents with no Ossie
// form.
func TestTranslateRefusesWhatOssieCannotSay(t *testing.T) {
	cases := []struct{ legacy, want string }{
		{"ontology:\n  entities:\n    String: {}\n", "'String' is a built-in Ossie concept"},
		{"ontology:\n  entities: {}\n", "no type is declared"},
		{"ontology:\n  entities:\n    note:\n      attributes:\n        ' ': {}\n", "needs a name"},
		{"ontology:\n  entities:\n    note:\n      relations:\n        '': {to: any}\n", "needs a name"},
		{"ontology:\n  entities:\n    note: {}\npolicy:\n  note: {orphan: true}\n", "holds no policy block; move it to policy.yaml"},
		{"ontology:\n  entities:\n    note: {}\nstorage:\n  note: {layout: file}\n", "holds no storage block; move it to storage.yaml"},
		{ossieHead + "  - { concept: note, type: EntityType }\n", "is an Ossie ontology already"},
	}
	for _, tc := range cases {
		_, err := OssieOntology(loadYAMLDoc(t, coreBase), loadYAMLDoc(t, tc.legacy), "t")
		le := asLocatedErr(t, err)
		if le.Code != "invalid_schema" || !strings.Contains(le.Message, tc.want) {
			t.Errorf("got %s %q, want invalid_schema containing %q", le.Code, le.Message, tc.want)
		}
	}
}

// TestTranslateCarriesThePresetVersion holds a preset's own version moving to
// khub's annotation, where it cannot be taken for the Ossie version.
func TestTranslateCarriesThePresetVersion(t *testing.T) {
	text := toOssie(t, "version: \"0.7.0\"\nontology:\n  entities:\n    note: {}\n")
	if !strings.Contains(text, "version: 0.3.0.dev0\n") || !strings.Contains(text, "annotations:\n  khub:\n    version: 0.7.0\n") {
		t.Errorf("the preset version is not under annotations.khub\n%s", text)
	}
	resolveWithCore(t, text)
}

// TestTranslateWritesABaseListAsWhatItIs holds an override of a base list of
// objects written as a list, where a relationship to many strings would
// misstate it to every other reader.
func TestTranslateWritesABaseListAsWhatItIs(t *testing.T) {
	base := loadYAMLDoc(t, "ontology:\n  base:\n    attributes:\n      verified: { type: list, items: { type: object, fields: { by: {} } } }\n")
	legacy := "ontology:\n  entities:\n    note:\n      attributes:\n        verified: { required: true }\n"
	doc, err := OssieOntology(base, loadYAMLDoc(t, legacy), "t")
	if err != nil {
		t.Fatal(err)
	}
	text, _ := canon.DumpWide(doc)
	if !strings.Contains(text, "concept: Any") || !strings.Contains(text, "attribute:\n          type: list") {
		t.Errorf("the override is not written as a list\n%s", text)
	}
}
