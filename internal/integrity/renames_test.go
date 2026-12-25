package integrity

import (
	"testing"
)

const renamedNotes = `version: 0.3.0.dev0
name: renames
ontology:
  - concept: Tone
    type: ValueType
    extends: [String]
    requires: ["Tone IN ('calm', 'loud')"]
    annotations: { khub: { renamed_values: { quiet: calm } } }
  - concept: note
    type: EntityType
    relationships:
      - { name: tag, roles: [{ concept: String }], annotations: { khub: { renamed_from: [label] } }, verbalizes: ["{note} has {tag}"] }
      - { name: tone, multiplicity: ManyToOne, roles: [{ concept: Tone }], verbalizes: ["{note} has {tone}"] }
      - { name: cites, roles: [{ concept: note }], annotations: { khub: { renamed_from: [refs] } }, verbalizes: ["{note} cites {note}"] }
  - { concept: vendor, type: EntityType }
`

// A former name is validate's error in every mode, once, and check does not
// list it among the undeclared keys.
func TestValidateReportsFormerNames(t *testing.T) {
	root := leftoverWorkspace(t, map[string]string{
		".khub/ontology.yaml": renamedNotes,
		"notes/a.md":          "---\ntype: note\n" + stamped + "label: x\ntone: quiet\nrefs: [b]\nother: 1\n---\n",
		"notes/b.md":          "---\ntype: note\n" + stamped + "tag: x\ntone: shrill\n---\n",
	})
	want := []string{
		"note/a label: 'label' is now 'tag' — run `khub schema migrate --execute` to rename it",
		"note/a tone: 'quiet' is not a valid tone (calm, loud); it is now 'calm' — run `khub schema migrate --execute` to replace it",
		"note/a refs: 'refs' is now 'cites' — run `khub schema migrate --execute` to rename it",
		"note/b tone: 'shrill' is not a valid tone (calm, loud)",
	}
	for _, strict := range []bool{false, true} {
		report, err := Validate(root, nil, strict)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, e := range report.Errors {
			if e.Field == "other" && strict {
				continue
			}
			got = append(got, e.Type+"/"+e.Slug+" "+e.Field+": "+e.Reason)
		}
		if len(got) != len(want) {
			t.Fatalf("strict %v: %q", strict, got)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("strict %v:\n got %s\nwant %s", strict, got[i], want[i])
			}
		}
	}
	undeclared := checked(t, root).UndeclaredKeys
	if len(undeclared) != 1 || undeclared[0].Key != "other" {
		t.Errorf("undeclared keys %+v, want `other` alone", undeclared)
	}
}
