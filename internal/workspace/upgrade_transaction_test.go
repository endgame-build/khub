package workspace

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
)

func upgradeTree(t *testing.T, root string) map[string]string {
	t.Helper()
	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		info, err := d.Info()
		if err != nil {
			return err
		}
		tree[rel] = info.Mode().String()
		if !d.IsDir() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			tree[rel] += string(data)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return tree
}
func TestUpgradeDryRunUsesCandidateWithoutArtifacts(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	growPreset(t, src)
	writeFile(t, filepath.Join(root, "notes", "kept.md"), "Existing corpus\n")
	before := upgradeTree(t, root)
	visited := false
	got := mustUpgrade(t, root, UpgradeOptions{DryRun: true, Preview: func(candidate string) error {
		visited = true
		if data, err := os.ReadFile(filepath.Join(candidate, "notes", "kept.md")); err != nil || string(data) != "Existing corpus\n" {
			t.Fatalf("candidate lost corpus: %q %v", data, err)
		}
		if _, err := os.Stat(filepath.Join(candidate, "memos")); err != nil {
			t.Fatal(err)
		}
		return nil
	}})
	if !visited || !got.DryRun || got.VersionTo != "10.0.0" || len(got.Config) == 0 {
		t.Fatalf("result: %+v visited=%v", got, visited)
	}
	if !reflect.DeepEqual(before, upgradeTree(t, root)) {
		t.Fatal("dry run changed workspace")
	}
}
func TestUpgradeInvalidCandidateLeavesOriginals(t *testing.T) {
	for _, bad := range []string{"schema", "template"} {
		t.Run(bad, func(t *testing.T) {
			src := presetSource(t)
			root := filepath.Join(t.TempDir(), "ws")
			mustInit(t, "note", root, InitOptions{PresetSource: src})
			growPreset(t, src)
			if bad == "schema" {
				writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n  note: {layout: file, path: ../escape}\n")
			} else {
				writeFile(t, filepath.Join(src, "note", "templates", "note.yaml"), "sections: invalid\n")
			}
			before := upgradeTree(t, root)
			if _, err := Upgrade(root, UpgradeOptions{DryRun: true}); err == nil {
				t.Fatal("invalid candidate accepted")
			}
			if !reflect.DeepEqual(before, upgradeTree(t, root)) {
				t.Fatal("candidate failure changed workspace")
			}
		})
	}
}
func TestUpgradeRollbackRestoresFilesBackupsModesAndCreations(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".khub", "config.yaml"), "old version\n")
	writeFile(t, filepath.Join(root, ".khub", "config.yaml.bak"), "earlier backup\n")
	if err := os.Chmod(filepath.Join(root, ".khub", "config.yaml"), 0o640); err != nil {
		t.Fatal(err)
	}
	old, err := ReadFileState(root, ".khub/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	bak, err := ReadFileState(root, ".khub/config.yaml.bak")
	if err != nil {
		t.Fatal(err)
	}
	if os.Geteuid() == 0 {
		t.Skip("permission failure requires unprivileged user")
	}
	if runtime.GOOS == "windows" {
		t.Skip("a read-only directory still accepts new files on Windows")
	}
	blocked := filepath.Join(root, "blocked")
	if err := os.Mkdir(blocked, 0o555); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(blocked, 0o755) }()
	// Read succeeds, publication fails, after earlier files have been published.
	writes := []FileChange{
		{Path: ".khub/config.yaml", Before: old, After: &FileState{[]byte("new version\n"), old.Mode}},
		{Path: ".khub/config.yaml.bak", Before: bak, After: &FileState{old.Data, bak.Mode}},
		{Path: "new/singleton.md", After: &FileState{[]byte("new singleton\n"), 0o644}},
		{Path: "blocked/file", After: &FileState{[]byte("impossible"), 0o644}},
	}
	if err := PublishChanges(root, writes, []string{"new"}, UpgradeJournal); err == nil {
		t.Fatal("failure expected")
	}
	now, _ := ReadFileState(root, ".khub/config.yaml")
	backup, _ := ReadFileState(root, ".khub/config.yaml.bak")
	if !sameFileState(now, old) || !sameFileState(backup, bak) {
		t.Fatal("rollback did not preserve bytes and modes")
	}
	if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
		t.Fatalf("created directory remains: %v", err)
	}
	journals, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", "upgrade-*"))
	if len(journals) != 0 {
		t.Fatalf("ordinary rollback retained journals: %v", journals)
	}
}
func TestUpgradeConcurrentEditPreservesEvidence(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".khub", "config.yaml"), "outside edit\n")
	writes := []FileChange{{Path: ".khub/config.yaml", Before: &FileState{[]byte("original\n"), 0o644}, After: &FileState{[]byte("replacement\n"), 0o644}}}
	err := PublishChanges(root, writes, nil, UpgradeJournal)
	if err == nil || located(t, err).Code != "upgrade_recovery_failed" {
		t.Fatalf("error = %v", err)
	}
	current, _ := os.ReadFile(filepath.Join(root, ".khub", "config.yaml"))
	if !bytes.Equal(current, []byte("outside edit\n")) {
		t.Fatal("external edit overwritten")
	}
	journals, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", "upgrade-*"))
	if len(journals) != 1 || !strings.Contains(err.Error(), filepath.ToSlash(journals[0])) {
		t.Fatalf("missing recovery location: %v %v", journals, err)
	}
	for _, file := range []string{"manifest.yaml", "0.original", "0.replacement"} {
		if _, err := os.Stat(filepath.Join(journals[0], file)); err != nil {
			t.Fatal(err)
		}
	}
}
func TestUpgradeReportsRemovedTypesAndKeepsEntities(t *testing.T) {
	src := presetSource(t)
	growPreset(t, src)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, "memos", "kept.md"), "keep me\n")
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '11.0.0'\nontology:\n  entities:\n    note:\n      attributes:\n        body: {type: text}\n")
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n  note: {layout: file, path: notes}\n")
	result := mustUpgrade(t, root, UpgradeOptions{})
	if !reflect.DeepEqual(result.RemovedTypes, []string{"memo"}) {
		t.Fatalf("removed = %v", result.RemovedTypes)
	}
	if _, err := os.Stat(filepath.Join(root, "memos", "kept.md")); err != nil {
		t.Fatal(err)
	}
}

