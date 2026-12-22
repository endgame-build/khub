//go:build unix

package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
)

// The parity runner keeps stdin off its terminal, so what `khub mcp` does with
// a terminal on either stream is held here.
func TestMcpAtATerminal(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", "build-hub", ".", "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	master, terminal, err := pty.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer terminal.Close()

	var stdout, stderr bytes.Buffer
	refused := exec.Command(self, "mcp")
	refused.Dir, refused.Env = ws, cliEnv(false)
	refused.Stdin, refused.Stdout, refused.Stderr = terminal, &stdout, &stderr
	_ = refused.Run()
	const want = "khub mcp speaks JSON-RPC over a pipe and an MCP host starts it; stdin is a terminal. " +
		"Add `khub -C <path> mcp` to the host's configuration\n"
	if code := refused.ProcessState.ExitCode(); code != 2 || stdout.Len() != 0 || stderr.String() != want {
		t.Errorf("a terminal on stdin: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}

	piped := exec.Command(self, "mcp")
	piped.Dir, piped.Env = ws, cliEnv(false)
	piped.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + mcpMeta + "}}\n")
	piped.Stdout = terminal
	if err := piped.Start(); err != nil {
		t.Fatal(err)
	}
	const head = `{"jsonrpc":"2.0","id":1,"result":`
	answer := make([]byte, len(head))
	if _, err := io.ReadFull(master, answer); err != nil || string(answer) != head {
		t.Errorf("a terminal on stdout: read %q, %v", answer, err)
	}
	go func() { _, _ = io.Copy(io.Discard, master) }()
	if err := piped.Wait(); err != nil {
		t.Errorf("a terminal on stdout: %v", err)
	}
}

// fakeKhub is a server's call runner over a shell script in place of khub.
func fakeKhub(t *testing.T, slots int, script string) (mcpCalls, mcpTool) {
	t.Helper()
	exe := filepath.Join(t.TempDir(), "khub")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	return mcpCalls{exe: exe, ws: t.TempDir(), slots: make(chan struct{}, slots)}, mcpTools(newRoot())[0]
}

// No more calls run at once than there are slots, and the rest wait their turn.
func TestMcpRunsAFewCallsAtOnce(t *testing.T) {
	calls, tool := fakeKhub(t, 3, "mkdir run.$$; ls -d run.* | wc -l >> seen; sleep 0.2; rmdir run.$$; echo '{}'\n")
	var all sync.WaitGroup
	for range 12 {
		all.Go(func() {
			if res := calls.run(t.Context(), tool, nil); res.Failed {
				t.Errorf("a queued call failed: %v", res.Notes)
			}
		})
	}
	all.Wait()
	seen, err := os.ReadFile(filepath.Join(calls.ws, "seen"))
	if err != nil {
		t.Fatal(err)
	}
	ran, most := 0, 0
	for count := range strings.FieldsSeq(string(seen)) {
		n, err := strconv.Atoi(count)
		if err != nil {
			t.Fatal(err)
		}
		ran, most = ran+1, max(most, n)
	}
	if ran != 12 || most != 3 {
		t.Errorf("%d calls ran, at most %d at once; want 12 and 3", ran, most)
	}
}

// A call cancelled while it waits for a slot never starts khub.
func TestMcpCancelsAQueuedCall(t *testing.T) {
	calls, tool := fakeKhub(t, 1, "touch ran; echo '{}'\n")
	calls.slots <- struct{}{}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if res := calls.run(ctx, tool, nil); !res.Failed {
		t.Error("the cancelled call has an answer")
	}
	if _, err := os.Stat(filepath.Join(calls.ws, "ran")); err == nil {
		t.Error("the cancelled call ran")
	}
}

// khub is stopped as soon as it passes the limit, however much it would print.
func TestMcpStopsAnEndlessAnswer(t *testing.T) {
	calls, tool := fakeKhub(t, 1, "exec yes\n")
	res := calls.run(t.Context(), tool, nil)
	if !res.Failed || !strings.Contains(res.JSON, `"answer_too_large"`) {
		t.Errorf("an endless answer: %+v", res.Notes)
	}
}

// The refusal says to leave out an option that made the answer larger, when the
// call gave it.
func TestMcpSaysWhatToLeaveOut(t *testing.T) {
	calls, _ := fakeKhub(t, 1, "exec yes\n")
	tools := mcpTools(newRoot())
	check := tools[slices.IndexFunc(tools, func(tool mcpTool) bool { return tool.name == "khub_check" })]
	for args, want := range map[string]bool{`{"mentions":true}`: true, `{"mentions":false}`: false, `{}`: false} {
		got := calls.run(t.Context(), check, []byte(args)).JSON
		if !strings.Contains(got, `"answer_too_large"`) || strings.Contains(got, "; leave out mentions") != want {
			t.Errorf("%s is refused with %s", args, got)
		}
	}
}

// Each signal that ends the server ends the git a call started, and the server
// waits for that before it exits.
func TestMcpStopsGitWhenItStops(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", "build-hub", ".", "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		bin := t.TempDir()
		pidFile := filepath.Join(bin, "pid")
		script := "#!/bin/sh\necho $$ > '" + pidFile + ".new'; mv '" + pidFile + ".new' '" + pidFile + "'; exec sleep 60\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(self, "mcp")
		cmd.Dir, cmd.Env = ws, append(cliEnv(false), "PATH="+bin+":"+os.Getenv("PATH"))
		stdin, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"khub_recent",%s}}`+"\n", mcpMeta)
		pid := 0
		for deadline := time.Now().Add(20 * time.Second); pid == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			text, _ := os.ReadFile(pidFile)
			pid, _ = strconv.Atoi(strings.TrimSpace(string(text)))
		}
		if pid == 0 {
			_ = cmd.Process.Kill()
			t.Fatal("the call started no git")
		}
		if err := cmd.Process.Signal(signal); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Wait(); err != nil {
			t.Errorf("%v: the server ended with %v", signal, err)
		}
		// Whoever adopts the killed process reaps it a moment later.
		gone := false
		for deadline := time.Now().Add(5 * time.Second); !gone && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			gone = errors.Is(syscall.Kill(pid, 0), syscall.ESRCH)
		}
		if !gone {
			t.Errorf("%v: git outlived the server", signal)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
}
