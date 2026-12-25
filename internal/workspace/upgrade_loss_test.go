package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// The preset the loss tests start from: a file type with a field and a relation
// the next release may drop, a folder type, and a collection.
const lossOntology = `
version: "1.0.0"
ontology:
  entities:
    note:
      attributes:
        label: { type: text }
        kept: { type: text }
      relations:
        cites: { to: any, many: true }
    dossier:
      attributes:
        label: { type: text }
    vendor:
      attributes:
        label: { type: text }
`

const lossStorage = `
storage:
  note: { layout: file, path: notes }
  dossier: { layout: folder, path: dossiers }
  vendor: { layout: collection, format: yaml, path: vendors.yaml }
`

// lossWorkspace scaffolds the preset above with two entities of each type and
// returns the workspace and the preset source.
func lossWorkspace(t *testing.T) (root, src string) {
	t.Helper()
	src = filepath.Join(t.TempDir(), "presets")
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), lossOntology)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), lossStorage)
	root = filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\nlabel: red\ncites: [b]\nx-mine: 1\nextra: free\n---\n")
	writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\nlabel: null\nkept: yes it is\n---\n")
	writeFile(t, filepath.Join(root, "dossiers", "c", "_index.md"), "---\ntype: dossier\nlabel: blue\n---\n")
	writeFile(t, filepath.Join(root, "vendors.yaml"), "neon:\n  label: db\nacme:\n  title: Acme\n")
	return root, src
}

// releasePreset replaces the preset's ontology and storage.
func releasePreset(t *testing.T, src, ontology, storage string) {
	t.Helper()
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), ontology)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), storage)
}

func refusedLoss(t *testing.T, root string, opt UpgradeOptions) []errs.Loss {
	t.Helper()
	_, err := Upgrade(root, opt)
	l := located(t, err)
	if l.Code != "upgrade_data_loss" {
		t.Fatalf("code = %s: %s", l.Code, l.Message)
	}
	return l.Losses
}

func TestUpgradeRefusesToHideDroppedFieldsAndRelations(t *testing.T) {
	root, src := lossWorkspace(t)
	next := strings.NewReplacer("        label: { type: text }\n        kept", "        kept",
		"      relations:\n        cites: { to: any, many: true }\n", "",
		"    dossier:\n      attributes:\n        label: { type: text }\n", "    dossier: {}\n",
		"    vendor:\n      attributes:\n        label: { type: text }\n", "    vendor: {}\n",
		"1.0.0", "2.0.0").Replace(lossOntology)
	releasePreset(t, src, next, lossStorage)
	before := upgradeTree(t, root)

	want := []errs.Loss{
		{Kind: "field", Type: "note", Name: "label", Entities: 1}, // a null label holds nothing
		{Kind: "relation", Type: "note", Name: "cites", Entities: 1},
		{Kind: "field", Type: "dossier", Name: "label", Entities: 1},
		{Kind: "field", Type: "vendor", Name: "label", Entities: 1},
	}
	for _, opt := range []UpgradeOptions{
		{DryRun: true}, {},
		// Every loss needs its own name, and one that names nothing is inert.
		{AcceptLoss: []string{"note.label", "note", "cites", "vendor.label"}},
	} {
		if got := refusedLoss(t, root, opt); !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v: losses = %+v", opt, got)
		}
	}
	_, err := Upgrade(root, UpgradeOptions{DryRun: true})
	l := located(t, err)
	for _, part := range []string{"field note.label (1 entity)", "relation note.cites (1 entity)",
		"--no-schema", "--accept-loss note.label --accept-loss note.cites --accept-loss dossier.label --accept-loss vendor.label"} {
		if !strings.Contains(l.Message, part) {
			t.Errorf("message lacks %q: %s", part, l.Message)
		}
	}
	names := []string{"note.label", "note.cites", "dossier.label", "vendor.label"}
	if !reflect.DeepEqual(l.Expected, names) {
		t.Errorf("expected = %v", l.Expected)
	}
	after := upgradeTree(t, root)
	for _, tree := range []map[string]string{before, after} {
		for name := range tree {
			if strings.HasPrefix(filepath.ToSlash(name), ".khub/generated") {
				delete(tree, name) // the lock file
			}
		}
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatal("a refused upgrade changed the workspace")
	}

	result := mustUpgrade(t, root, UpgradeOptions{AcceptLoss: names})
	if !reflect.DeepEqual(result.Losses, want) {
		t.Fatalf("accepted losses = %+v", result.Losses)
	}
	if got := readFile(t, filepath.Join(root, "notes", "a.md")); !strings.Contains(got, "label: red") {
		t.Fatalf("the accepted loss touched the file: %s", got)
	}
}

