package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/schema"
)

const renamePolicy = "policy:\n  note: { locked_relations: [cites] }\n"

// renamedRelease is lossOntology one release later: label is mark on every
// type, cites is refers_to, and one value of tone has another name.
var renamedRelease = strings.NewReplacer(
	"label: { type: text }", "mark: { type: text, renamed_from: [label] }",
	"kept: { type: text }", "kept: { type: text }\n        tone: { enum: [calm, loud], renamed_values: { quiet: calm } }",
	"cites: { to: any, many: true }", "refers_to: { to: any, many: true, renamed_from: [cites] }",
	"1.0.0", "2.0.0").Replace(lossOntology)

func renameWorkspace(t *testing.T) (root, src string) {
	t.Helper()
	src = filepath.Join(t.TempDir(), "presets")
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"),
		strings.Replace(lossOntology, "kept: { type: text }", "kept: { type: text }\n        tone: { enum: [quiet, loud] }", 1))
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), renamePolicy)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), lossStorage)
	root = filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\nlabel: red # why\ntone: quiet\ncites: [b]\n---\nBody.\n")
	writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\nkept: yes it is\n---\n")
	writeFile(t, filepath.Join(root, "dossiers", "c", "_index.md"), "---\ntype: dossier\nlabel: blue\n---\n")
	writeFile(t, filepath.Join(root, "vendors.yaml"), "neon:\n  label: db\nacme:\n  title: Acme\n")
	return root, src
}

// releaseRenames ships renamedRelease, with the lock on the new name.
func releaseRenames(t *testing.T, src string) {
	t.Helper()
	releasePreset(t, src, renamedRelease, lossStorage)
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  note: { locked_relations: [refers_to] }\n")
}

