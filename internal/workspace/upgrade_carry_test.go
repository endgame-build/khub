package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
)

// carryEdits keeps a key the shipped file lacks at any version, keeps a
// changed value only at the same version, and never carries a type the
// shipped ontology dropped. A location is not its business.
func TestCarryEditsRule(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "storage.yaml")
	ws := "storage:\n  note: {layout: file, path: moved, id_date: true, id_prefix: nt}\n  gone: {layout: file, path: gone}\n"
	if err := os.WriteFile(path, []byte(ws), 0o644); err != nil {
		t.Fatal(err)
	}
	shippedDoc, err := canon.LoadDoc("storage:\n  note: {layout: file, path: notes, id_date: false}\n")
	if err != nil {
		t.Fatal(err)
	}
	shipped := shippedDoc.(*omap.Map)
	declared := map[string]bool{"note": true}
	keys := func(cs []Carried) []string {
		var out []string
		for _, c := range cs {
			out = append(out, c.Type+"."+c.Key)
		}
		return out
	}

	doc, carried, err := carryEdits(dir, path, "storage", shipped, nil, declared, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(carried); !slices.Equal(got, []string{"note.id_prefix"}) {
		t.Errorf("across versions carried %v, want only the added key", got)
	}
	storage, _ := mapIn(doc, "storage")
	note, _ := mapIn(storage, "note")
	if v, _ := note.Get("id_date"); v != false {
		t.Errorf("across versions id_date = %v, want the shipped false", v)
	}

	_, carried, err = carryEdits(dir, path, "storage", shipped, nil, declared, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := keys(carried); !slices.Equal(got, []string{"note.id_date", "note.id_prefix"}) {
		t.Errorf("at the same version carried %v", got)
	}
}

// A carried key the new schema rejects never blocks the upgrade: it is
// dropped with the resolver's reason, and the keys that resolve are kept.
func TestSettleCarriedDropsWhatDoesNotResolve(t *testing.T) {
	root := t.TempDir()
	khub := filepath.Join(root, ".khub")
	if err := os.MkdirAll(khub, 0o755); err != nil {
		t.Fatal(err)
	}
	ws := "policy:\n  note:\n    orphan: true\n    retired_flag: true\n"
	if err := os.WriteFile(filepath.Join(khub, "policy.yaml"), []byte(ws), 0o644); err != nil {
		t.Fatal(err)
	}
	load := func(s string) *omap.Map {
		v, err := canon.LoadDoc(s)
		if err != nil {
			t.Fatal(err)
		}
		return v.(*omap.Map)
	}
	merged := &flattened{
		Ontology: load("ontology:\n  entities:\n    note: {}\n"),
		Policy:   load("policy: {}\n"),
		Storage:  load("storage:\n  note: {layout: file, path: notes}\n"),
	}
	_, carried, dropped, err := settleCarried(root, khub, merged, map[string]bool{"note": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(carried) != 1 || carried[0].Key != "orphan" {
		t.Errorf("carried = %+v", carried)
	}
	if len(dropped) != 1 || dropped[0].Key != "retired_flag" || !strings.Contains(dropped[0].Reason, "retired_flag") {
		t.Errorf("dropped = %+v", dropped)
	}
}

// A shipped `template` key does not come back onto a type the workspace moved
// out of md: the resolver would refuse it, and the upgrade would drop the
// workspace's storage to get past that.
func TestUpgradeKeepsAMovedTypeWithoutItsTemplateKey(t *testing.T) {
	src := presetSource(t)
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '9.9.9'\nontology:\n  entities:\n    note:\n      attributes:\n        topic: {type: text}\n")
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n  note: { layout: file, path: notes, template: memo }\n")
	writeFile(t, filepath.Join(src, "note", "templates", "memo.yaml"), "title: Memo\nsections: []\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), "storage:\n  note: { layout: file, format: json, path: notes }\n")
	tpl := filepath.Join(root, ".khub", "templates", "memo.yaml")
	if err := os.Remove(tpl); err != nil {
		t.Fatal(err)
	}
	if res := mustUpgrade(t, root, UpgradeOptions{}); len(res.Dropped) != 0 {
		t.Fatalf("dropped %v", res.Dropped)
	}
	if got := readFile(t, filepath.Join(root, ".khub", "storage.yaml")); !strings.Contains(got, "format: json") || strings.Contains(got, "memo") {
		t.Fatalf("storage.yaml:\n%s", got)
	}
	if _, err := os.Stat(tpl); !os.IsNotExist(err) {
		t.Fatalf("the template came back: %v", err)
	}
}
