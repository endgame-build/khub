package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/introspect"
)

// locationPreset writes version of a preset that stores its types as storage
// says. Every type named there is declared.
func locationPreset(t *testing.T, src, version, storage string) {
	t.Helper()
	entities := ""
	for _, line := range strings.Split(storage, "\n") {
		if name, _, ok := strings.Cut(strings.TrimSpace(line), ":"); ok {
			entities += "    " + name + ":\n      attributes:\n        topic: {type: text}\n"
		}
	}
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '"+version+"'\nontology:\n  entities:\n"+entities)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n"+storage)
}

// locationWorkspace is a workspace made from version 1.0.0 of the preset.
func locationWorkspace(t *testing.T, storage string) (src, root string) {
	t.Helper()
	src = presetSource(t)
	locationPreset(t, src, "1.0.0", storage)
	root = filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	return src, root
}

func locationIn(t *testing.T, root, name string) Location {
	t.Helper()
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	rt, ok := resolved.Types.Get(name)
	if !ok {
		t.Fatalf("no type %s", name)
	}
	return LocationOf(rt)
}

func storageOf(t *testing.T, root, text string) {
	t.Helper()
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), text)
}

// The entities are where the workspace says they are, so a new preset version
// never repoints a type, whoever moved it: the user, or the preset.
func TestUpgradeKeepsLocationsAcrossVersions(t *testing.T) {
	const shipped = "  note: {layout: file, path: notes}\n"
	for _, tc := range []struct {
		name, workspace, next string
		kept, ships           Location
		keys                  []string
	}{
		{"a moved type", "  note: {layout: collection, format: jsonl, path: notes.jsonl}\n", shipped,
			Location{"collection", "jsonl", "notes.jsonl"}, Location{"file", "md", "notes"}, []string{"layout", "format", "path"}},
		{"a hand-edited path", "  note: {layout: file, path: elsewhere}\n", shipped,
			Location{"file", "md", "elsewhere"}, Location{"file", "md", "notes"}, []string{"path"}},
		{"a changed shipped path", shipped, "  note: {layout: file, path: docs/notes}\n",
			Location{"file", "md", "notes"}, Location{"file", "md", "docs/notes"}, []string{"path"}},
		{"a changed shipped format", shipped, "  note: {layout: file, format: json, path: notes}\n",
			Location{"file", "md", "notes"}, Location{"file", "json", "notes"}, []string{"format"}},
		{"a changed shipped layout", shipped, "  note: {layout: collection, format: jsonl, path: notes.jsonl}\n",
			Location{"file", "md", "notes"}, Location{"collection", "jsonl", "notes.jsonl"}, []string{"layout", "format", "path"}},
		{"a type shipped into a semantic model", shipped, "  note: {layout: collection, format: ossie, rows: datasets, path: model.yaml}\n",
			Location{"file", "md", "notes"}, Location{"collection", "ossie", "model.yaml"}, []string{"layout", "format", "path", "rows"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, root := locationWorkspace(t, shipped)
			storageOf(t, root, "storage:\n"+tc.workspace)
			locationPreset(t, src, "2.0.0", tc.next)
			want := []KeptLocation{{Type: "note", Kept: tc.kept, Shipped: tc.ships}}

			dry := mustUpgrade(t, root, UpgradeOptions{DryRun: true})
			real := mustUpgrade(t, root, UpgradeOptions{})
			for run, res := range map[string]*UpgradeResult{"dry run": dry, "real run": real, "second run": mustUpgrade(t, root, UpgradeOptions{})} {
				if !reflect.DeepEqual(res.LocationsKept, want) {
					t.Errorf("%s: LocationsKept = %+v, want %+v", run, res.LocationsKept, want)
				}
				var keys []string
				for _, c := range res.Carried {
					keys = append(keys, c.Key)
				}
				if !reflect.DeepEqual(keys, tc.keys) || len(res.Dropped) != 0 {
					t.Errorf("%s: carried %v, want %v; dropped %v", run, keys, tc.keys, res.Dropped)
				}
			}
			if real.VersionTo != "2.0.0" {
				t.Errorf("version = %s", real.VersionTo)
			}
			if got := locationIn(t, root, "note"); got != tc.kept {
				t.Errorf("note is at %+v, want %+v", got, tc.kept)
			}
		})
	}
}