func TestUpgradeAppliesTheRenamesAPresetShips(t *testing.T) {
	root, src := renameWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "queries.yaml"), "red:\n  type: note\n  label: red\n")
	releaseRenames(t, src)
	before := upgradeTree(t, root)

	preview, err := Upgrade(root, UpgradeOptions{DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(upgradeTree(t, root), before) {
		t.Fatal("a dry run wrote")
	}
	result := mustUpgrade(t, root, UpgradeOptions{})
	if !reflect.DeepEqual(preview.Migrated, result.Migrated) || len(result.Migrated) != 3 || len(result.Losses) != 0 {
		t.Errorf("migrated %+v, losses %+v", result.Migrated, result.Losses)
	}
	if len(result.SavedQueries) != 1 || !result.SavedQueries[0].Rewritten {
		t.Errorf("saved queries %+v", result.SavedQueries)
	}
	for rel, want := range map[string]string{
		"notes/a.md":           "---\ntype: note\nmark: red # why\ntone: calm\nrefers_to: [b]\n---\nBody.\n",
		"notes/b.md":           "---\ntype: note\nkept: yes it is\n---\n",
		"dossiers/c/_index.md": "---\ntype: dossier\nmark: blue\n---\n",
		"vendors.yaml":         "neon:\n  mark: db\nacme:\n  title: Acme\n",
		".khub/queries.yaml":   "red:\n  type: note\n  mark: red\n",
	} {
		if got := readFile(t, filepath.Join(root, rel)); got != want {
			t.Errorf("%s:\n%s\nwant\n%s", rel, got, want)
		}
	}
	renamed := 0
	for _, c := range result.SchemaChanges {
		if c.Op == introspect.OpRenamed {
			renamed++
		}
	}
	if renamed != 5 {
		t.Errorf("%d renames among the schema changes, want 5: %+v", renamed, result.SchemaChanges)
	}

	settled := upgradeTree(t, root)
	if again := mustUpgrade(t, root, UpgradeOptions{}); len(again.Migrated) != 0 || !reflect.DeepEqual(upgradeTree(t, root), settled) {
		t.Errorf("a second upgrade changed something: %+v", again.Migrated)
	}
}

func TestUpgradeStopsOnARenameItCannotSettle(t *testing.T) {
	for name, tt := range map[string]struct{ file, code, field string }{
		"both names":       {"---\ntype: note\nlabel: red\nmark: blue\n---\n", migrate.CodeRenameConflict, "mark"},
		"retired draft":    {"---\ntype: note\nlabel: red\ndraft: true\nstatus: stable\n---\n", migrate.CodeRenameConflict, "draft"},
		"value not mapped": {"---\ntype: note\ntone: shrill\n---\n", migrate.CodeValueUnmapped, "tone"},
	} {
		t.Run(name, func(t *testing.T) {
			root, src := renameWorkspace(t)
			ontology := filepath.Join(root, ".khub", "ontology.yaml")
			own := readFile(t, ontology)
			allowing := strings.Replace(own, "'quiet', 'loud'", "'quiet', 'loud', 'shrill'", 1)
			if allowing == own {
				t.Fatalf("no enum to widen in\n%s", own)
			}
			writeFile(t, ontology, allowing)
			writeFile(t, filepath.Join(root, "notes", "z.md"), tt.file)
			releaseRenames(t, src)
			before := upgradeTree(t, root)
			for _, opt := range []UpgradeOptions{{DryRun: true}, {}} {
				_, err := Upgrade(root, opt)
				l := located(t, err)
				if l.Code != tt.code || len(l.Conflicts) != 1 || l.Conflicts[0].ID != "note/z" || l.Conflicts[0].Field != tt.field {
					t.Errorf("%s: %s %+v", l.Code, l.Message, l.Conflicts)
				}
			}
			if !reflect.DeepEqual(upgradeTree(t, root), before) {
				t.Error("a refused upgrade wrote")
			}
			mustUpgrade(t, root, UpgradeOptions{NoSchema: true})
		})
	}
}

func TestUpgradeNoSchemaAppliesTheWorkspacesOwnRenames(t *testing.T) {
	root, _ := renameWorkspace(t)
	path := filepath.Join(root, ".khub", "ontology.yaml")
	own := readFile(t, path)
	edited := strings.Replace(own, "name: kept,", "name: held, annotations: { khub: { renamed_from: [kept] } },", 1)
	if edited == own {
		edited = strings.Replace(own, "- name: kept\n", "- name: held\n    annotations: { khub: { renamed_from: [kept] } }\n", 1)
	}
	if edited == own {
		t.Fatalf("no `kept` to rename in\n%s", own)
	}
	if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	result := mustUpgrade(t, root, UpgradeOptions{NoSchema: true})
	if got := readFile(t, filepath.Join(root, "notes", "b.md")); got != "---\ntype: note\nheld: yes it is\n---\n" || len(result.Migrated) != 1 {
		t.Errorf("%+v\n%s", result.Migrated, got)
	}
}

// A template of the workspace's own names the former field, so it is rewritten
// before the upgrade reads it against the new schema.
func TestUpgradeRewritesTheWorkspacesOwnTemplate(t *testing.T) {
	root, src := renameWorkspace(t)
	rel := filepath.Join(root, ".khub", "templates", "note.yaml")
	writeFile(t, rel, "sections: []\nlenses:\n- { code: q, instruction: Quiet?, when: { tone: quiet } }\n- { code: l, instruction: Red?, when: { label: red } }\n")
	releaseRenames(t, src)
	result := mustUpgrade(t, root, UpgradeOptions{})
	want := "sections: []\nlenses:\n- { code: q, instruction: Quiet?, when: { tone: calm } }\n- { code: l, instruction: Red?, when: { mark: red } }\n"
	if got := readFile(t, rel); got != want || len(result.Templates) != 1 {
		t.Errorf("templates %+v\n%s", result.Templates, got)
	}
}

// A locked relation that becomes a field under a new name loses its edges, so
// the rename does not stand in for the unlock.
func TestUpgradeKeepsTheLockOfARelationRenamedToAField(t *testing.T) {
	root, src := renameWorkspace(t)
	releasePreset(t, src, strings.Replace(strings.Replace(lossOntology, "1.0.0", "2.0.0", 1),
		"kept: { type: text }", "kept: { type: text }\n        tone: { enum: [quiet, loud] }\n        source: { type: list, renamed_from: [cites] }", 1), lossStorage)
	ontology := filepath.Join(src, "note", "ontology.yaml")
	writeFile(t, ontology, strings.Replace(readFile(t, ontology), "cites: { to: any, many: true }", "about: { to: any }", 1))
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  note: {}\n")
	before := upgradeTree(t, root)

	_, err := Upgrade(root, UpgradeOptions{})
	if l := located(t, err); l.Code != "locked_removed" || !strings.Contains(l.Message, "note.cites") {
		t.Errorf("%s: %s", l.Code, l.Message)
	}
	if !reflect.DeepEqual(upgradeTree(t, root), before) {
		t.Error("a refused upgrade wrote")
	}
	mustUpgrade(t, root, UpgradeOptions{Unlock: []string{"note.cites"}})
}

// A value no schema allowed is not the upgrade's doing, so it stays as it is.
func TestUpgradeLeavesAValueThatWasInvalidBefore(t *testing.T) {
	root, src := renameWorkspace(t)
	writeFile(t, filepath.Join(root, "notes", "z.md"), "---\ntype: note\nlabel: red\ntone: quite\n---\n")
	releaseRenames(t, src)
	mustUpgrade(t, root, UpgradeOptions{})
	if got := readFile(t, filepath.Join(root, "notes", "z.md")); got != "---\ntype: note\nmark: red\ntone: quite\n---\n" {
		t.Errorf("got %q", got)
	}
}

// A conflict of a retired flag stops nothing when the entity needs no rename.
func TestUpgradePassesALegacyConflictWithNoRename(t *testing.T) {
	root, src := renameWorkspace(t)
	writeFile(t, filepath.Join(root, "notes", "z.md"), "---\ntype: note\ndraft: true\nstatus: stable\n---\n")
	releaseRenames(t, src)
	if result := mustUpgrade(t, root, UpgradeOptions{}); len(result.MigrationConflicts) != 1 {
		t.Errorf("conflicts %+v", result.MigrationConflicts)
	}
}

// Nobody edits the storage during an upgrade, so a path template the workspace
// keeps follows the field's new name. The files stay where they are.
func TestUpgradeRenamesThePlaceholderOfAKeptPath(t *testing.T) {
	storage := func(notes string) string { return strings.Replace(lossStorage, "path: notes ", "path: "+notes+" ", 1) }
	for name, tt := range map[string]struct{ own, shipped, want string }{
		"the preset's path":  {"'notes/{label}/{slug}.md'", "'notes/{mark}/{slug}.md'", "notes/{mark}/{slug}.md"},
		"a path of its own":  {"'notes/{label}/{slug}.md'", "docs", "notes/{mark}/{slug}.md"},
		"a list, a relation": {"['notes/{label}/{slug}.md', 'notes/{cites}/{label}/{slug}.md']", "docs", "notes/{refers_to}/{mark}/{slug}.md"},
	} {
		t.Run(name, func(t *testing.T) {
			root, src := renameWorkspace(t)
			writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), storage(tt.own))
			for _, stem := range []string{"a", "b"} {
				if err := os.Remove(filepath.Join(root, "notes", stem+".md")); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, filepath.Join(root, "notes", "red", "a.md"), "---\ntype: note\nlabel: red\n---\n")
			releasePreset(t, src, renamedRelease, storage(tt.shipped))
			writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  note: { locked_relations: [refers_to] }\n")

			result := mustUpgrade(t, root, UpgradeOptions{})
			if got := readFile(t, filepath.Join(root, ".khub", "storage.yaml")); !strings.Contains(got, tt.want) || strings.Contains(got, "{label}") {
				t.Errorf("storage:\n%s", got)
			}
			if got := readFile(t, filepath.Join(root, "notes", "red", "a.md")); got != "---\ntype: note\nmark: red\n---\n" {
				t.Errorf("notes/red/a.md:\n%s", got)
			}
			reported := false
			for _, c := range result.SchemaChanges {
				to, _ := c.To.(string)
				reported = reported || c.Op == introspect.OpRenamed && strings.Join(c.Path, ".") == "types.note.paths" && strings.Contains(to, tt.want)
			}
			if !reported {
				t.Errorf("no row names the new path: %+v", result.SchemaChanges)
			}
			if again := mustUpgrade(t, root, UpgradeOptions{}); len(again.SchemaChanges) != 0 {
				t.Errorf("a second upgrade reports %+v", again.SchemaChanges)
			}
		})
	}
}

