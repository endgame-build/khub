package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// khubVocabularyWS scaffolds a build-hub workspace and puts its ontology back
// in khub's vocabulary, byte for byte what `khub init` wrote before the
// ontology moved to Ossie. extra is appended to the file.
func khubVocabularyWS(t *testing.T, extra string) (ws, original string) {
	t.Helper()
	ws = filepath.Join(t.TempDir(), "ws")
	mustInit(t, "build-hub", ws, InitOptions{})
	source := "../../parity/corpus/legacy-presets/build-hub/ontology.yaml"
	doc, err := schema.ParseDoc(source, readFile(t, source))
	if err != nil {
		t.Fatal(err)
	}
	ontology, _ := doc.Get("ontology")
	authored := omap.New()
	authored.Set("ontology", ontology)
	body, err := canon.DumpWide(authored)
	if err != nil {
		t.Fatal(err)
	}
	original = "# khub-preset: build-hub@0.8.0\n" + body + extra
	writeFile(t, filepath.Join(ws, ".khub", "ontology.yaml"), original)
	return ws, original
}

func schemaOf(t *testing.T, ws string) string {
	t.Helper()
	resolved, err := introspect.LoadSchemaAnyVocabulary(ws)
	if err != nil {
		t.Fatal(err)
	}
	text, err := canon.EncodeCLI(introspect.SchemaView(resolved, omap.New()))
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// TestUpgradeConvertsAKhubVocabularyOntology holds the migration of a
// workspace whose schema is the shipped one. Its ontology becomes Ossie, the
// schema is the same, and a second run does nothing. Nothing in the file was
// the workspace's own, so it leaves no .bak, and a .bak an earlier upgrade
// left is still there.
func TestUpgradeConvertsAKhubVocabularyOntology(t *testing.T) {
	ws, _ := khubVocabularyWS(t, "")
	before := schemaOf(t, ws)
	earlier := filepath.Join(ws, ".khub", "ontology.yaml.bak")
	writeFile(t, earlier, "edits an earlier upgrade set aside\n")

	res := mustUpgrade(t, ws, UpgradeOptions{})
	want := []ConfigChange{{Name: ".khub/ontology.yaml", Action: ActionConverted}}
	if len(res.Config) != 1 || res.Config[0] != want[0] {
		t.Fatalf("config = %+v, want %+v", res.Config, want)
	}
	if got := readFile(t, earlier); got != "edits an earlier upgrade set aside\n" {
		t.Errorf("the upgrade overwrote an earlier .bak with %.60q", got)
	}
	converted := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml"))
	if !strings.HasPrefix(converted, "# khub-preset: build-hub@0.8.0\nversion: 0.3.0.dev0\nname: build-hub\nontology:\n") {
		t.Errorf("the ontology is not an Ossie document:\n%.200s", converted)
	}
	if after := schemaOf(t, ws); after != before {
		t.Error("the conversion changed the schema")
	}
	if len(res.RemovedTypes) != 0 {
		t.Errorf("removed_types = %v", res.RemovedTypes)
	}

	again := mustUpgrade(t, ws, UpgradeOptions{})
	if len(again.Config) != 0 {
		t.Errorf("a second upgrade reports %+v", again.Config)
	}
	if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml")); got != converted {
		t.Error("a second upgrade moved the ontology")
	}
}

// TestUpgradeNoSchemaConvertsAndKeepsTheWorkspaceTypes holds the path for a
// hand-written ontology. `--no-schema` keeps the workspace's own types and
// still moves the file to Ossie.
func TestUpgradeNoSchemaConvertsAndKeepsTheWorkspaceTypes(t *testing.T) {
	ws, original := khubVocabularyWS(t,
		"    memo:\n      when: a note worth keeping is written\n      attributes:\n        mood:\n          enum:\n          - calm\n          - loud\n          required: true\n      relations:\n        about:\n          to:\n          - adr\n          - component\n")
	storage := filepath.Join(ws, ".khub", "storage.yaml")
	writeFile(t, storage, readFile(t, storage)+"  memo: { layout: file, path: memos }\n")
	before := schemaOf(t, ws)
	if !strings.Contains(before, `"name": "memo"`) {
		t.Fatal("the workspace's own type did not resolve before the upgrade")
	}

	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	if len(res.Config) != 1 || res.Config[0].Action != "converted" || res.Config[0].Backup != ".khub/ontology.yaml.bak" {
		t.Fatalf("config = %+v", res.Config)
	}
	if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml.bak")); got != original {
		t.Error("the .bak is not the original file")
	}
	if after := schemaOf(t, ws); after != before {
		t.Error("the conversion changed the schema")
	}
	if !strings.Contains(readFile(t, filepath.Join(ws, ".khub", "ontology.yaml")), "- concept: memo\n") {
		t.Error("the workspace's own type is gone")
	}
	if len(res.SchemaDrift) != 0 {
		t.Errorf("schema_drift = %v", res.SchemaDrift)
	}
	if again := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true}); len(again.Config) != 0 {
		t.Errorf("a second upgrade reports %+v", again.Config)
	}
}