func TestUpgradeRepairsInvalidCurrentSchema(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, ".khub", "ontology.yaml"), "ontology: [broken\n")
	if _, err := Upgrade(root, UpgradeOptions{NoSchema: true}); err == nil {
		t.Fatal("invalid preserved schema accepted")
	}
	if _, err := Upgrade(root, UpgradeOptions{}); located(t, err).Code != "upgrade_loss_unknown" {
		t.Fatalf("replaced an unreadable schema unasked: %v", err)
	}
	mustUpgrade(t, root, UpgradeOptions{AcceptLoss: []string{errs.UnreadableSchema}})
	if got := readFile(t, filepath.Join(root, ".khub", "ontology.yaml.bak")); got != "ontology: [broken\n" {
		t.Fatalf("original not backed up: %q", got)
	}
}

func TestUpgradeUnverifiableDestinationKeepsRecoveryEvidence(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, ".khub", "config.yaml"), "old\n")
	old, err := ReadFileState(root, ".khub/config.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, ".khub", "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".khub", "config.yaml"), 0o755); err != nil {
		t.Fatal(err)
	}
	err = PublishChanges(root, []FileChange{{Path: ".khub/config.yaml", Before: old, After: &FileState{[]byte("new\n"), old.Mode}}}, nil, UpgradeJournal)
	if err == nil || located(t, err).Code != "upgrade_recovery_failed" {
		t.Fatalf("err=%v", err)
	}
	journals, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", "upgrade-*"))
	if len(journals) != 1 {
		t.Fatalf("recovery evidence lost: %v", journals)
	}
	if got := readFile(t, filepath.Join(journals[0], "0.original")); got != "old\n" {
		t.Fatalf("original=%q", got)
	}
}

