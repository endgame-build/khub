package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// interruptAt makes the n-th look for a signal find one, and counts the looks.
func interruptAt(t *testing.T, n int, s os.Signal) *int {
	t.Helper()
	calls, was := 0, watchSignals
	watchSignals = func() (func() os.Signal, func()) {
		return func() os.Signal {
			calls++
			if calls == n {
				return s
			}
			return nil
		}, func() {}
	}
	t.Cleanup(func() { watchSignals = was })
	return &calls
}

// Whenever a signal arrives, from the first staged file to the last published
// one, the workspace is as it was and no journal is left.
func TestInterruptedPublicationRestoresEverything(t *testing.T) {
	signals := map[os.Signal]int{os.Interrupt: 130, syscall.SIGTERM: 143, syscall.SIGHUP: 129}
	for sig, exit := range signals {
		for n := 1; ; n++ {
			root := t.TempDir()
			writeFile(t, filepath.Join(root, "old", "a.md"), "a\n")
			writeFile(t, filepath.Join(root, "conf.yaml"), "was\n")
			state := func(rel string) *FileState {
				f, err := ReadFileState(root, rel)
				if err != nil {
					t.Fatal(err)
				}
				return f
			}
			a, conf := state(filepath.Join("old", "a.md")), state("conf.yaml")
			calls := interruptAt(t, n, sig)
			err := PublishChanges(root, []FileChange{
				{Path: filepath.Join("new", "sub", "a.md"), After: &FileState{a.Data, 0o644}},
				{Path: "conf.yaml", Before: conf, After: &FileState{[]byte("now\n"), conf.Mode}},
				{Path: filepath.Join("old", "a.md"), Before: a},
			}, []string{"new", filepath.Join("new", "sub")}, MigrateJournal)
			if *calls < n {
				if err != nil || n != 9 {
					t.Fatalf("finished after %d looks: %v", *calls, err)
				}
				break
			}
			var stopped *errs.Interrupted
			if !errors.As(err, &stopped) || stopped.Exit != exit || stopped.Located.Code != "interrupted" {
				t.Fatalf("look %d: err = %v", n, err)
			}
			if got := readFile(t, filepath.Join(root, "old", "a.md")) + readFile(t, filepath.Join(root, "conf.yaml")); got != "a\nwas\n" {
				t.Fatalf("look %d: %q", n, got)
			}
			if _, err := os.Stat(filepath.Join(root, "new")); !os.IsNotExist(err) {
				t.Fatalf("look %d: new/ is there (%v)", n, err)
			}
			if left, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", "migrate-*")); len(left) != 0 {
				t.Fatalf("look %d: journal left at %v", n, left)
			}
		}
	}
}

// `khub upgrade` publishes the same way, so a signal rolls it back too.
func TestInterruptedUpgradeRestoresTheWorkspace(t *testing.T) {
	src := presetSource(t)
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	growPreset(t, src)
	before := readFile(t, filepath.Join(root, ".khub", "ontology.yaml"))
	calls := interruptAt(t, 1<<30, os.Interrupt)
	if _, err := Upgrade(root, UpgradeOptions{DryRun: true}); err != nil || *calls != 0 {
		t.Fatalf("a dry run publishes nothing: %d %v", *calls, err)
	}
	interruptAt(t, 6, os.Interrupt)
	_, err := Upgrade(root, UpgradeOptions{})
	if err == nil || !strings.Contains(err.Error(), "Upgrade interrupted") {
		t.Fatalf("err = %v", err)
	}
	if got := readFile(t, filepath.Join(root, ".khub", "ontology.yaml")); got != before {
		t.Fatalf("ontology.yaml:\n%s", got)
	}
	if left := Leftovers(root); len(left) != 0 {
		t.Fatalf("leftovers: %v", left)
	}
}