// TestUpgradeReplacesAnEditedKhubVocabularyOntology holds the default mode
// over a schema that is no longer the shipped one. The shipped ontology
// lands, as it always did, and the report says replaced.
func TestUpgradeReplacesAnEditedKhubVocabularyOntology(t *testing.T) {
	ws, original := khubVocabularyWS(t, "    memo: {}\n")
	res := mustUpgrade(t, ws, UpgradeOptions{})
	if len(res.Config) != 1 || res.Config[0].Action != "replaced" || res.Config[0].Backup != ".khub/ontology.yaml.bak" {
		t.Fatalf("config = %+v", res.Config)
	}
	if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml.bak")); got != original {
		t.Error("the .bak is not the original file")
	}
	if len(res.RemovedTypes) != 1 || res.RemovedTypes[0] != "memo" {
		t.Errorf("removed_types = %v, want [memo]", res.RemovedTypes)
	}
}

// TestUpgradeNoSchemaRefusesWhatHasNoOssieForm holds a schema the conversion
// cannot write staying as it was, with the reason.
func TestUpgradeNoSchemaRefusesWhatHasNoOssieForm(t *testing.T) {
	ws, original := khubVocabularyWS(t, "    String: {}\n")
	_, err := Upgrade(ws, UpgradeOptions{NoSchema: true})
	if le := located(t, err); le.Code != "invalid_schema" || !strings.Contains(le.Message, "built-in Ossie concept") {
		t.Errorf("got %s %q", le.Code, le.Message)
	}
	if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml")); got != original {
		t.Error("a refused upgrade moved the ontology")
	}
	if baks := bakFiles(t, ws); len(baks) != 0 {
		t.Errorf("a refused upgrade left %v", baks)
	}
}

// TestUpgradeRefusesAnOntologyOfAnotherOssieVersion holds an ontology written
// by a khub that reads another Ossie version. Upgrade replaces a schema that
// does not resolve, and this one it must leave alone.
func TestUpgradeRefusesAnOntologyOfAnotherOssieVersion(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "build-hub", ws, InitOptions{})
	ontology := filepath.Join(ws, ".khub", "ontology.yaml")
	newer := strings.Replace(readFile(t, ontology), "version: 0.3.0.dev0\n", "version: 9.0.0\n", 1)
	writeFile(t, ontology, newer)
	for _, opt := range []UpgradeOptions{{}, {NoSchema: true}, {DryRun: true}} {
		_, err := Upgrade(ws, opt)
		if le := located(t, err); le.Code != "schema_version_unsupported" {
			t.Errorf("%+v: got %s %q", opt, le.Code, le.Message)
		}
	}
	if got := readFile(t, ontology); got != newer {
		t.Error("a refused upgrade moved the ontology")
	}
	if _, err := os.Stat(ontology + ".bak"); err == nil {
		t.Error("a refused upgrade left a .bak")
	}
}

// TestUpgradeNoSchemaRefusesTypesOutsideTheOntologyFile holds the two shapes
// an Ossie ontology leaves no room for. Each is refused by name, before the
// conversion, with nothing written.
func TestUpgradeNoSchemaRefusesTypesOutsideTheOntologyFile(t *testing.T) {
	cases := []struct{ name, file, add, want string }{
		{"a policy block inside ontology.yaml", "ontology.yaml", "policy:\n  prd: { orphan: true }\n",
			"holds no policy block; move it to policy.yaml"},
		{"an ontology block inside policy.yaml", "policy.yaml", "ontology:\n  entities:\n    memo: {}\n",
			"Invalid schema at .khub/policy.yaml: an `ontology:` block here cannot stay beside an Ossie ontology"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ws, _ := khubVocabularyWS(t, "")
			path := filepath.Join(ws, ".khub", tc.file)
			writeFile(t, path, readFile(t, path)+tc.add)
			ontology := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml"))
			_, err := Upgrade(ws, UpgradeOptions{NoSchema: true})
			if le := located(t, err); le.Code != "invalid_schema" || !strings.Contains(le.Message, tc.want) {
				t.Errorf("got %s %q, want invalid_schema containing %q", le.Code, le.Message, tc.want)
			}
			if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml")); got != ontology {
				t.Error("a refused upgrade moved the ontology")
			}
			if baks := bakFiles(t, ws); len(baks) != 0 {
				t.Errorf("a refused upgrade left %v", baks)
			}
		})
	}
}