func TestFreshInitCleanupPreservesArrivingWorkspaceLock(t *testing.T) {
	root := t.TempDir()
	khub := filepath.Join(root, ".khub")
	own := filepath.Join(khub, "ontology.yaml")
	writeFile(t, own, "partial\n")
	lock := filepath.Join(khub, "generated", "locks", "workspace.lock")
	writeFile(t, lock, "")
	cleanupInitFiles(root, khub, []string{own}, true)
	if _, err := os.Stat(lock); err != nil {
		t.Fatal("cleanup removed arriving lock", err)
	}
	if _, err := os.Stat(own); !os.IsNotExist(err) {
		t.Fatal("own partial file survived", err)
	}
}

// The candidate copy prunes vendored trees and skips non-regular files, so a
// node_modules or a stray fifo neither bloats nor aborts an upgrade (review of
// PR #143, finding 2). The whole-tree comparison stays in the dry-run test
// above: reading a fifo would block it.
func TestUpgradeCandidateSkipsVendoredDirsAndSpecialFiles(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	growPreset(t, src)
	writeFile(t, filepath.Join(root, "node_modules", "pkg", "index.js"), "module.exports = 1\n")
	// Windows has no fifo; the vendored-dir half of the test still runs there.
	special := []string{"node_modules"}
	if makeFifo(t, filepath.Join(root, "pipe")) {
		special = append(special, "pipe")
	}
	visited := false
	got := mustUpgrade(t, root, UpgradeOptions{DryRun: true, Preview: func(candidate string) error {
		visited = true
		for _, skipped := range special {
			if _, err := os.Lstat(filepath.Join(candidate, skipped)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("candidate copied %s: %v", skipped, err)
			}
		}
		return nil
	}})
	if !visited || !got.DryRun || got.VersionTo != "10.0.0" {
		t.Fatalf("result: %+v visited=%v", got, visited)
	}
	kept := []string{filepath.Join("node_modules", "pkg", "index.js")}
	if len(special) > 1 {
		kept = append(kept, "pipe")
	}
	for _, kept := range kept {
		if _, err := os.Lstat(filepath.Join(root, kept)); err != nil {
			t.Fatalf("workspace lost %s: %v", kept, err)
		}
	}
}

// Only a Windows reparse point inside storage is refused; a fifo there is
// still skipped, as one elsewhere is.
func TestUpgradeCandidateSkipsSpecialFileInStorage(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	growPreset(t, src)
	if err := os.MkdirAll(filepath.Join(root, "notes"), 0o777); err != nil {
		t.Fatal(err)
	}
	if !makeFifo(t, filepath.Join(root, "notes", "pipe")) {
		t.Skip("no fifo on this platform")
	}
	mustUpgrade(t, root, UpgradeOptions{DryRun: true})
}

func TestInStorageMatchesStoragePathsOnly(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	old, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	for rel, want := range map[string]bool{
		"notes":                        true,
		filepath.Join("notes", "a.md"): true,
		"notesx":                       false,
		"README.md":                    false,
	} {
		if got := inStorage(old, rel); got != want {
			t.Errorf("inStorage(%q) = %v, want %v", rel, got, want)
		}
	}
	if inStorage(nil, "notes") {
		t.Error("a nil schema declared a storage path")
	}
}