// A type the workspace did not declare takes the shipped location, and so does
// one that agrees with the preset. Neither is reported.
func TestUpgradeGivesANewTypeTheShippedLocation(t *testing.T) {
	src, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n")
	locationPreset(t, src, "2.0.0", "  note: {layout: file, path: notes}\n  memo: {layout: folder, path: memos}\n")
	res := mustUpgrade(t, root, UpgradeOptions{})
	if len(res.LocationsKept) != 0 || len(res.Carried) != 0 {
		t.Errorf("kept %+v, carried %+v", res.LocationsKept, res.Carried)
	}
	if got := locationIn(t, root, "memo"); got != (Location{"folder", "md", "memos"}) {
		t.Errorf("memo is at %+v", got)
	}
}

// A type with no storage entry is stored under its own name, and stays there
// when a later version of the preset names a place for it.
func TestUpgradeKeepsADefaultLocation(t *testing.T) {
	src, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n  memo: {layout: file, path: memo}\n")
	storageOf(t, root, "storage:\n  note: {layout: file, path: notes}\n")
	writeFile(t, filepath.Join(root, "memo", "a.md"), "---\ntype: memo\ntitle: A\n---\n")
	locationPreset(t, src, "2.0.0", "  note: {layout: file, path: notes}\n  memo: {layout: folder, path: memos}\n")
	mustUpgrade(t, root, UpgradeOptions{})
	if got := locationIn(t, root, "memo"); got != (Location{"file", "md", "memo"}) {
		t.Errorf("memo is at %+v", got)
	}
}

// A storage block counts in whichever layer file holds it.
func TestUpgradeKeepsALocationWrittenInPolicyYaml(t *testing.T) {
	_, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n")
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: {}\nstorage:\n  note: {layout: file, path: elsewhere}\n")
	if err := os.Remove(filepath.Join(root, ".khub", "storage.yaml")); err != nil {
		t.Fatal(err)
	}
	mustUpgrade(t, root, UpgradeOptions{})
	if got := locationIn(t, root, "note"); got.Path != "elsewhere" {
		t.Errorf("note is at %+v", got)
	}
}

// A new type claims the directory a kept type sits in. Following the preset
// would hide that type's entities, so the upgrade refuses and writes nothing.
func TestUpgradeRefusesALocationTheNewSchemaCannotHold(t *testing.T) {
	src, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n")
	storageOf(t, root, "storage:\n  note: {layout: file, path: memos}\n")
	locationPreset(t, src, "2.0.0", "  note: {layout: file, path: notes}\n  memo: {layout: file, path: memos}\n")
	before := readFile(t, filepath.Join(root, ".khub", "config.yaml"))
	for _, dry := range []bool{true, false} {
		_, err := Upgrade(root, UpgradeOptions{DryRun: dry})
		e := located(t, err)
		if e.Code != "location_conflict" || !strings.Contains(e.Message, "'note' and 'memo' overlap") {
			t.Fatalf("%s: %s", e.Code, e.Message)
		}
	}
	if after := readFile(t, filepath.Join(root, ".khub", "config.yaml")); after != before {
		t.Errorf("config.yaml moved:\n%s", after)
	}

	// Moved out of the way, the type stays where it now is.
	storageOf(t, root, "storage:\n  note: {layout: file, path: mine}\n")
	mustUpgrade(t, root, UpgradeOptions{})
	if got := locationIn(t, root, "note"); got.Path != "mine" {
		t.Errorf("note is at %+v", got)
	}
}

// Upgrade repairs a schema that does not resolve. There a location the new
// schema cannot hold is let go with the reason, and the others are kept.
func TestUpgradeRepairsABrokenLocation(t *testing.T) {
	const both = "  note: {layout: file, path: notes}\n  memo: {layout: file, path: memos}\n"
	_, root := locationWorkspace(t, both)
	storageOf(t, root, "storage:\n  note: {layout: heap, path: elsewhere}\n  memo: {layout: file, path: mine}\n")
	res := mustUpgrade(t, root, UpgradeOptions{})
	if got := locationIn(t, root, "note"); got.Path != "notes" {
		t.Errorf("note is at %+v", got)
	}
	if got := locationIn(t, root, "memo"); got.Path != "mine" {
		t.Errorf("memo is at %+v", got)
	}
	var keys []string
	for _, d := range res.Dropped {
		keys = append(keys, d.Type+"."+d.Key)
		if d.Reason == "" {
			t.Errorf("%s.%s dropped without a reason", d.Type, d.Key)
		}
	}
	if !reflect.DeepEqual(keys, []string{"note.layout", "note.path"}) {
		t.Errorf("dropped %v", keys)
	}
}