// TestOssiePresetKeepsWhatIsNotItsVersion holds a preset's own version leaving
// the workspace copy, and every other annotation staying.
func TestOssiePresetKeepsWhatIsNotItsVersion(t *testing.T) {
	doc, err := schema.ParseDoc("p", `version: 0.3.0.dev0
name: p
ontology:
  - { concept: note, type: EntityType }
annotations:
  other: { keep: me }
  khub: { version: 4.5.6 }
`)
	if err != nil {
		t.Fatal(err)
	}
	out, version := ossiePreset(doc)
	text, err := canon.DumpWide(out)
	if err != nil {
		t.Fatal(err)
	}
	if version != "4.5.6" || strings.Contains(text, "4.5.6") || strings.Contains(text, "khub") {
		t.Errorf("version = %q, and the workspace copy still names it:\n%s", version, text)
	}
	if !strings.Contains(text, "annotations:\n  other:\n    keep: me\n") {
		t.Errorf("another tool's annotation was dropped:\n%s", text)
	}
}

// TestUpgradeNoSchemaConvertsWithoutThePreset holds a workspace whose preset
// source is not on this machine, as after a clone elsewhere. `--no-schema`
// keeps the workspace's own schema, so it converts without the preset and
// says the drift report is empty for that reason. A plain upgrade needs the
// preset and still refuses.
func TestUpgradeNoSchemaConvertsWithoutThePreset(t *testing.T) {
	src := presetSource(t)
	ws := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", ws, InitOptions{PresetSource: src})
	ontology := filepath.Join(ws, ".khub", "ontology.yaml")
	writeFile(t, ontology, "# khub-preset: note@9.9.9\nontology:\n  entities:\n    note:\n      attributes:\n        title:\n          required: true\n")
	before := schemaOf(t, ws)
	if err := os.RemoveAll(src); err != nil {
		t.Fatal(err)
	}

	if _, err := Upgrade(ws, UpgradeOptions{}); located(t, err).Code != "unknown_preset" {
		t.Errorf("a plain upgrade without its preset: %v", err)
	}
	res := mustUpgrade(t, ws, UpgradeOptions{NoSchema: true})
	if len(res.Config) != 1 || res.Config[0].Action != ActionConverted {
		t.Fatalf("config = %+v", res.Config)
	}
	if res.PresetMissing == "" || len(res.SchemaDrift) != 0 {
		t.Errorf("preset missing = %q, drift = %v", res.PresetMissing, res.SchemaDrift)
	}
	if after := schemaOf(t, ws); after != before {
		t.Error("the conversion changed the schema")
	}
	if !strings.HasPrefix(readFile(t, ontology), "# khub-preset: note@9.9.9\nversion: 0.3.0.dev0\n") {
		t.Errorf("the ontology is not an Ossie document:\n%.160s", readFile(t, ontology))
	}
}

// A workspace in khub's own vocabulary that lost its config.yaml is repaired
// by `init --force`, which recreates the file the upgrade needs, and then
// upgrades. Every other command refuses it, so init is the one way back.
func TestInitForceRepairsAKhubVocabularyWorkspace(t *testing.T) {
	ws, original := khubVocabularyWS(t, "")
	config := filepath.Join(ws, ".khub", "config.yaml")
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	mustInit(t, "build-hub", ws, InitOptions{Force: true})
	if _, err := os.Stat(config); err != nil {
		t.Fatalf("init --force did not recreate config.yaml: %v", err)
	}
	if got := readFile(t, filepath.Join(ws, ".khub", "ontology.yaml")); got != original {
		t.Fatal("init --force rewrote the ontology")
	}
	res := mustUpgrade(t, ws, UpgradeOptions{})
	if len(res.Config) == 0 || res.Config[0].Name != ".khub/ontology.yaml" || res.Config[0].Action != ActionConverted {
		t.Fatalf("config = %+v, want the ontology converted", res.Config)
	}
}