func TestUpgradeRefusesToHideARemovedType(t *testing.T) {
	root, src := lossWorkspace(t)
	writeFile(t, filepath.Join(root, "notes", "stray.md"), "---\ntype: other\n---\n")
	releasePreset(t, src, "version: '2.0.0'\nontology:\n  entities:\n    memo: {}\n", "storage:\n  memo: { layout: file, path: memos }\n")
	want := []errs.Loss{
		{Kind: "type", Type: "note", Entities: 2},
		{Kind: "type", Type: "dossier", Entities: 1},
		{Kind: "type", Type: "vendor", Entities: 2},
	}
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("losses = %+v", got)
	}
	result := mustUpgrade(t, root, UpgradeOptions{AcceptLoss: []string{"note", "dossier", "vendor"}})
	if !reflect.DeepEqual(result.RemovedTypes, []string{"note", "dossier", "vendor"}) {
		t.Fatalf("removed types = %v", result.RemovedTypes)
	}
}

// A hand edit of the ontology is undone at the same preset version too.
func TestUpgradeRefusesToUndoAHandEditThatHoldsData(t *testing.T) {
	root, _ := lossWorkspace(t)
	ontology := filepath.Join(root, ".khub", "ontology.yaml")
	text := readFile(t, ontology)
	writeFile(t, ontology, strings.Replace(text, "name: kept", "name: tagline", 1))
	writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\ntagline: mine\n---\n")
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, []errs.Loss{{Kind: "field", Type: "note", Name: "tagline", Entities: 1}}) {
		t.Fatalf("losses = %+v", got)
	}
	if result := mustUpgrade(t, root, UpgradeOptions{NoSchema: true}); len(result.Losses) != 0 || len(result.SchemaChanges) != 0 {
		t.Fatalf("--no-schema keeps the edit: %+v %+v", result.Losses, result.SchemaChanges)
	}
}

func TestUpgradeNamesTheUnusedEditsItRemoves(t *testing.T) {
	root, src := lossWorkspace(t)
	next := strings.NewReplacer("        label: { type: text }\n        kept", "        kept",
		"cites: { to: any, many: true }", "cites: { to: any }", "1.0.0", "2.0.0").Replace(lossOntology)
	releasePreset(t, src, next, lossStorage)
	if err := os.Remove(filepath.Join(root, "notes", "a.md")); err != nil {
		t.Fatal(err)
	}
	result := mustUpgrade(t, root, UpgradeOptions{})
	var got []string
	for _, c := range result.SchemaChanges {
		got = append(got, c.Op+" "+strings.Join(c.Path, "."))
	}
	if want := []string{"removed types.note.attributes.label", "changed types.note.relations.cites.many"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("schema changes = %v", got)
	}
	if len(result.Losses) != 0 {
		t.Fatalf("losses = %+v", result.Losses)
	}
}

// The entity migrations convert their keys, so a type's own `sources` and
// `draft` are not lost with their declarations.
func TestUpgradeDoesNotCountMigratedKeysAsLost(t *testing.T) {
	src := filepath.Join(t.TempDir(), "presets")
	own := "version: '1.0.0'\nontology:\n  entities:\n    note:\n      attributes:\n        draft: { type: bool }\n        sources: { type: list, items: { type: text } }\n"
	releasePreset(t, src, own, notePresetStorage)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\ndraft: true\nsources: [b]\n---\n")
	writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\n---\n")
	releasePreset(t, src, "version: '2.0.0'\nontology:\n  entities:\n    note: {}\n", notePresetStorage)
	result := mustUpgrade(t, root, UpgradeOptions{})
	if len(result.Migrated) != 1 {
		t.Fatalf("migrated = %+v", result.Migrated)
	}
}

// --unlock lifts the lock and says nothing about the data behind it.
func TestUnlockDoesNotAcceptTheLoss(t *testing.T) {
	root, src := lossWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy:\n  vendor: { locked: true }\n")
	next := strings.Replace(lossOntology, "    vendor:\n      attributes:\n        label: { type: text }\n", "", 1)
	releasePreset(t, src, next, strings.Replace(lossStorage, "  vendor: { layout: collection, format: yaml, path: vendors.yaml }\n", "", 1))
	_, err := Upgrade(root, UpgradeOptions{AcceptLoss: []string{"vendor"}})
	if l := located(t, err); l.Code != "locked_removed" {
		t.Fatalf("accepting the loss lifted the lock: %s", l.Code)
	}
	refusedLoss(t, root, UpgradeOptions{Unlock: []string{"vendor"}})
	mustUpgrade(t, root, UpgradeOptions{Unlock: []string{"vendor"}, AcceptLoss: []string{"vendor"}})
}

