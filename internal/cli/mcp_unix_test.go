//go:build unix

package cli

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"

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