// A file or directory upgrade cannot read refuses the whole run, naming it,
// before anything is written: the candidate must hold every file.
func TestUpgradeRefusesAnUnreadableFile(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permission bits do not deny this account a read")
	}
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	growPreset(t, src)
	config, _ := os.ReadFile(filepath.Join(root, ".khub", "config.yaml"))
	for _, c := range []struct{ path, name string }{
		{filepath.Join(root, "notes", "locked.md"), "notes/locked.md"},
		{filepath.Join(root, "notes", "sealed"), "notes/sealed"},
	} {
		if strings.HasSuffix(c.path, ".md") {
			writeFile(t, c.path, "---\ntype: note\n---\n")
		} else if err := os.MkdirAll(c.path, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(c.path, 0); err != nil {
			t.Fatal(err)
		}
		for _, dry := range []bool{true, false} {
			_, err := Upgrade(root, UpgradeOptions{DryRun: dry})
			if err == nil || !strings.Contains(err.Error(), "khub upgrade cannot read "+c.name) {
				t.Fatalf("%s dry=%v: err = %v", c.name, dry, err)
			}
		}
		if err := os.Chmod(c.path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if after, _ := os.ReadFile(filepath.Join(root, ".khub", "config.yaml")); !bytes.Equal(after, config) {
		t.Fatal("a refused upgrade changed config.yaml")
	}
}

// A preset that locks memo and memo.cites refuses the release that drops
// them: dry run and real run alike, writing nothing, until both are named in
// Unlock. A bare predicate, a wrongly qualified one or a miscased type unlocks
// nothing, and unlocking only the type leaves its locked predicate in the way.
func TestUpgradeRefusesRemovingLockedElements(t *testing.T) {
	src := presetSource(t)
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '10.0.0'\nontology:\n  entities:\n    note:\n      attributes:\n        body: {type: text}\n    memo:\n      relations:\n        cites: {to: note, many: true}\n")
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n  note: {layout: file, path: notes}\n  memo: {layout: file, path: memos}\n")
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  memo: {locked: true, locked_relations: [cites]}\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	before, err := os.ReadFile(filepath.Join(root, ".khub", "ontology.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), notePresetOntology)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), notePresetStorage)
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy: {}\n")

	for _, opt := range []UpgradeOptions{{DryRun: true}, {}, {Unlock: []string{"cites", "note.cites", "Memo"}}} {
		refused := located(t, func() error { _, err := Upgrade(root, opt); return err }())
		if refused.Code != "locked_removed" || !strings.Contains(refused.Message, "memo, memo.cites") {
			t.Fatalf("%+v: %v", opt, refused)
		}
	}
	partial := located(t, func() error { _, err := Upgrade(root, UpgradeOptions{Unlock: []string{"memo"}}); return err }())
	if partial.Code != "locked_removed" || !strings.Contains(partial.Message, "elements: memo.cites.") ||
		!strings.Contains(partial.Message, "rerun it with --unlock memo --unlock memo.cites to") {
		t.Fatalf("type unlock alone: %v", partial)
	}
	after, _ := os.ReadFile(filepath.Join(root, ".khub", "ontology.yaml"))
	if !bytes.Equal(before, after) {
		t.Fatal("refused upgrade wrote the ontology")
	}
	result := mustUpgrade(t, root, UpgradeOptions{Unlock: []string{"memo", "memo.cites"}})
	if !reflect.DeepEqual(result.RemovedTypes, []string{"memo"}) {
		t.Fatalf("removed = %v", result.RemovedTypes)
	}
}

// A predicate the new release keeps passes even when it is no longer locked;
// only removal is held.
func TestUpgradePassesLockedElementsItKeeps(t *testing.T) {
	src := presetSource(t)
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '10.0.0'\nontology:\n  entities:\n    note:\n      relations:\n        cites: {to: note}\n")
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy:\n  note: {locked: true, locked_relations: [cites]}\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(src, "note", "policy.yaml"), "policy: {}\n")
	mustUpgrade(t, root, UpgradeOptions{})
}

// A current schema that does not resolve keeps its locks: the reviewer's
// repro locks a base edge (`related`), which makes the schema a schema_error,
// and the locks are read from the raw layer files instead of switching off.
func TestUpgradeHoldsLocksOfAnUnloadableSchema(t *testing.T) {
	src := presetSource(t)
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '10.0.0'\nontology:\n  entities:\n    note:\n      relations:\n        cites: {to: note}\n    memo:\n      relations:\n        refs: {to: note}\n")
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), "storage:\n  note: {layout: file, path: notes}\n  memo: {layout: file, path: memos}\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"),
		"policy:\n  note: {locked: true, locked_relations: [cites, related]}\n  memo: {locked: true, locked_relations: [refs, refs]}\n")
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), notePresetOntology)
	writeFile(t, filepath.Join(src, "note", "storage.yaml"), notePresetStorage)
	refused := located(t, func() error { _, err := Upgrade(root, UpgradeOptions{DryRun: true}); return err }())
	if refused.Code != "locked_removed" || !strings.Contains(refused.Message, "elements: note.cites, memo, memo.refs.") {
		t.Fatalf("unloadable schema: %v", refused)
	}
	result := mustUpgrade(t, root, UpgradeOptions{Unlock: []string{"note.cites", "memo", "memo.refs"}})
	if !slices.Equal(result.RemovedTypes, []string{"memo"}) { // the ontology still says what was there
		t.Fatalf("removed = %v", result.RemovedTypes)
	}
}

