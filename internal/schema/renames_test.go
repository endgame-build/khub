package schema

import (
	"slices"
	"strings"
	"testing"
)

// renamedOntology declares every place a rename can sit: a relation, a field, a
// value type, a value type under another one, a list of values, and khub's own
// attribute declaration.
const renamedOntology = ossieHead + `
  - concept: ComponentKind
    type: ValueType
    extends: [String]
    requires: ["ComponentKind IN ('service', 'library', 'external')"]
    annotations: { khub: { renamed_values: { lib: library, vendor: external } } }
  - concept: SubKind
    type: ValueType
    extends: [ComponentKind]
  - concept: system
    type: EntityType
  - concept: component
    type: EntityType
    relationships:
    - name: platform
      roles: [{ concept: system }]
      verbalizes: ['x']
      annotations: { khub: { renamed_from: [system] } }
    - name: team
      roles: [{ concept: String }]
      multiplicity: ManyToOne
      verbalizes: ['x']
      annotations: { khub: { renamed_from: [owner, lead] } }
    - { name: kind,  roles: [{ concept: ComponentKind }], multiplicity: ManyToOne, verbalizes: ['x'] }
    - { name: kinds, roles: [{ concept: SubKind }], verbalizes: ['x'] }
    - name: contact
      roles: [{ concept: Any }]
      multiplicity: ManyToOne
      verbalizes: ['x']
      annotations:
        khub:
          attribute:
            type: text
            enum: [mail, chat]
            renamed_from: [reach]
            renamed_values: { email: mail }
`

func TestReadsDeclaredRenames(t *testing.T) {
	rt := typeOf(t, resolveWithCore(t, renamedOntology), "component")
	platform, _ := rt.Relations.Get("platform")
	if !slices.Equal(platform.RenamedFrom, []string{"system"}) {
		t.Errorf("platform.RenamedFrom = %v", platform.RenamedFrom)
	}
	if got := attrOf(t, rt, "team").RenamedFrom; !slices.Equal(got, []string{"owner", "lead"}) {
		t.Errorf("team.RenamedFrom = %v", got)
	}
	kinds := []ValueRename{{"lib", "library"}, {"vendor", "external"}}
	if got := attrOf(t, rt, "kind").RenamedValues; !slices.Equal(got, kinds) {
		t.Errorf("kind.RenamedValues = %v", got)
	}
	if got := attrOf(t, rt, "kinds").Items.RenamedValues; !slices.Equal(got, kinds) {
		t.Errorf("kinds items take the value type's renames through its supertype, got %v", got)
	}
	contact := attrOf(t, rt, "contact")
	if !slices.Equal(contact.RenamedFrom, []string{"reach"}) || !slices.Equal(contact.RenamedValues, []ValueRename{{"email", "mail"}}) {
		t.Errorf("contact = %v %v", contact.RenamedFrom, contact.RenamedValues)
	}

	for old, want := range map[string]string{"system": "platform", "owner": "team", "lead": "team", "reach": "contact"} {
		if to, ok := rt.RenamedTo(old); !ok || to != want {
			t.Errorf("RenamedTo(%s) = %q %v, want %s", old, to, ok, want)
		}
	}
	if to, ok := rt.RenamedTo("team"); ok {
		t.Errorf("a current name is no old one, got %q", to)
	}
}

// TestRefusesAmbiguousRenames holds every rename that could be read two ways, or
// not at all, refused when the schema loads.
func TestRefusesAmbiguousRenames(t *testing.T) {
	entity := func(relationships string) string {
		return ossieHead + "  - concept: Kind\n    type: ValueType\n    extends: [String]\n    requires: [\"Kind IN ('a', 'b')\"]\n" +
			"  - concept: note\n    type: EntityType\n    relationships:\n" + relationships
	}
	rel := func(name, concept, khub string) string {
		return "    - { name: " + name + ", roles: [{ concept: " + concept + " }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: " + khub + " } }\n"
	}
	values := func(renamed string) string {
		return ossieHead + "  - concept: Kind\n    type: ValueType\n    extends: [String]\n    requires: [\"Kind IN ('a', 'b')\"]\n" +
			"    annotations: { khub: { renamed_values: " + renamed + " } }\n" +
			"  - concept: note\n    type: EntityType\n    relationships:\n" + rel("kind", "Kind", "{}")
	}
	cases := []struct{ name, doc, code, want string }{
		{"the old name is a field again", entity(rel("team", "String", "{ renamed_from: [owner] }") + rel("owner", "String", "{}")),
			"schema_error", "note.team is renamed from 'owner', which note declares again"},
		{"the old name is a relation again", entity(rel("team", "String", "{ renamed_from: [owner] }") + rel("owner", "note", "{}")),
			"schema_error", "which note declares again"},
		{"a field renamed from itself", entity(rel("team", "String", "{ renamed_from: [team] }")),
			"schema_error", "note.team is renamed from 'team', which note declares again"},
		{"the old name is built in", entity(rel("heading", "String", "{ renamed_from: [title] }")),
			"schema_error", "note.heading is renamed from 'title', which khub declares on every type; remove the rename and move the values by hand"},
		{"two elements claim one old name", entity(rel("team", "String", "{ renamed_from: [owner] }") + rel("lead", "note", "{ renamed_from: [owner] }")),
			"schema_error", "note.team and note.lead are both renamed from 'owner'"},
		{"an empty old name", entity(rel("team", "String", "{ renamed_from: [' '] }")),
			"invalid_schema", "note.team is renamed from an empty name"},
		{"the old value is in the enum again", values("{ b: a }"),
			"schema_error", "note.kind renames the value 'b', which its enum holds again"},
		{"two values cannot swap", values("{ a: b, b: a }"),
			"schema_error", "which its enum holds again"},
		{"the new value is not in the enum", values("{ c: d }"),
			"schema_error", "note.kind renames 'c' to 'd', which its enum does not hold"},
		{"values of a field with no enum", entity(rel("team", "Any", "{ attribute: { type: text, renamed_values: { a: b } } }")),
			"schema_error", "note.team renames values and declares no enum"},
		{"a name inside an object", entity(rel("team", "Any", "{ attribute: { type: object, fields: { lead: { renamed_from: [boss] } } } }")),
			"schema_error", "note.team.lead declares a rename, and khub renames only the fields and relations of a type"},
		{"values inside an object", entity(rel("team", "Any", "{ attribute: { type: list, items: { type: object, fields: { lead: { enum: [a], renamed_values: { b: a } } } } } }")),
			"schema_error", "note.team.lead declares a rename"},
		{"a new value that is no text", values("{ c: 3 }"), "invalid_schema", "renamed_values.c: Input should be a valid string"},
		{"no mapping", values("[c]"), "invalid_schema", "renamed_values: Input should be a valid dictionary"},
		{"no list", entity(rel("team", "String", "{ renamed_from: owner }")), "invalid_schema", "renamed_from: Input should be a valid list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			le := resolveLocatedWithCore(t, tc.doc)
			if le.Code != tc.code || !strings.Contains(le.Message, tc.want) {
				t.Errorf("got %s %q, want %s containing %q", le.Code, le.Message, tc.code, tc.want)
			}
		})
	}
}

