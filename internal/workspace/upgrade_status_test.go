package workspace

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/schema"
)

// statusWS is a build-hub workspace in khub's vocabulary whose api declares
// the given attributes, as an older preset's did.
func statusWS(t *testing.T, attrs map[string]string) string {
	t.Helper()
	ws, original := khubVocabularyWS(t, "")
	doc, err := schema.ParseDoc("ontology.yaml", original)
	if err != nil {
		t.Fatal(err)
	}
	api, _ := mapAt(doc, "ontology", "entities", "api", "attributes")
	for _, name := range []string{"status", "state"} {
		if decl, ok := attrs[name]; ok {
			v, err := canon.LoadDocMode(decl, canon.Mode12)
			if err != nil {
				t.Fatal(err)
			}
			api.Set(name, v)
		}
	}
	body, err := canon.DumpWide(doc)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(ws, ".khub", "ontology.yaml"), "# khub-preset: build-hub@0.7.0\n"+body)
	writeFile(t, filepath.Join(ws, "knowledge", "apis", "api-q.md"),
		"---\ntype: api\ntitle: Q\ncreated: 2026-01-15\nkind: rest\nprovider: cmp-x\nstatus: proposed\n---\n")
	return ws
}

// A type's own status is renamed to state under --no-schema, the original is
// kept as the .bak, the value moves to state, and a second run does nothing.
func TestUpgradeRenamesATypesOwnStatus(t *testing.T) {
	ws := statusWS(t, map[string]string{"status": "{enum: [proposed, active, deprecated]}"})
	var refused *errs.Located
	if _, err := introspect.LoadSchema(ws); !errors.As(err, &refused) || refused.Code != "schema_needs_upgrade" {
		t.Fatalf("a raw read should refuse as schema_needs_upgrade, got %v", err)
	}
	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	want := []ConfigChange{
		{Name: ".khub/ontology.yaml", Action: ActionRenamed, Backup: ".khub/ontology.yaml.bak", Types: []string{"api"}},
		{Name: ".khub/ontology.yaml", Action: ActionConverted},
	}
	if !reflect.DeepEqual(res.Config, want) {
		t.Fatalf("config = %+v", res.Config)
	}
	if bak := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml.bak")); !strings.Contains(bak, "      status:") {
		t.Errorf("the .bak should hold the original:\n%.300s", bak)
	}
	if got := readFile(t, filepath.Join(ws, "knowledge", "apis", "api-q.md")); !strings.Contains(got, "state: proposed\n") {
		t.Errorf("the value should move to state:\n%s", got)
	}
	resolved, err := introspect.LoadSchema(ws)
	if err != nil {
		t.Fatal(err)
	}
	api, _ := resolved.Types.Get("api")
	if state, ok := api.Attributes.Get(StatusRename); !ok || !reflect.DeepEqual(state.Enum, []string{"proposed", "active", "deprecated"}) {
		t.Errorf("state = %+v", state)
	}
	if again := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true}); len(again.Config) != 0 || len(again.Migrated) != 0 {
		t.Errorf("a second run changed %+v %+v", again.Config, again.Migrated)
	}
}

// A type that already declares state is refused: the name is the author's call.
func TestUpgradeRefusesARenameOntoState(t *testing.T) {
	ws := statusWS(t, map[string]string{
		"status": "{enum: [proposed, active]}",
		"state":  "{enum: [open, shut]}",
	})
	_, err := Upgrade(ws, UpgradeOptions{NoSchema: true})
	var l *errs.Located
	if !errors.As(err, &l) || l.Code != "schema_error" || !strings.Contains(l.Message, "already declares state") {
		t.Fatalf("want the state collision refused, got %v", err)
	}
}

// A narrowed status is OKF's own and stays as declared.
func TestUpgradeLeavesANarrowedStatus(t *testing.T) {
	ws := statusWS(t, map[string]string{"status": "{enum: [stable, deprecated]}"})
	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	for _, c := range res.Config {
		if c.Action == ActionRenamed {
			t.Fatalf("a narrowed status was renamed: %+v", res.Config)
		}
	}
	resolved, err := introspect.LoadSchema(ws)
	if err != nil {
		t.Fatal(err)
	}
	api, _ := resolved.Types.Get("api")
	if st, _ := api.Attributes.Get("status"); !reflect.DeepEqual(st.Enum, []string{"stable", "deprecated"}) {
		t.Errorf("status = %+v", st)
	}
	if _, has := api.Attributes.Get(StatusRename); has {
		t.Error("a narrowed status gained state")
	}
}