// A schema that redeclares `status` does not resolve since OKF 0.3, and every
// workspace of khub 0.27 to 0.30 on build-hub has one. Its other types are
// still compared.
func TestUpgradeComparesASchemaWithItsOwnStatus(t *testing.T) {
	root, _ := lossWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "ontology.yaml"), `ontology:
  entities:
    note:
      attributes:
        label: { type: text }
        status: { enum: [proposed, accepted] }
    ritual: {}
`)
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), "storage:\n  note: { layout: file, path: notes }\n")
	writeFile(t, filepath.Join(root, "ritual", "r.md"), "---\ntype: ritual\n---\n")
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, []errs.Loss{{Kind: "type", Type: "ritual", Entities: 1}}) {
		t.Fatalf("losses = %+v", got)
	}
}

// A schema that does not resolve has nothing khub reads today, so the upgrade
// repairs it and says it could not compare.
func TestUpgradeSaysWhenItCouldNotCompare(t *testing.T) {
	root, src := lossWorkspace(t)
	// A policy that does not resolve hides no field, so the rest is compared.
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy:\n  note: { retired_flag: true }\n")
	releasePreset(t, src, strings.Replace(lossOntology, "        kept: { type: text }\n", "", 1), lossStorage)
	// An ignored file is no entity here either.
	writeFile(t, filepath.Join(root, ".khub", "ignore"), "notes/skipped.md\n")
	writeFile(t, filepath.Join(root, "notes", "skipped.md"), "---\ntype: note\nkept: here\n---\n")
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, []errs.Loss{{Kind: "field", Type: "note", Name: "kept", Entities: 1}}) {
		t.Fatalf("losses = %+v", got)
	}
	writeFile(t, filepath.Join(root, ".khub", "ontology.yaml"), "ontology: [broken\n")
	result := mustUpgrade(t, root, UpgradeOptions{})
	if !strings.Contains(result.NotCompared, "ontology.yaml") {
		t.Fatalf("not compared = %q", result.NotCompared)
	}
}

// policy.yaml may hold the storage block too. An invalid policy beside it does
// not hide where the entities are.
func TestUpgradeFindsStorageBesideAnInvalidPolicy(t *testing.T) {
	root, src := lossWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), "{}\n")
	policy := "policy:\n  note: { retired_flag: true }\nstorage:\n  note: { layout: file, path: elsewhere }\n"
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), policy)
	writeFile(t, filepath.Join(root, "elsewhere", "far.md"), "---\ntype: note\nkept: here\n---\n")
	releasePreset(t, src, strings.Replace(lossOntology, "        kept: { type: text }\n", "", 1), lossStorage)
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, []errs.Loss{{Kind: "field", Type: "note", Name: "kept", Entities: 1}}) {
		t.Fatalf("losses = %+v", got)
	}
	// Text that does not parse may hold the storage block, so nothing is guessed.
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: [broken\n"+policy)
	if result := mustUpgrade(t, root, UpgradeOptions{DryRun: true}); result.NotCompared == "" {
		t.Fatal("compared without knowing where the entities are")
	}
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: [broken\n")
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), lossStorage)
	if got := refusedLoss(t, root, UpgradeOptions{}); len(got) != 1 || got[0].ID() != "note.kept" {
		t.Fatalf("losses = %+v", got)
	}
}

// A key inside an object field is lost with its declaration. An object that
// declares no keys takes any, so nothing is lost to it.
func TestUpgradeCountsKeysInsideObjects(t *testing.T) {
	const ontology = "version: '%s'\nontology:\n  entities:\n    note:\n      attributes:\n" +
		"        addr: { type: object%s }\n" +
		"        steps: { type: list, items: { type: object, fields: { %s } } }\n        x-team: { type: text }\n"
	src := filepath.Join(t.TempDir(), "presets")
	releasePreset(t, src, fmt.Sprintf(ontology, "1.0.0", ", fields: { street: { type: text } }", "do: { type: text }, by: { type: text }"), notePresetStorage)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\naddr: { street: High }\nsteps:\n  - do: x\n  - do: y\n    by: me\nx-team: core\n---\n")
	next := fmt.Sprintf(ontology, "2.0.0", "", "do: { type: text }")
	releasePreset(t, src, strings.Replace(next, "        x-team: { type: text }\n", "", 1), notePresetStorage)
	want := []errs.Loss{{Kind: "field", Type: "note", Name: "steps.by", Entities: 1}, {Kind: "field", Type: "note", Name: "x-team", Entities: 1}}
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("losses = %+v", got)
	}
}
