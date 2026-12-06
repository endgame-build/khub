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