// ossieStatusWS is a build-hub workspace whose Ossie use-case declares its own
// status: a quoted presence rule, a commented flow-mapping relationship, a
// value type on one line past eighty columns, storage that files and prefixes
// by status, and a lens `when` on one of its values beside one on a lifecycle
// value.
func ossieStatusWS(t *testing.T) string {
	t.Helper()
	ws := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "build-hub", ws, InitOptions{})
	replace := func(rel, old, new string) {
		t.Helper()
		p := filepath.Join(ws, filepath.FromSlash(rel))
		text := readFile(t, p)
		if strings.Count(text, old) != 1 {
			t.Fatalf("%s: %q appears %d times", rel, old, strings.Count(text, old))
		}
		writeFile(t, p, strings.Replace(text, old, new, 1))
	}
	replace(".khub/ontology.yaml", "\nontology:\n", "\nontology:\n"+
		`- { concept: UseCaseStatus, type: ValueType, extends: [String], requires: ["UseCaseStatus IN ('proposed', 'accepted', 'rejected', 'superseded-by-another-decision')"] }`+"\n")
	replace(".khub/ontology.yaml", "  - '\"use-case\".trigger'\n  relationships:\n",
		"  - '\"use-case\".trigger'\n  - '\"use-case\".status'\n  relationships:\n"+
			"  # the team's own lifecycle, kept by hand\n"+
			"  - { name: status, roles: [{ concept: UseCaseStatus }], multiplicity: ManyToOne, verbalizes: ['{use-case} is in {UseCaseStatus} status.'] }\n")
	replace(".khub/storage.yaml", "    path: knowledge/use-cases\n    id_prefix: uc\n",
		"    path: knowledge/use-cases/{status}\n    id_prefix: { by: status, map: { proposed: pr, accepted: ac, rejected: rj, superseded-by-another-decision: sp } }\n")
	replace(".khub/templates/use-case.yaml", "  section: Main flow\n", "  section: Main flow\n  when: {status: accepted}\n")
	return ws
}

// The Ossie rename edits only the tokens it renames: the quoted subject keeps
// its quoting, so state stays required; the comment, the flow mapping and the
// long line survive; storage and the lens `when` follow the rename.
func TestUpgradeRenamesStatusInPlaceInOssie(t *testing.T) {
	ws := ossieStatusWS(t)
	before := map[string]string{}
	for _, rel := range []string{"ontology.yaml", "storage.yaml", "templates/use-case.yaml"} {
		before[rel] = readFile(t, filepath.Join(ws, ".khub", filepath.FromSlash(rel)))
	}
	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	var renamed []string
	for _, c := range res.Config {
		if c.Action == ActionRenamed {
			renamed = append(renamed, c.Name)
			if !reflect.DeepEqual(c.Types, []string{"use-case"}) || c.Backup != c.Name+".bak" {
				t.Errorf("record %+v", c)
			}
		}
	}
	if want := []string{".khub/ontology.yaml", ".khub/storage.yaml", ".khub/templates/use-case.yaml"}; !reflect.DeepEqual(renamed, want) {
		t.Fatalf("renamed %v, want %v", renamed, want)
	}
	for rel, want := range map[string]map[string]string{
		"ontology.yaml": {
			`  - '"use-case".status'`: `  - '"use-case".state'`,
			"  - { name: status, roles: [{ concept: UseCaseStatus }], multiplicity: ManyToOne, verbalizes: ['{use-case} is in {UseCaseStatus} status.'] }": "  - { name: state, roles: [{ concept: UseCaseStatus }], multiplicity: ManyToOne, verbalizes: ['{use-case} is in {UseCaseStatus} state.'] }",
		},
		"storage.yaml": {
			"    path: knowledge/use-cases/{status}": "    path: knowledge/use-cases/{state}",
			"    id_prefix: { by: status, map: { proposed: pr, accepted: ac, rejected: rj, superseded-by-another-decision: sp } }": "    id_prefix: { by: state, map: { proposed: pr, accepted: ac, rejected: rj, superseded-by-another-decision: sp } }",
		},
		"templates/use-case.yaml": {"  when: {status: accepted}": "  when: {state: accepted}"},
	} {
		got := readFile(t, filepath.Join(ws, ".khub", filepath.FromSlash(rel)))
		old, next := strings.Split(before[rel], "\n"), strings.Split(got, "\n")
		if len(old) != len(next) {
			t.Fatalf("%s: line count %d -> %d", rel, len(old), len(next))
		}
		for i := range old {
			if old[i] != next[i] && want[old[i]] != next[i] {
				t.Errorf("%s:%d changed\n  was %q\n  now %q", rel, i+1, old[i], next[i])
			}
			if w, ok := want[old[i]]; ok && next[i] != w {
				t.Errorf("%s:%d not renamed: %q", rel, i+1, next[i])
			}
		}
	}
	resolved, err := introspect.LoadSchema(ws)
	if err != nil {
		t.Fatal(err)
	}
	uc, _ := resolved.Types.Get("use-case")
	if st, ok := uc.Attributes.Get(StatusRename); !ok || !st.Required {
		t.Errorf("state should be declared and required: %+v", st)
	}
}