func TestMigrateFlags(t *testing.T) {
	file := Location{"file", "md", "notes"}
	for _, tc := range []struct {
		from, to Location
		want     string
	}{
		{Location{"collection", "jsonl", "notes.jsonl"}, file, "--layout file --to-format md --path notes"},
		{Location{"file", "json", "notes"}, file, "--to-format md"},
		{Location{"file", "md", "a"}, file, "--path notes"},
		{Location{"singleton", "md", "a.md"}, Location{"singleton", "md", "b.md"}, ""},
		{file, Location{"file", "md", "notes/{area}/{slug}.md"}, ""},
		{Location{"file", "md", "notes/{area}/{slug}.md"}, file, "--path notes"},
		{Location{"collection", "ossie", "a.yaml"}, Location{"collection", "ossie", "b.yaml"}, ""},
		{file, Location{"collection", "ossie", "b.yaml"}, ""},
	} {
		if got := strings.Join(MigrateFlags(tc.from, tc.to), " "); got != tc.want {
			t.Errorf("%+v -> %+v: %q, want %q", tc.from, tc.to, got, tc.want)
		}
	}
}

// A path template is kept as written, also when only the workspace's own
// ontology declared the field it places.
func TestUpgradeKeepsAPathTemplate(t *testing.T) {
	const template = "notes/{area}/{slug}.md"
	_, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n")
	ontology := filepath.Join(root, ".khub", "ontology.yaml")
	writeFile(t, ontology, strings.ReplaceAll(readFile(t, ontology), "topic", "area"))
	storageOf(t, root, "storage:\n  note: {layout: file, path: '"+template+"'}\n")
	res := mustUpgrade(t, root, UpgradeOptions{})
	if got := locationIn(t, root, "note"); got.Path != template {
		t.Errorf("note is at %+v", got)
	}
	want := []KeptLocation{{Type: "note", Kept: Location{"file", "md", template}, Shipped: Location{"file", "md", "notes"}}}
	if !reflect.DeepEqual(res.LocationsKept, want) {
		t.Errorf("LocationsKept = %+v", res.LocationsKept)
	}
}

// A location and the other keys are settled apart, and reported together.
func TestUpgradeReportsLocationsBesideOtherKeys(t *testing.T) {
	src, root := locationWorkspace(t, "  note: {layout: file, path: notes}\n")
	policy := filepath.Join(root, ".khub", "policy.yaml")
	carried := func(res *UpgradeResult) (kept, dropped []string) {
		for _, c := range res.Carried {
			kept = append(kept, c.Key)
		}
		for _, d := range res.Dropped {
			dropped = append(dropped, d.Key)
		}
		return kept, dropped
	}

	storageOf(t, root, "storage:\n  note: {layout: file, path: mine, id_prefix: nt}\n")
	writeFile(t, policy, "policy:\n  note: {orphan: true}\n")
	locationPreset(t, src, "2.0.0", "  note: {layout: file, path: notes}\n")
	kept, dropped := carried(mustUpgrade(t, root, UpgradeOptions{}))
	if !reflect.DeepEqual(kept, []string{"path", "orphan", "id_prefix"}) || dropped != nil {
		t.Errorf("carried %v, dropped %v", kept, dropped)
	}

	storageOf(t, root, "storage:\n  note: {layout: heap, path: mine, id_prefix: nt}\n")
	writeFile(t, policy, "policy:\n  note: {orphan: true, retired_flag: true}\n")
	kept, dropped = carried(mustUpgrade(t, root, UpgradeOptions{}))
	if !reflect.DeepEqual(kept, []string{"orphan", "id_prefix"}) || !reflect.DeepEqual(dropped, []string{"layout", "path", "retired_flag"}) {
		t.Errorf("carried %v, dropped %v", kept, dropped)
	}
}
