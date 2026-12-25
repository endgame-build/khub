package workspace

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/endgame-build/khub/internal/errs"
)

// watchSignals starts catching the signals that ask a run to stop. pending
// answers the one that arrived, or nil, and never blocks; stop gives the
// signals their usual effect back. A signal the process was started to ignore
// stays ignored, as SIGHUP is under nohup. On Windows os.Interrupt is Ctrl-C
// and Ctrl-Break, SIGTERM is the console closing, a logoff or a shutdown, and
// SIGHUP never arrives. A variable, so a test can
// interrupt a publication at each step.
var watchSignals = func() (pending func() os.Signal, stop func()) {
	ch := make(chan os.Signal, 1)
	for _, s := range []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} {
		if !signal.Ignored(s) {
			signal.Notify(ch, s)
		}
	}
	return func() os.Signal {
		select {
		case s := <-ch:
			return s
		default:
			return nil
		}
	}, func() { signal.Stop(ch) }
}

// interrupted is the error a stopped publication reports once everything it
// had written is put back, with the exit code of a process the signal ends.
func interrupted(s os.Signal, journal Journal) error {
	exit := 130
	switch s {
	case syscall.SIGTERM:
		exit = 143
	case syscall.SIGHUP:
		exit = 129
	}
	return &errs.Interrupted{Exit: exit, Located: errs.New("interrupted", fmt.Sprintf(
		"%s interrupted; the workspace is as it was before it started. Run it again", journal.Noun))}
}

// Leftover is a journal an interrupted publication left in the workspace.
type Leftover struct {
	Journal Journal
	Dir     string // workspace-relative, slash form
}

// Leftovers lists the journals that hold a manifest, migrations first. A
// journal without one published nothing. A run in progress has one too.
func Leftovers(root string) []Leftover {
	var out []Leftover
	for _, j := range []Journal{MigrateJournal, UpgradeJournal} {
		found, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", j.Prefix+"*", "manifest.yaml"))
		sort.Strings(found)
		for _, m := range found {
			if rel, err := filepath.Rel(root, filepath.Dir(m)); err == nil {
				out = append(out, Leftover{j, filepath.ToSlash(rel)})
			}
		}
	}
	return out
}

// Report says what stopped, where its journal is and how to settle it.
func (l Leftover) Report() string {
	return fmt.Sprintf("%s stopped part way, or is running now; its journal is at %s. %s", l.Journal.Noun, l.Dir, l.WayOut())
}

// WayOut says how to settle the workspace by hand.
func (l Leftover) WayOut() string {
	return "manifest.yaml there lists the files in order, counted from 0: N.original is file N as it was, " +
		"N.replacement as the run writes it. Put every file in one of the two states, then remove the directory"
}

// RefuseMigrateJournal refuses to plan a migration while an earlier one's
// journal holds a manifest: that run published something before it stopped, and
// a plan over its half-moved tree would read the leftovers as the state.
func RefuseMigrateJournal(root string) error {
	for _, l := range Leftovers(root) {
		if l.Journal == MigrateJournal {
			return errs.New("migrate_journal_present", fmt.Sprintf(
				"Refusing to plan a migration: an earlier run stopped part way and left its journal at %s. %s", l.Dir, l.WayOut()))
		}
	}
	return nil
}