// A lens `when` that mixes lifecycle values with the type's own cannot be
// read either way, so the rename refuses with the hand-rename fix.
func TestUpgradeRefusesAMixedLensWhen(t *testing.T) {
	ws := ossieStatusWS(t)
	p := filepath.Join(ws, ".khub", "templates", "use-case.yaml")
	writeFile(t, p, strings.Replace(readFile(t, p), "when: {status: accepted}", "when: {status: [accepted, stable]}", 1))
	_, err := Upgrade(ws, UpgradeOptions{NoSchema: true})
	var l *errs.Located
	if !errors.As(err, &l) || l.Code != "schema_error" || !strings.Contains(l.Message, "by hand") {
		t.Fatalf("want the hand-rename refusal, got %v", err)
	}
}

// The rename edits a presence rule's member, never the subject: a concept
// named `status-page` keeps its name, and a member spelled `Status` renames.
// An anchored concept renames, and a verbalization naming `status-code`
// stays, since that is another word.
func TestUpgradeRenamesTheRuleMemberOnly(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "build-hub", ws, InitOptions{})
	p := filepath.Join(ws, ".khub", "ontology.yaml")
	text := readFile(t, p)
	for old, next := range map[string]string{
		"\nontology:\n": "\nontology:\n" +
			"- { concept: PageStatus, type: ValueType, extends: [String], requires: [\"PageStatus IN ('up', 'down')\"] }\n" +
			"- { concept: ApiStatus, type: ValueType, extends: [String], requires: [\"ApiStatus IN ('proposed', 'active')\"] }\n" +
			"- concept: status-page\n  type: EntityType\n  requires:\n  - '\"status-page\".Status'\n  relationships:\n" +
			"  - { name: status, roles: [{ concept: PageStatus }], multiplicity: ManyToOne, verbalizes: ['{status-page} reads {PageStatus}'] }\n",
		"\n- concept: api\n  type: EntityType\n  requires:\n": "\n- &api_concept\n  concept: api\n  type: EntityType\n  requires:\n  - api.Status\n",
	} {
		if strings.Count(text, old) != 1 {
			t.Fatalf("%q appears %d times", old, strings.Count(text, old))
		}
		text = strings.Replace(text, old, next, 1)
	}
	text = strings.Replace(text, "\n  relationships:\n  - name: title\n    roles:\n    - concept: String\n    multiplicity: ManyToOne\n    verbalizes:\n    - '{api}",
		"\n  relationships:\n  - { name: status, roles: [{ concept: ApiStatus }], multiplicity: ManyToOne, verbalizes: ['{api} returns a status-code {ApiStatus}'] }\n  - name: title\n    roles:\n    - concept: String\n    multiplicity: ManyToOne\n    verbalizes:\n    - '{api}", 1)
	writeFile(t, p, text)
	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	got := readFile(t, p)
	for _, want := range []string{
		`  - '"status-page".state'`,
		"  - api.state\n",
		"- &api_concept\n",
		"verbalizes: ['{api} returns a status-code {ApiStatus}']",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("want %q in the ontology", want)
		}
	}
	if !strings.Contains(got, "- { name: state, roles: [{ concept: ApiStatus }]") {
		t.Errorf("api's status was not renamed (%+v)", res.Config)
	}
	resolved, err := introspect.LoadSchema(ws)
	if err != nil {
		t.Fatal(err)
	}
	for _, tn := range []string{"status-page", "api"} {
		rt, _ := resolved.Types.Get(tn)
		if st, ok := rt.Attributes.Get(StatusRename); !ok || !st.Required {
			t.Errorf("%s: state should be declared and required: %+v", tn, st)
		}
	}
}