// A layer file that does not parse and mentions a lock refuses: what it locks
// cannot be known. One that mentions none is replaced, as before.
func TestUpgradeRefusesUnreadableLocks(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: {note: {locked: true}\n")
	refused := located(t, func() error { _, err := Upgrade(root, UpgradeOptions{}); return err }())
	if refused.Code != "locks_unreadable" || refused.Target != ".khub/policy.yaml" {
		t.Fatalf("err = %v", refused)
	}
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: {note: {orphan: true}\n")
	mustUpgrade(t, root, UpgradeOptions{})
}

// A lock the workspace authored on a type the release keeps is a per-type
// policy key the shipped file lacks, so upgrade carries it and it holds the
// next upgrade too. Unlocking a predicate the release drops lets the carried
// locked_relations go with it: the key no longer resolves, so it is dropped.
func TestUpgradeCarriesAWorkspaceLock(t *testing.T) {
	src := presetSource(t)
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '10.0.0'\nontology:\n  entities:\n    note:\n      relations:\n        cites: {to: note}\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy:\n  note: {locked: true, locked_relations: [cites]}\n")
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), "version: '11.0.0'\nontology:\n  entities:\n    note:\n      relations:\n        cites: {to: note}\n")
	mustUpgrade(t, root, UpgradeOptions{})
	kept, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	if note, _ := kept.Types.Get("note"); !note.Locked || !reflect.DeepEqual(note.LockedRelations, []string{"cites"}) {
		t.Fatalf("carried lock = %v %v", note.Locked, note.LockedRelations)
	}
	writeFile(t, filepath.Join(src, "note", "ontology.yaml"), notePresetOntology)
	refused := located(t, func() error { _, err := Upgrade(root, UpgradeOptions{}); return err }())
	if refused.Code != "locked_removed" || !strings.Contains(refused.Message, "elements: note.cites.") {
		t.Fatalf("carried lock did not hold: %v", refused)
	}
	mustUpgrade(t, root, UpgradeOptions{Unlock: []string{"note.cites"}})
	after, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	if note, _ := after.Types.Get("note"); !note.Locked || len(note.LockedRelations) != 0 {
		t.Fatalf("after unlock = %v %v", note.Locked, note.LockedRelations)
	}
}

// A removal is a change with no After: a failure later in the publication
// restores the removed file from its staged original.
func TestPublishChangesRollsBackARemoval(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "notes", "gone.md"), "keep me\n")
	writeFile(t, filepath.Join(root, "outside.md"), "edited outside\n")
	if err := os.Chmod(filepath.Join(root, "notes", "gone.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone, err := ReadFileState(root, filepath.Join("notes", "gone.md"))
	if err != nil {
		t.Fatal(err)
	}
	journal := Journal{Prefix: "migrate-", Noun: "Migration", Code: "migrate_recovery_failed"}
	changes := []FileChange{
		{Path: filepath.Join("notes", "gone.md"), Before: gone},
		{Path: "outside.md", Before: &FileState{[]byte("staged\n"), 0o644}, After: &FileState{[]byte("new\n"), 0o644}},
	}
	err = PublishChanges(root, changes, nil, journal)
	if err == nil || located(t, err).Code != "migrate_recovery_failed" || !strings.Contains(err.Error(), "during migration") {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, filepath.Join(root, "notes", "gone.md")); got != "keep me\n" {
		t.Fatalf("removed file not restored: %q", got)
	}
	if info, err := os.Stat(filepath.Join(root, "notes", "gone.md")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("removed file's mode not restored: %v %v", info.Mode(), err)
	}
	journals, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", "migrate-*"))
	if len(journals) != 1 {
		t.Fatalf("journals: %v", journals)
	}
	if _, err := os.Stat(filepath.Join(journals[0], "0.replacement")); !os.IsNotExist(err) {
		t.Fatal("a removal staged a replacement")
	}

	// The same removal alone commits, and the journal goes with it.
	if err := PublishChanges(root, changes[:1], nil, journal); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "notes", "gone.md")); !os.IsNotExist(err) {
		t.Fatalf("file not removed: %v", err)
	}
}
