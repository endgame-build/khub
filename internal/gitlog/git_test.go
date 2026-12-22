package gitlog

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// trap is a program that records that it ran.
type trap struct{ program, marker string }

func newTrap(t *testing.T) trap {
	t.Helper()
	dir := t.TempDir()
	p := trap{program: filepath.ToSlash(filepath.Join(dir, "program")), marker: filepath.ToSlash(filepath.Join(dir, "ran"))}
	script := "#!/bin/sh\necho ran >> '" + p.marker + "'\nexit 1\n"
	if err := os.WriteFile(p.program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p trap) sprung() bool {
	_, err := os.Stat(p.marker)
	_ = os.Remove(p.marker)
	return err == nil
}

// signedHistory is a repository of two commits over a.md and b.md, both
// carrying a signature no one can check.
func signedHistory(t *testing.T) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	gitIn(t, root, "init", "-q")
	parent := ""
	for _, text := range []string{"one\n", "two\n"} {
		for _, name := range []string{"a.md", "b.md"} {
			if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		gitIn(t, root, "add", "-A")
		tree := strings.TrimSpace(gitIn(t, root, "write-tree"))
		commit := "tree " + tree + "\n" + parent +
			"author T <t@example.com> 1767225600 +0000\ncommitter T <t@example.com> 1767225600 +0000\n" +
			"gpgsig -----BEGIN PGP SIGNATURE-----\n \n AAAA\n -----END PGP SIGNATURE-----\n\n" + text
		cmd := exec.Command("git", "-C", root, "hash-object", "-t", "commit", "-w", "--stdin")
		cmd.Stdin = strings.NewReader(commit)
		sha, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		id := strings.TrimSpace(string(sha))
		gitIn(t, root, "update-ref", "HEAD", id)
		parent = "parent " + id + "\n"
	}
	return root
}

// configure names program in every setting through which git runs one.
func configure(t *testing.T, root string, program string) {
	t.Helper()
	hooks := t.TempDir()
	text, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	for _, hook := range []string{"post-index-change", "reference-transaction", "pre-commit"} {
		if err := os.WriteFile(filepath.Join(hooks, hook), text, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, setting := range [][2]string{
		{"log.showSignature", "true"}, {"gpg.program", program}, {"gpg.ssh.program", program}, {"gpg.x509.program", program},
		{"core.fsmonitor", program}, {"core.hooksPath", filepath.ToSlash(hooks)},
		{"core.pager", program}, {"pager.log", program}, {"core.editor", program}, {"core.askPass", program},
		{"diff.external", program}, {"diff.trap.command", program}, {"diff.trap.textconv", program},
		{"filter.trap.clean", program}, {"filter.trap.smudge", program},
		{"core.sshCommand", program}, {"credential.helper", program}, {"remote.origin.uploadpack", program},
		{"core.gitProxy", program}, {"core.alternateRefsCommand", program},
	} {
		gitIn(t, root, "config", "--file", filepath.Join(gitDir(root), "config"), setting[0], setting[1])
	}
	if err := os.WriteFile(filepath.Join(gitDir(root), "info", "attributes"), []byte("* diff=trap filter=trap\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func gitDir(root string) string {
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		return filepath.Join(root, ".git")
	}
	return root
}

// readEverything calls every read this package offers.
func readEverything(t *testing.T, root string) map[string]Dates {
	t.Helper()
	if _, err := HasGitHistory(root); err != nil {
		t.Fatal(err)
	}
	if _, err := Probe(root); err != nil {
		t.Fatal(err)
	}
	dates, err := CommitDates(root, []DateRequest{{Path: "a.md", First: true, Last: true}, {Path: "b.md", Last: true}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := LastCommitDate(root, "a.md"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FirstCommitDate(root, "a.md"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := FileVersions(root, "a.md", 10); err != nil {
		t.Fatal(err)
	}
	return dates
}

// A read runs no program that the repository's configuration names, and a
// config that shows signatures changes no date.
func TestReadsRunNoConfiguredProgram(t *testing.T) {
	root := signedHistory(t)
	want := readEverything(t, root)
	if want["a.md"].Last.IsZero() || want["a.md"].First.IsZero() {
		t.Fatalf("the history gives no dates: %v", want)
	}
	p := newTrap(t)
	configure(t, root, p.program)
	if _ = exec.Command("git", "-C", root, "log", "-1").Run(); !p.sprung() {
		t.Fatal("a plain git log runs nothing here, so this test proves nothing")
	}
	got := readEverything(t, root)
	if p.sprung() {
		t.Error("a read ran a program the repository's configuration names")
	}
	for path, dates := range want {
		if got[path] != dates {
			t.Errorf("%s = %v, want %v", path, got[path], dates)
		}
	}
	if versions, _, err := FileVersions(root, "a.md", 10); err != nil || len(versions) != 2 {
		t.Errorf("FileVersions = %d versions, %v; want 2", len(versions), err)
	}
}

// A directory of a clone that looks like a repository is not one. Its config is
// a file the clone delivered, so neither a read nor `verify --commit` uses it.
func TestADirectoryThatLooksLikeARepositoryIsRefused(t *testing.T) {
	source := signedHistory(t)
	p := newTrap(t)
	configure(t, source, p.program)
	outer := t.TempDir()
	gitIn(t, outer, "init", "-q")
	root := filepath.Join(outer, "workspace")
	if err := os.CopyFS(root, os.DirFS(filepath.Join(source, ".git"))); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.md", "b.md"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _ = exec.Command("git", "-C", root, "log", "-1").Run(); !p.sprung() {
		t.Fatal("a plain git log runs nothing here, so this test proves nothing")
	}
	if ok, err := HasGitHistory(root); ok || err != nil {
		t.Errorf("HasGitHistory = %v, %v; want false", ok, err)
	}
	readEverything(t, root)
	if p.sprung() {
		t.Error("a read ran a program named by a file of the clone")
	}

	config := filepath.Join(root, "config")
	gitIn(t, outer, "config", "--file", config, "core.bare", "false")
	gitIn(t, outer, "config", "--file", config, "core.worktree", filepath.ToSlash(root))
	gitIn(t, outer, "config", "--file", config, "user.signingkey", "key")
	var le *errs.Located
	if err := CommitPreflight(root, "a.md", false); !errors.As(err, &le) || le.Code != "commit_refused" {
		t.Errorf("CommitPreflight = %v, want commit_refused", err)
	}
	if p.sprung() {
		t.Error("the commit preflight ran a program named by a file of the clone")
	}
}

// A read fetches nothing, so the objects a partial clone lacks start no
// transport, and the dates they would give are reported as unread.
func TestReadsFetchNothing(t *testing.T) {
	root := signedHistory(t)
	tree := strings.TrimSpace(gitIn(t, root, "rev-parse", "HEAD~1^{tree}"))
	p := newTrap(t)
	configure(t, root, p.program)
	for _, setting := range [][2]string{
		{"core.repositoryFormatVersion", "1"}, {"extensions.partialClone", "origin"},
		{"remote.origin.url", "ssh://localhost/nowhere"}, {"remote.origin.promisor", "true"},
		{"remote.origin.partialCloneFilter", "tree:0"},
	} {
		gitIn(t, root, "config", setting[0], setting[1])
	}
	if err := os.Remove(filepath.Join(root, ".git", "objects", tree[:2], tree[2:])); err != nil {
		t.Fatal(err)
	}
	if _ = exec.Command("git", "-C", root, "-c", "log.showSignature=false", "log", "--", "a.md").Run(); !p.sprung() {
		t.Fatal("a plain git log fetches nothing here, so this test proves nothing")
	}
	dates := readEverything(t, root)
	if p.sprung() {
		t.Error("a read started a fetch")
	}
	if !dates["a.md"].Unread || !dates["b.md"].Unread {
		t.Errorf("dates = %v, want both unread", dates)
	}
}

// git.go is the only file that starts git, so its settings hold for every call.
func TestGitStartsInOnePlace(t *testing.T) {
	launch := regexp.MustCompile(`exec\.(Command|CommandContext|LookPath)\([^)\n]*"git(\.exe)?"`)
	found := 0
	for _, dir := range []string{"../../internal", "../../cmd"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			text, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if n := len(launch.FindAll(text, -1)); n > 0 {
				found += n
				if filepath.Base(path) != "git.go" {
					t.Errorf("%s starts git; go through internal/gitlog/git.go", path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if found != 1 {
		t.Errorf("git is started in %d places, want 1", found)
	}
}

// `verify --commit` starts no file system monitor. The monitor is no rule about
// commits, so khub has no reason to run it.
func TestCommitStartsNoFileSystemMonitor(t *testing.T) {
	root := signedHistory(t)
	p := newTrap(t)
	gitIn(t, root, "config", "core.fsmonitor", p.program)
	if _ = exec.Command("git", "-C", root, "status").Run(); !p.sprung() {
		t.Fatal("a plain git status starts no monitor here, so this test proves nothing")
	}
	if _, code, err := runCommit(root, "status", "--porcelain", "--", "a.md"); err != nil || code != 0 {
		t.Fatalf("status = %d, %v", code, err)
	}
	if p.sprung() {
		t.Error("the commit's status check started the monitor")
	}
}
