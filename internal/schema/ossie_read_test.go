package schema

import (
	"fmt"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

// describe renders every resolved fact a consumer can read, so two schemas
// with the same description are the same schema.
func describe(s *ResolvedSchema) string {
	var b strings.Builder
	for _, tn := range s.Types.Keys() {
		rt, _ := s.Types.Get(tn)
		when := "-"
		if rt.When != nil {
			when = *rt.When
		}
		fmt.Fprintf(&b, "type %s when=%q\n", tn, when)
		for _, an := range rt.Attributes.Keys() {
			a, _ := rt.Attributes.Get(an)
			describeAttr(&b, "  ", a)
		}
		for _, rn := range rt.Relations.Keys() {
			r, _ := rt.Relations.Get(rn)
			inv := "-"
			if r.Inverse != nil {
				inv = *r.Inverse
			}
			fmt.Fprintf(&b, "  rel %s to=%v kind=%s many=%v required=%v inverse=%s acyclic=%v renamed=%q\n",
				r.Predicate, r.Targets, r.Kind, r.Many, r.Required, inv, r.Acyclic, r.RenamedFrom)
		}
	}
	return b.String()
}

func describeAttr(b *strings.Builder, indent string, a *ResolvedAttribute) {
	pat := "-"
	if a.Pattern != nil {
		pat = *a.Pattern
	}
	fmt.Fprintf(b, "%sattr %s type=%s required=%v enum=%q pattern=%s default=%#v overridden=%v renamed=%q values=%q\n",
		indent, a.Name, a.BaseType, a.Required, a.Enum, pat, a.Default, a.OverriddenFromBase, a.RenamedFrom, a.RenamedValues)
	if a.Fields != nil {
		for _, k := range a.Fields.Keys() {
			f, _ := a.Fields.Get(k)
			describeAttr(b, indent+"  field ", f)
		}
	}
	if a.Items != nil {
		describeAttr(b, indent+"  items ", a.Items)
	}
}

const ossieHead = "version: 0.3.0.dev0\nname: t\nontology:\n"

// TestOssieReadsAsTheSameSchema holds each khub-vocabulary construct equal to
// its Ossie form after resolution.
func TestOssieReadsAsTheSameSchema(t *testing.T) {
	cases := []struct {
		name   string
		legacy string
		ossie  string
	}{
		{"scalar attributes and a capture cue", `
ontology:
  entities:
    note:
      when: a thing worth noting happens
      attributes:
        weight: { type: number }
        due:    { type: date }
        seen:   { type: datetime }
        done:   { type: bool, default: true }
        summary: { type: text, required: true }
`, ossieHead + `
  - concept: note
    type: EntityType
    requires: [note.summary]
    relationships:
      - { name: weight,  roles: [{ concept: Decimal }],  multiplicity: ManyToOne, verbalizes: ['x'] }
      - { name: due,     roles: [{ concept: Date }],     multiplicity: ManyToOne, verbalizes: ['x'] }
      - { name: seen,    roles: [{ concept: DateTime }], multiplicity: ManyToOne, verbalizes: ['x'] }
      - name: done
        roles: [{ concept: Boolean }]
        multiplicity: ManyToOne
        verbalizes: ['x']
        annotations: { khub: { default: true } }
      - { name: summary, roles: [{ concept: String }],   multiplicity: ManyToOne, verbalizes: ['x'] }
    annotations:
      khub: { when: a thing worth noting happens }
`},
		{"enum and pattern through value types", `
ontology:
  entities:
    use-case:
      attributes:
        trigger: { enum: [human, scheduled], required: true }
        code:    { pattern: '[A-Z]{3}-\d+' }
`, ossieHead + `
  - concept: Trigger
    type: ValueType
    extends: [String]
    requires: ["Trigger IN ('human', 'scheduled')"]
  - concept: Code
    type: ValueType
    extends: [String]
    requires: ["REGEXP_LIKE(Code, '[A-Z]{3}-\\d+')"]
  - concept: use-case
    type: EntityType
    requires: ['"use-case".trigger']
    relationships:
      - { name: trigger, roles: [{ concept: Trigger }], multiplicity: ManyToOne, verbalizes: ['x'] }
      - { name: code,    roles: [{ concept: Code }],    multiplicity: ManyToOne, verbalizes: ['x'] }
`},
		{"relations: typed, many, any, union, inverse, acyclic, required", `
ontology:
  entities:
    actor: {}
    component: {}
    use-case:
      relations:
        actor:     { to: actor, required: true }
        served_by: { to: component, many: true, inverse: serves }
        about:     { to: any }
        owner:     { to: [actor, component] }
        parent:    { to: use-case, acyclic: true }
`, ossieHead + `
  - { concept: actor, type: EntityType }
  - { concept: component, type: EntityType }
  - concept: use-case
    type: EntityType
    requires: ['"use-case".actor']
    relationships:
      - { name: actor, roles: [{ concept: actor }], multiplicity: ManyToOne, verbalizes: ['x'] }
      - name: served_by
        roles: [{ concept: component }]
        verbalizes: ['x', 'y']
        annotations: { khub: { inverse: serves } }
      - { name: about, roles: [{ concept: Any }], multiplicity: ManyToOne, verbalizes: ['x'] }
      - name: owner
        roles: [{ concept: Any }]
        multiplicity: ManyToOne
        verbalizes: ['x']
        annotations: { khub: { to: [actor, component] } }
      - name: parent
        roles: [{ concept: use-case }]
        multiplicity: ManyToOne
        verbalizes: ['x']
        annotations: { khub: { acyclic: true } }
`},
		{"lists and objects", `
ontology:
  entities:
    note:
      attributes:
        labels: { type: list }
        steps:
          type: list
          items: { type: object, fields: { at: { type: datetime }, by: { required: true } } }
        window:
          type: object
          fields: { from: { type: date }, to: { type: date } }
`, ossieHead + `
  - concept: note
    type: EntityType
    relationships:
      - { name: labels, roles: [{ concept: String }], verbalizes: ['x'] }
      - name: steps
        roles: [{ concept: Any }]
        verbalizes: ['x']
        annotations:
          khub:
            attribute:
              type: list
              items: { type: object, fields: { at: { type: datetime }, by: { required: true } } }
      - name: window
        roles: [{ concept: Any }]
        multiplicity: ManyToOne
        verbalizes: ['x']
        annotations:
          khub:
            attribute:
              type: object
              fields: { from: { type: date }, to: { type: date } }
`},
		{"base attributes: tightened, relaxed and redeclared", `
ontology:
  entities:
    meeting:
      attributes:
        title:   { required: true }
        created: { required: false }
        updated: { required: true }
`, ossieHead + `
  - concept: meeting
    type: EntityType
    requires: [meeting.title, meeting.updated]
    relationships:
      - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['x'] }
    annotations:
      khub: { optional: [created] }
`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := describe(resolveWithCore(t, tc.legacy))
			got := describe(resolveWithCore(t, tc.ossie))
			if got != want {
				t.Errorf("Ossie form resolves differently.\n--- khub vocabulary\n%s--- Ossie\n%s", want, got)
			}
		})
	}
}