// The values an enum no longer lists are the upgrade's to name, whether the
// field had an enum before or took anything.
func TestUpgradeListsTheValuesItDrops(t *testing.T) {
	root, src := renameWorkspace(t)
	next := strings.NewReplacer("tone: { enum: [quiet, loud] }", "tone: { enum: [loud] }", "kept: { type: text }", "kept: { enum: [no] }", "1.0.0", "2.0.0").
		Replace(readFile(t, filepath.Join(src, "note", "ontology.yaml")))
	releasePreset(t, src, next, lossStorage)
	want := []migrate.DroppedValue{{Type: "note", Field: "kept", Value: "yes it is", Entities: 1}, {Type: "note", Field: "tone", Value: "quiet", Entities: 1}}
	for _, opt := range []UpgradeOptions{{DryRun: true}, {}} {
		if got := mustUpgrade(t, root, opt).DroppedValues; !reflect.DeepEqual(got, want) {
			t.Errorf("got %+v", got)
		}
	}
	if again := mustUpgrade(t, root, UpgradeOptions{}); len(again.DroppedValues) != 0 {
		t.Errorf("a second upgrade lists %+v", again.DroppedValues)
	}
}

func TestUpgradeCountsTheValuesOfAnEarlierRename(t *testing.T) {
	root, src := renameWorkspace(t)
	releaseRenames(t, src)
	mustUpgrade(t, root, UpgradeOptions{})
	writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\ntone: shrill\n---\n")
	if got := mustUpgrade(t, root, UpgradeOptions{}).Unjudged; got.Entities != 1 || !reflect.DeepEqual(got.Fields, []string{"note.tone"}) {
		t.Errorf("got %+v", got)
	}
}