// TestReservedKeysAreNoOldNames holds the keys a layout reads for itself out of
// renamed_from: a row's slug and the prose of a file that is not Markdown.
func TestReservedKeysAreNoOldNames(t *testing.T) {
	doc := func(old, storage string) []string {
		return []string{ossieHead + "  - concept: note\n    type: EntityType\n    relationships:\n" +
			"    - { name: team, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: { renamed_from: [" + old + "] } } }\n",
			"storage:\n  note: " + storage + "\n"}
	}
	for _, tc := range []struct{ old, storage string }{
		{"slug", "{ layout: collection, path: notes.yaml }"},
		{"body", "{ layout: file, path: notes, format: yaml }"},
	} {
		le := resolveLocatedWithCore(t, doc(tc.old, tc.storage)...)
		if le.Code != "schema_error" || !strings.Contains(le.Message, "note.team is renamed from '"+tc.old+"', a key khub reads itself") {
			t.Errorf("%s: got %s %q", tc.old, le.Code, le.Message)
		}
	}
	resolveWithCore(t, doc("body", "{ layout: file, path: notes }")...)
}

// TestStorageAndDefaultsNameCurrentNames holds a schema refused while a path
// template places files by a former name, or a default is a former value.
func TestStorageAndDefaultsNameCurrentNames(t *testing.T) {
	doc := func(khub string) string {
		return ossieHead + "  - concept: Kind\n    type: ValueType\n    extends: [String]\n    requires: [\"Kind IN ('a', 'b')\"]\n" +
			"    annotations: { khub: { renamed_values: { c: b } } }\n" +
			"  - concept: note\n    type: EntityType\n    relationships:\n" +
			"    - { name: team, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: { renamed_from: [owner, lead] } } }\n" +
			"    - { name: part_of, roles: [{ concept: note }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: { renamed_from: [parent] } } }\n" +
			"    - { name: kind, roles: [{ concept: Kind }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: " + khub + " } }\n" +
			"    - { name: kinds, roles: [{ concept: Kind }], verbalizes: ['x'], annotations: { khub: " + khub + " } }\n"
	}
	storage := func(path string) string { return "storage:\n  note: { layout: file, path: " + path + " }\n" }
	for _, tc := range []struct{ name, khub, path, want string }{
		{"a field", "{}", "'notes/{lead}/{slug}.md'", "note.path in .khub/s1.yaml names the placeholder {lead}, a former name of 'team'; write {team}"},
		{"two former names of one field", "{}", "'notes/{lead}/{owner}/{slug}.md'", "note.path in .khub/s1.yaml names the placeholders {lead} and {owner}, which are one field now, 'team'; keep one placeholder and move the files to match"},
		{"a former name beside the current one", "{}", "'notes/{team}/{lead}/{slug}.md'", "names the placeholders {team} and {lead}, which are one field now, 'team'"},
		{"a relation in a list of paths", "{}", "['notes/{slug}.md', 'notes/{parent}/{slug}.md']", "names the placeholder {parent}, a former name of 'part_of'; write {part_of}"},
		{"a default", "{ default: c }", "notes", "note.kind has the default 'c', a former value; write 'b'"},
	} {
		le := resolveLocatedWithCore(t, doc(tc.khub), storage(tc.path))
		if le.Code != "schema_error" || !strings.Contains(le.Message, tc.want) {
			t.Errorf("%s: got %s %q, want %q", tc.name, le.Code, le.Message, tc.want)
		}
	}
	resolveWithCore(t, doc("{ default: b }"), storage("'notes/{team}/{part_of}/{slug}.md'"))
}

// TestABaseFieldMayBeRenamedInto holds a type that redeclares a base field
// giving it a former name of its own.
func TestABaseFieldMayBeRenamedInto(t *testing.T) {
	rt := typeOf(t, resolveWithCore(t, ossieHead+`
  - concept: note
    type: EntityType
    relationships:
    - { name: author, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['x'], annotations: { khub: { renamed_from: [writer] } } }
`), "note")
	if to, ok := rt.RenamedTo("writer"); !ok || to != "author" {
		t.Errorf("RenamedTo(writer) = %q %v", to, ok)
	}
}