func TestOssieMarksTheAuthoredForm(t *testing.T) {
	if s := resolveWithCore(t, ossieHead+"  - { concept: note, type: EntityType }\n"); s.KhubVocabulary {
		t.Error("an Ossie document is not khub's vocabulary")
	}
	if s := resolveWithCore(t, "ontology:\n  entities:\n    note: {}\n"); !s.KhubVocabulary {
		t.Error("ontology.entities is khub's vocabulary")
	}
}

// TestOssieKeepsAndReportsWhatItDoesNotEvaluate holds the file loading with
// each construct khub does not act on listed.
func TestOssieKeepsAndReportsWhatItDoesNotEvaluate(t *testing.T) {
	s := resolveWithCore(t, ossieHead+`
  - concept: Amount
    type: ValueType
    extends: [Decimal, Integer]
    requires: ['Amount >= 0']
    relationships:
      - { name: currency, roles: [{ concept: String }], verbalizes: ['x'] }
  - concept: party
    type: EntityType
  - concept: invoice
    type: EntityType
    extends: [party]
    derived_by: ['party.kind']
    requires:
      - invoice.title
      - invoice.paid_at >= invoice.issued_at
      - invoice.sold_to_on
      - invoice.kind
    relationships:
      - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['x'] }
      - { name: flagged, verbalizes: ['x'] }
      - name: sold_to_on
        roles: [{ concept: party }, { concept: Date }]
        verbalizes: ['x']
      - name: total
        roles: [{ concept: Amount }]
        multiplicity: ManyToOne
        requires: ['total > 0']
        verbalizes: ['x']
`)
	var got []string
	for _, u := range s.Unevaluated {
		got = append(got, u.Concept+"|"+u.Relationship+"|"+u.Rule)
	}
	want := []string{
		"Amount||Amount >= 0",
		"Amount|currency|currency",
		"Amount||extends",
		"invoice||extends",
		"invoice||party.kind",
		"invoice|flagged|flagged",
		"invoice|sold_to_on|sold_to_on",
		"invoice|total|total > 0",
		"invoice||invoice.paid_at >= invoice.issued_at",
		"invoice||invoice.sold_to_on",
		"invoice||invoice.kind",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("unevaluated =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	inv := typeOf(t, s, "invoice")
	if a, _ := inv.Attributes.Get("title"); !a.Required {
		t.Error("the presence rule beside an unevaluated one still applies")
	}
	if inv.Attributes.Has("flagged") || inv.Relations.Has("sold_to_on") {
		t.Error("a relationship khub cannot model becomes neither a field nor an edge")
	}
	if a, ok := inv.Attributes.Get("total"); !ok || a.BaseType != "number" {
		t.Error("a value type with an unevaluated rule still gives its attribute a type")
	}
}

func TestOssieRefusals(t *testing.T) {
	cases := []struct {
		name, doc, code, msg string
	}{
		{"unknown spec version",
			"version: 9.9.9\nname: t\nontology:\n  - { concept: note, type: EntityType }\n",
			"schema_version_unsupported", "is Ossie version '9.9.9', and this khub reads 0.3.0.dev0"},
		{"no spec version",
			"name: t\nontology:\n  - { concept: note, type: EntityType }\n",
			"schema_version_unsupported", "states no Ossie version; add `version: 0.3.0.dev0`"},
		{"a presence rule naming nothing",
			ossieHead + "  - concept: note\n    type: EntityType\n    requires: [note.titel]\n",
			"invalid_schema", "Invalid schema at ontology.note.requires.0: Value error, 'titel' names no relationship of note"},
		{"a presence rule naming a base relation",
			ossieHead + "  - concept: note\n    type: EntityType\n    requires: [note.depends_on]\n",
			"invalid_schema", "Invalid schema at ontology.note.requires.0: Value error, 'depends_on' is a base relation; redeclare it on note to require it"},
		{"an unknown khub key on a role",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - name: about\n        roles: [{ concept: Any, annotations: { khub: { to: [note] } } }]\n        verbalizes: ['x']\n",
			"raw_linkml_smuggled", "Unknown construct 'to' (not khub vocabulary) at ontology.note.relationships.about.roles.0.annotations.khub.to"},
		{"an unknown key on a value type's relationship",
			ossieHead + "  - concept: Code\n    type: ValueType\n    extends: [String]\n    relationships:\n      - { name: a, verbalizes: ['x'], many: true }\n",
			"raw_linkml_smuggled", "Unknown construct 'many' (not Ossie 0.3.0.dev0) at ontology.Code.relationships.a.many"},
		{"a value type extending no value type",
			ossieHead + "  - { concept: Code, type: ValueType, extends: [Ghost] }\n",
			"invalid_schema", "Invalid schema at ontology.Code.extends.0: Value error, 'Ghost' is no value type"},
		{"a pattern RE2 cannot compile",
			ossieHead + "  - concept: Code\n    type: ValueType\n    extends: [String]\n    requires: [\"REGEXP_LIKE(Code, '[')\"]\n",
			"invalid_schema", "Invalid schema at ontology.Code.requires.0: Value error, invalid pattern"},
		{"a base attribute redeclared as a relation",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - { name: title, roles: [{ concept: note }], verbalizes: ['x'] }\n",
			"invalid_schema", "Invalid schema at ontology.note.relationships.title: Value error, 'title' is a base attribute, and note declares it as a relation; rename one"},
		{"a misplaced facet names the relationship",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - name: a\n        roles: [{ concept: Any }]\n        verbalizes: ['x']\n        annotations: { khub: { attribute: { type: text, fields: { b: {} } } } }\n",
			"invalid_schema", "Invalid schema at ontology.note.relationships.a.fields"},
		{"unknown root key",
			ossieHead + "  - { concept: note, type: EntityType }\nentitles: {}\n",
			"raw_linkml_smuggled", "Unknown construct 'entitles' (not Ossie 0.3.0.dev0) at entitles"},
		{"unknown relationship key",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - { name: a, verbalizes: ['x'], many: true }\n",
			"raw_linkml_smuggled", "Unknown construct 'many' (not Ossie 0.3.0.dev0) at ontology.note.relationships.a.many"},
		{"unknown khub annotation",
			ossieHead + "  - concept: note\n    type: EntityType\n    annotations: { khub: { wen: now } }\n",
			"raw_linkml_smuggled", "Unknown construct 'wen' (not khub vocabulary) at ontology.note.annotations.khub.wen"},
		{"a concept declared twice",
			ossieHead + "  - { concept: note, type: EntityType }\n  - { concept: note, type: EntityType }\n",
			"duplicate_type", "Duplicate type 'note'"},
		{"a built-in redeclared",
			ossieHead + "  - { concept: String, type: ValueType }\n",
			"duplicate_type", "Duplicate type 'String'"},
		{"a relationship declared twice",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - { name: a, roles: [{ concept: String }], verbalizes: ['x'] }\n      - { name: a, roles: [{ concept: String }], verbalizes: ['x'] }\n",
			"invalid_schema", "Invalid schema at ontology.note.relationships.a: Value error, relationship 'a' is declared twice on note"},
		{"missing verbalizes",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - { name: a, roles: [{ concept: String }] }\n",
			"invalid_schema", "Invalid schema at ontology.note.relationships.a.verbalizes: Field required"},
		{"concept type outside the two kinds",
			ossieHead + "  - { concept: note, type: Thing }\n",
			"invalid_schema", "Invalid schema at ontology.note.type: Input should be 'EntityType' or 'ValueType'"},
		{"unknown target",
			ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n      - { name: about, roles: [{ concept: ghost }], verbalizes: ['x'] }\n",
			"unknown_relation_target", "Type 'note' relation 'about' targets unknown type 'ghost'"},
		{"a value type with no built-in ancestor",
			ossieHead + "  - { concept: Code, type: ValueType }\n",
			"invalid_schema", "Invalid schema at ontology.Code.extends: Value error, a value type extends a built-in value type such as String"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			le := resolveLocatedWithCore(t, tc.doc)
			if le.Code != tc.code || !strings.Contains(le.Message, tc.msg) {
				t.Errorf("got %s %q, want %s containing %q", le.Code, le.Message, tc.code, tc.msg)
			}
		})
	}
}

func TestOssieAndKhubVocabularyDoNotMix(t *testing.T) {
	le := resolveLocatedWithCore(t,
		ossieHead+"  - { concept: note, type: EntityType }\n",
		"ontology:\n  entities:\n    memo: {}\n")
	if le.Code != "invalid_schema" || !strings.Contains(le.Message, "ontology.entities") {
		t.Errorf("got %s %q", le.Code, le.Message)
	}
}

// TestOssiePolicyAndStorageStillAnnotate holds the other two layers working
// over types an Ossie document declares.
func TestOssiePolicyAndStorageStillAnnotate(t *testing.T) {
	s := resolveWithCore(t,
		ossieHead+"  - { concept: note, type: EntityType }\n",
		"policy:\n  note: { orphan: true }\nstorage:\n  note: { layout: folder, path: notes }\n")
	n := typeOf(t, s, "note")
	if !n.Orphan || n.Storage.Layout != LayoutFolder || *n.Storage.Path != "notes" {
		t.Errorf("policy and storage did not apply: %+v", n.Storage)
	}
}

func TestDeclaredTypesReadsBothForms(t *testing.T) {
	khub := loadYAMLDoc(t, "ontology:\n  entities:\n    b: {}\n    a: {sneaky: 1}\n")
	ossieDoc := loadYAMLDoc(t, ossieHead+"  - { concept: V, type: ValueType }\n  - { concept: b, type: EntityType }\n  - not a mapping\n  - { concept: a, type: EntityType, sneaky: 1 }\n")
	for name, doc := range map[string]*omap.Map{"khub vocabulary": khub, "Ossie": ossieDoc} {
		if got := DeclaredTypes(doc); strings.Join(got, ",") != "b,a" {
			t.Errorf("%s: DeclaredTypes = %v, want [b a]", name, got)
		}
	}
	if got := DeclaredTypes(loadYAMLDoc(t, "policy: {}\n")); len(got) != 0 {
		t.Errorf("a document with no ontology declares nothing, got %v", got)
	}
}