// Two placeholders that became one field would need two directories of one
// name, so the entities under two different ones would vanish.
func TestUpgradeStopsOnTwoPlaceholdersThatBecameOne(t *testing.T) {
	for name, shipped := range map[string]string{"the preset names it twice": "'notes/{mark}/{mark}/{slug}.md'", "the preset names it once": "'notes/{mark}/{slug}.md'"} {
		t.Run(name, func(t *testing.T) {
			root, src := renameWorkspace(t)
			storage := func(notes string) string { return strings.Replace(lossStorage, "path: notes ", "path: "+notes+" ", 1) }
			writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), storage("'notes/{label}/{kept}/{slug}.md'"))
			for _, stem := range []string{"a", "b"} {
				if err := os.Remove(filepath.Join(root, "notes", stem+".md")); err != nil {
					t.Fatal(err)
				}
			}
			writeFile(t, filepath.Join(root, "notes", "red", "blue", "a.md"), "---\ntype: note\nlabel: red\nkept: blue\n---\n")
			merged := strings.Replace(renamedRelease, "        kept: { type: text }\n", "", 1)
			releasePreset(t, src, strings.Replace(merged, "renamed_from: [label]", "renamed_from: [label, kept]", 1), storage(shipped))
			writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy: {}\n")
			before := upgradeTree(t, root)
			for _, opt := range []UpgradeOptions{{DryRun: true}, {}} {
				_, err := Upgrade(root, opt)
				l := located(t, err)
				if l.Code != "location_conflict" || !strings.Contains(l.Message, "{label} and {kept}, which are one field now, 'mark'") {
					t.Errorf("%s: %s", l.Code, l.Message)
				}
			}
			if !reflect.DeepEqual(upgradeTree(t, root), before) {
				t.Error("a refused upgrade wrote")
			}
		})
	}
}

