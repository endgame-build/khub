package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"slices"
	"testing"
	"time"

	"github.com/endgame-build/khub/internal/fsio"
)

type run struct {
	exit int
	doc  map[string]any
}

// khubProcess is one khub call as a process of its own.
func khubProcess(t *testing.T, ws string, args ...string) (*exec.Cmd, *bytes.Buffer) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = ws
	cmd.Env = append(os.Environ(), asCLI+"=1", "KHUB_ACTOR=khub", "KHUB_SESSION=", "TTY_COMPATIBLE=0")
	var out bytes.Buffer
	cmd.Stdout = &out
	return cmd, &out
}

func settle(t *testing.T, cmd *exec.Cmd, out *bytes.Buffer, err error) run {
	t.Helper()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	r := run{exit: cmd.ProcessState.ExitCode()}
	if err := json.Unmarshal(out.Bytes(), &r.doc); err != nil {
		t.Fatalf("khub %v: %v in %q", cmd.Args[1:], err, out)
	}
	return r
}

func khubRun(t *testing.T, ws string, args ...string) run {
	t.Helper()
	cmd, out := khubProcess(t, ws, args...)
	return settle(t, cmd, out, cmd.Run())
}

// race starts both calls while this process holds the workspace lock, so both
// are waiting for it with their readings already old, then lets them go.
func race(t *testing.T, ws string, calls [2][]string) [2]run {
	t.Helper()
	var cmds [2]*exec.Cmd
	var outs [2]*bytes.Buffer
	if _, err := fsio.Locked(ws, func() (any, error) {
		for i, call := range calls {
			cmds[i], outs[i] = khubProcess(t, ws, call...)
			if err := cmds[i].Start(); err != nil {
				return nil, err
			}
		}
		time.Sleep(300 * time.Millisecond) // a check made before the lock would run in here
		return nil, nil
	}); err != nil {
		t.Fatal(err)
	}
	var got [2]run
	for i := range cmds {
		got[i] = settle(t, cmds[i], outs[i], cmds[i].Wait())
	}
	return got
}

func errorOf(r run) (string, []any) {
	e, _ := r.doc["error"].(map[string]any)
	code, _ := e["code"].(string)
	expected, _ := e["expected"].([]any)
	return code, expected
}

// Two processes hold one reading. Whichever takes the lock first writes; the
// other is refused, told the revision the winner left, and the winner's write
// stands.
func TestTwoProcessesWithOneReading(t *testing.T) {
	for _, layout := range []string{"file", "folder", "collection"} {
		for name, second := range map[string]func(id, rev string) []string{
			"edit": func(id, rev string) []string { return []string{"edit", id, "--body", "second", "--if-revision", rev} },
			"link": func(id, rev string) []string {
				return []string{"link", id, "related", "component/cmp-other", "--if-revision", rev}
			},
			"verify": func(id, rev string) []string {
				return []string{"verify", id, "--by", "human:ana", "--if-revision", rev}
			},
		} {
			t.Run(layout+"/"+name, func(t *testing.T) {
				ws := raceWorkspace(t, layout)
				rev, _ := khubRun(t, ws, "get", "requirement/req-a").doc["revision"].(string)
				got := race(t, ws, [2][]string{
					{"edit", "requirement/req-a", "--body", "first", "--if-revision", rev},
					second("requirement/req-a", rev),
				})
				exits := []int{got[0].exit, got[1].exit}
				slices.Sort(exits)
				if !slices.Equal(exits, []int{0, 2}) {
					t.Fatalf("exits %v, want one write and one refusal: %v", exits, got)
				}
				won, lost := got[0], got[1]
				if won.exit != 0 {
					won, lost = lost, won
				}
				code, expected := errorOf(lost)
				after := khubRun(t, ws, "get", "requirement/req-a").doc
				if code != "concurrent_modification" || len(expected) != 1 || expected[0] != after["revision"] {
					t.Errorf("refusal %s %v, the entity is at %v", code, expected, after["revision"])
				}
				if won.doc["revision"] != after["revision"] {
					t.Errorf("the winner reported %v, the entity is at %v", won.doc["revision"], after["revision"])
				}
			})
		}
	}
}

// Rows of one file are separate readings: both writers land.
func TestTwoProcessesOnTwoRows(t *testing.T) {
	ws := raceWorkspace(t, "collection")
	var calls [2][]string
	for i, id := range []string{"requirement/req-a", "requirement/req-b"} {
		rev, _ := khubRun(t, ws, "get", id).doc["revision"].(string)
		calls[i] = []string{"edit", id, "--body", "new", "--if-revision", rev}
	}
	for i, r := range race(t, ws, calls) {
		if r.exit != 0 {
			t.Errorf("writer %d refused: %v", i, r.doc)
		}
	}
	for _, id := range []string{"requirement/req-a", "requirement/req-b"} {
		if body := khubRun(t, ws, "get", id).doc["body"]; body != "new" {
			t.Errorf("%s lost its edit: %q", id, body)
		}
	}
}

// raceWorkspace is a build-hub workspace whose requirements live in layout.
func raceWorkspace(t *testing.T, layout string) string {
	t.Helper()
	ws := t.TempDir()
	if r := khubRun(t, ws, "init", "build-hub", ".", "--no-wire"); r.exit != 0 {
		t.Fatalf("init: %v", r.doc)
	}
	if layout != "file" {
		args := []string{"layout", "migrate", "requirement", "--layout", layout, "--execute"}
		if layout == "collection" {
			args = append(args, "--to-format", "jsonl")
		}
		if r := khubRun(t, ws, args...); r.exit != 0 {
			t.Fatalf("migrate: %v", r.doc)
		}
	}
	for _, args := range [][]string{
		{"add", "component", "--title", "Other", "--kind", "service"},
		{"add", "requirement", "--title", "A", "--kind", "functional"},
		{"add", "requirement", "--title", "B", "--kind", "functional"},
	} {
		if r := khubRun(t, ws, args...); r.exit != 0 {
			t.Fatalf("khub %v: %v", args, r.doc)
		}
	}
	return ws
}
