package gitlog

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
)

// A repository can carry configuration its reader never wrote, and some git
// settings name a program to run. This file is the only place khub starts git,
// so what it passes holds for every call.

// trusted is what every git call passes. The first setting makes git refuse a
// directory that merely looks like a repository, whose config a clone delivers
// like any other file; git knows it from 2.38. The second starts no file
// system monitor. It is empty because a git before 2.36 runs any other value.
var trusted = []string{
	"-c", "safe.bareRepository=explicit",
	"-c", "core.fsmonitor=",
}

// reading is what a read adds. Checking signatures would run the signature
// program and put its answer into the output khub parses. The rest keeps the
// answer about the one path khub names.
var reading = []string{
	"--no-pager",
	"--literal-pathspecs",
	"-c", "log.showSignature=false",
	"-c", "log.follow=false",
}

// offline keeps git from fetching the objects a partial clone lacks, which
// would run whatever the remote's settings name. A git before 2.45 does not
// know the first entry, and the second leaves it no transport to fetch over: it
// lists the ones allowed, and none can have a slash for a name.
var offline = []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=/"}

// readCommand is git reading root. No program that configuration names runs.
func readCommand(root string, args ...string) *exec.Cmd {
	return readCommandContext(context.Background(), root, args...)
}

// readCommandContext is readCommand, killed when ctx ends.
func readCommandContext(ctx context.Context, root string, args ...string) *exec.Cmd {
	cmd := gitCommand(ctx, root, reading, args)
	cmd.Env = append(os.Environ(), offline...)
	return cmd
}

// commitCommand is git making the commit the user asked for. It runs what `git
// commit` in that repository runs (hooks, filters and the signing program),
// because those are the user's own rules for a commit. GIT_TERMINAL_PROMPT=0
// and an empty stdin leave it nothing to wait for.
func commitCommand(root string, args ...string) *exec.Cmd {
	cmd := gitCommand(context.Background(), root, nil, args)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	return cmd
}

func gitCommand(ctx context.Context, root string, options, args []string) *exec.Cmd {
	argv := append([]string{}, trusted...)
	argv = append(argv, options...)
	argv = append(argv, "-C", root)
	return exec.CommandContext(ctx, "git", append(argv, args...)...)
}

// run is gitlog._git: a git read with text capture, never failing on a
// non-zero exit (Python's check=False). The returned code is the process's
// returncode.
//
// err is non-nil only when the git binary could not be started at all, which
// is where Python raises FileNotFoundError (an OSError, rendered by the CLI
// boundary as code os_error).
func run(root string, args ...string) (stdout string, code int, err error) {
	return runInput(root, "", args...)
}

// runContext is run, stopped when ctx ends; err is then ctx's.
func runContext(ctx context.Context, root string, args ...string) (stdout string, code int, err error) {
	cmd := readCommandContext(ctx, root, args...)
	var out bytes.Buffer
	cmd.Stdout = &out
	code, err = finish(cmd)
	if ctx.Err() != nil {
		return "", 0, ctx.Err()
	}
	return out.String(), code, err
}

// runInput is run with input on stdin.
func runInput(root, input string, args ...string) (stdout string, code int, err error) {
	cmd := readCommand(root, args...)
	cmd.Stdin = strings.NewReader(input)
	var out bytes.Buffer
	cmd.Stdout = &out
	code, err = finish(cmd)
	return out.String(), code, err
}

// runCommit is commitCommand with stderr folded into the output.
func runCommit(root string, args ...string) (output string, code int, err error) {
	cmd := commitCommand(root, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	code, err = finish(cmd)
	return out.String(), code, err
}

// finish runs cmd. err is non-nil only when git could not start.
func finish(cmd *exec.Cmd) (code int, err error) {
	err = cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode(), nil
	}
	return 0, err
}
