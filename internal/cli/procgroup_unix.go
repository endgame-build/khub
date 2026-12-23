//go:build unix

package cli

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// runGroup runs cmd in a process group of its own, so that cancelling its
// context also stops the git it started.
func runGroup(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return killGroup(cmd.Process.Pid) }
	return cmd.Run()
}

// killGroup kills the group until nothing in it is left to signal. Once is not
// enough on macOS, where a process being forked at that moment is missed.
func killGroup(id int) error {
	if err := syscall.Kill(-id, syscall.SIGKILL); err != nil {
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	for range 100 {
		time.Sleep(10 * time.Millisecond)
		if syscall.Kill(-id, syscall.SIGKILL) != nil {
			break
		}
	}
	return nil
}

// isArgsTooLong reports whether err is the system refusing the length of a
// command line.
func isArgsTooLong(err error) bool { return errors.Is(err, syscall.E2BIG) }