// Whatever changed the place, an upgrade never leaves an entity behind that
// khub read before it.
func TestUpgradeComparesTheEntitiesItReads(t *testing.T) {
	root, _ := renameWorkspace(t)
	writeFile(t, filepath.Join(root, "notes", "stray.md"), "---\ntype: memo\n---\n")
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	moved := func(edit func(string) string) *schema.ResolvedSchema {
		path := filepath.Join(root, ".khub", "storage.yaml")
		was := readFile(t, path)
		writeFile(t, path, edit(was))
		defer writeFile(t, path, was)
		next, err := introspect.LoadSchema(root)
		if err != nil {
			t.Fatal(err)
		}
		return next
	}
	next := moved(func(s string) string {
		return strings.NewReplacer("path: notes\n", "path: 'notes/{label}/{slug}.md'\n", "vendors.yaml", "sellers.yaml").Replace(s)
	})
	l := located(t, compareSchemas(root, root, old, nil, next, UpgradeOptions{}, &UpgradeResult{}))
	if l.Code != "location_conflict" || !reflect.DeepEqual(l.Expected, []string{"note", "vendor"}) ||
		!strings.Contains(l.Message, "note/a (notes/a.md), note/b (notes/b.md), vendor/neon (vendors.yaml), vendor/acme (vendors.yaml)") {
		t.Errorf("%s %v: %s", l.Code, l.Expected, l.Message)
	}
	result := &UpgradeResult{}
	if err := compareSchemas(root, root, old, nil, next, UpgradeOptions{AcceptLoss: []string{"note", "vendor"}}, result); err != nil {
		t.Fatal(err)
	}
	if want := []errs.Loss{{Kind: "type", Type: "note", Entities: 2}, {Kind: "type", Type: "vendor", Entities: 2}}; !reflect.DeepEqual(result.Losses, want) || len(result.Unmatched) != 0 {
		t.Errorf("losses %+v, unmatched %v", result.Losses, result.Unmatched)
	}
}

// A former value would have to move its file, also when the field that places
// the file is renamed in the same upgrade.
func TestUpgradeStopsOnARenamedValueThatPlacesAFile(t *testing.T) {
	root, src := renameWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), strings.Replace(lossStorage, "path: notes ", "path: 'notes/{tone}/{slug}.md' ", 1))
	for _, stem := range []string{"a", "b"} {
		if err := os.Remove(filepath.Join(root, "notes", stem+".md")); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(root, "notes", "quiet", "z.md"), "---\ntype: note\ntone: quiet\n---\n")
	releaseRenames(t, src)
	ontology := filepath.Join(src, "note", "ontology.yaml")
	writeFile(t, ontology, strings.Replace(readFile(t, ontology), "tone: { enum", "voice: { renamed_from: [tone], enum", 1))
	before := upgradeTree(t, root)
	_, err := Upgrade(root, UpgradeOptions{})
	if l := located(t, err); l.Code != migrate.CodeRenameConflict || !strings.Contains(l.Message, "voice places the file") {
		t.Errorf("%s: %s", l.Code, l.Message)
	}
	if !reflect.DeepEqual(upgradeTree(t, root), before) {
		t.Error("a refused upgrade wrote")
	}
}

// What the workspace added to the policy and the storage follows the names too.
func TestUpgradeRenamesInTheKeysItCarries(t *testing.T) {
	root, src := renameWorkspace(t)
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"),
		strings.Replace(lossStorage, "path: notes ", "path: notes, id_prefix: { by: tone, map: { quiet: q, loud: l } } ", 1))
	releaseRenames(t, src)
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  note: {}\n")
	result := mustUpgrade(t, root, UpgradeOptions{})
	if len(result.Dropped) != 0 || len(result.Carried) != 2 {
		t.Errorf("carried %+v, dropped %+v", result.Carried, result.Dropped)
	}
	if got := readFile(t, filepath.Join(root, ".khub", "policy.yaml")); !strings.Contains(got, "refers_to") {
		t.Errorf("policy:\n%s", got)
	}
	if got := readFile(t, filepath.Join(root, ".khub", "storage.yaml")); !strings.Contains(got, "calm: q") {
		t.Errorf("storage:\n%s", got)
	}
}
