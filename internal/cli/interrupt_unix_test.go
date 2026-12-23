//go:build !windows

package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// A real SIGTERM, SIGINT or SIGHUP part way through a migration ends the
// process with the code a shell expects, every entity still in one place. Under
// nohup a SIGHUP changes nothing. Windows cannot send one to a single process;
// the steps are covered in internal/workspace.
func TestSignalRollsBackAMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("starts processes")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const n = 250
	for _, c := range []struct {
		name string
		sig  syscall.Signal
		exit int // 0 when the migration finishes
		argv []string
	}{
		{"SIGTERM", syscall.SIGTERM, 143, nil},
		{"SIGINT", syscall.SIGINT, 130, nil},
		{"SIGHUP", syscall.SIGHUP, 129, nil},
		{"SIGHUP under nohup", syscall.SIGHUP, 0, []string{"nohup"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ws := filepath.Join(t.TempDir(), "ws")
			if r := runCLI(t, self, filepath.Dir(ws), false, "init", "build-hub", ws, "--no-wire"); r.code != 0 {
				t.Fatal(r)
			}
			repos := filepath.Join(ws, "knowledge", "repos")
			for i := range n {
				text := fmt.Sprintf("---\ntype: repo\ntitle: R%d\nrepo: r%d\ncreated: 2026-01-15\n---\n", i, i)
				if err := os.WriteFile(filepath.Join(repos, fmt.Sprintf("rp-r%d.md", i)), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			argv := append(slices.Clone(c.argv), self, "layout", "migrate", "repo", "--to-format", "json", "--execute")
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Dir, cmd.Env = ws, cliEnv(false)
			var stdout bytes.Buffer
			cmd.Stdout = &stdout
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			// The first new file on disk says the publication has begun.
			for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Millisecond) {
				if found, _ := filepath.Glob(filepath.Join(repos, "*.json")); len(found) > 0 {
					break
				}
				if time.Now().After(deadline) {
					_ = cmd.Process.Kill()
					t.Fatal("the migration published nothing in a minute")
				}
			}
			if err := cmd.Process.Signal(c.sig); err != nil {
				t.Fatal(err)
			}
			err := cmd.Wait()
			if c.exit == 0 {
				if json, _ := filepath.Glob(filepath.Join(repos, "*.json")); err != nil || len(json) != n {
					t.Fatalf("ended with %v and %d json files:\n%s", err, len(json), stdout.String())
				}
				return
			}
			var ended *exec.ExitError
			if !errors.As(err, &ended) || ended.ExitCode() != c.exit || !strings.Contains(stdout.String(), `"code": "interrupted"`) {
				t.Fatalf("ended with %v, want exit %d:\n%s", err, c.exit, stdout.String())
			}
			md, _ := filepath.Glob(filepath.Join(repos, "*.md"))
			json, _ := filepath.Glob(filepath.Join(repos, "*.json"))
			left, _ := filepath.Glob(filepath.Join(ws, ".khub", "generated", "migrate-*"))
			if len(md) != n || len(json) != 0 || len(left) != 0 {
				t.Fatalf("%d md, %d json, journals %v", len(md), len(json), left)
			}
			if r := runCLI(t, self, ws, false, "layout", "migrate", "repo", "--to-format", "json"); r.code != 0 {
				t.Fatalf("the next plan: %v", r)
			}
		})
	}
}
