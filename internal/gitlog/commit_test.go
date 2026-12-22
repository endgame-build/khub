package gitlog

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// A signed commit touches only the named file. The preflight refuses without
// a usable signing key (a dry signing probe), and for a file with uncommitted
// changes, so nothing is ever committed unsigned or swept in.
func TestCommitSignedTouchesOnlyItsFile(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not available")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	dir := t.TempDir()
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "config", "user.name", "Test")
	gitIn(t, dir, "config", "user.email", "test@example.com")

	for _, f := range []string{"a.md", "b.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(f+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var le *errs.Located
	if err := CommitPreflight(dir, "a.md", false); !errors.As(err, &le) || le.Code != "commit_refused" ||
		!strings.Contains(le.Message, "no user.signingkey") {
		t.Fatalf("preflight without a key = %v", err)
	}

	key := filepath.Join(t.TempDir(), "key")
	gitIn(t, dir, "config", "gpg.format", "ssh")
	gitIn(t, dir, "config", "user.signingkey", key+".pub")
	if err := CommitPreflight(dir, "a.md", false); !errors.As(err, &le) || le.Code != "commit_refused" ||
		!strings.Contains(le.Message, "could not sign") {
		t.Fatalf("preflight with a missing key file = %v", err)
	}
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	if err := CommitPreflight(dir, "a.md", false); err != nil {
		t.Fatal(err)
	}
	if err := CommitPreflight(dir, "a.md", true); err == nil {
		t.Error("a collection file with uncommitted content passed the preflight")
	}
	sha, err := CommitSigned(dir, "a.md", "verify note/a by human:test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(gitIn(t, dir, "cat-file", "commit", sha), "gpgsig") {
		t.Error("the commit carries no signature")
	}
	if files := strings.TrimSpace(gitIn(t, dir, "show", "--name-only", "--format=", sha)); files != "a.md" {
		t.Errorf("commit touched %q, want a.md alone", files)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.md"), []byte("edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CommitPreflight(dir, "a.md", false); !errors.As(err, &le) || !strings.Contains(le.Message, "uncommitted") {
		t.Errorf("preflight on an edited tracked file = %v", err)
	}
}

const (
	bracketed = "ac[m]e.md"
	sibling   = "acme.md"
)

// signingRepository tracks ac[m]e.md, which as a pattern matches acme.md, and
// signs with a program that needs no key. Its pre-commit hook has the text
// given.
func signingRepository(t *testing.T, hook string) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	root := t.TempDir()
	gitIn(t, root, "init", "-q")
	writeIn(t, root, bracketed, "one\n")
	gitIn(t, root, "add", "-A")
	gitIn(t, root, "-c", "user.name=T", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "one")

	bin := t.TempDir()
	writeIn(t, bin, "sign", "#!/bin/sh\ncat >/dev/null\n"+
		"printf -- '-----BEGIN PGP SIGNATURE-----\\n\\nAAAA\\n-----END PGP SIGNATURE-----\\n'\n"+
		"printf '\\n[GNUPG:] SIG_CREATED \\n' >&2\n")
	writeIn(t, bin, "pre-commit", "#!/bin/sh\n"+hook)
	for _, setting := range [][2]string{
		{"user.name", "T"}, {"user.email", "t@example.com"}, {"user.signingkey", "key"},
		{"gpg.program", filepath.ToSlash(filepath.Join(bin, "sign"))}, {"core.hooksPath", filepath.ToSlash(bin)},
	} {
		gitIn(t, root, "config", setting[0], setting[1])
	}
	return root
}

func writeIn(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
		t.Fatal(err)
	}
}

// The commit holds the file khub names and no other its name would match as a
// pattern. A sibling keeps the state it had, whether the commit succeeds or is
// rolled back.
func TestCommitTakesItsPathLiterally(t *testing.T) {
	for _, setting := range []string{"", "0", "1"} {
		for _, hook := range []string{"exit 0\n", "exit 1\n"} {
			for _, state := range []string{"??", "A "} {
				t.Run("GIT_LITERAL_PATHSPECS="+setting+" "+hook[:6]+" "+state, func(t *testing.T) {
					root := signingRepository(t, hook)
					writeIn(t, root, sibling, "sibling\n")
					if state == "A " {
						gitIn(t, root, "add", "--", sibling)
					}
					t.Setenv("GIT_LITERAL_PATHSPECS", setting)
					if err := CommitPreflight(root, bracketed, false); err != nil {
						t.Fatalf("CommitPreflight = %v", err)
					}
					writeIn(t, root, bracketed, "two\n")
					_, err := CommitSigned(root, bracketed, "two")
					want := state + " " + sibling + "\n"
					if hook == "exit 0\n" {
						if err != nil {
							t.Fatalf("CommitSigned = %v", err)
						}
						if got := gitIn(t, root, "show", "--format=", "--name-only", "HEAD"); got != bracketed+"\n" {
							t.Errorf("the commit holds %q, want %s alone", got, bracketed)
						}
					} else {
						var le *errs.Located
						if !errors.As(err, &le) || le.Code != "commit_refused" {
							t.Fatalf("CommitSigned = %v, want commit_refused", err)
						}
						want = " M " + bracketed + "\n" + want
					}
					if got := gitIn(t, root, "status", "--porcelain"); got != want {
						t.Errorf("status = %q, want %q", got, want)
					}
				})
			}
		}
	}
}

// A change to the file refuses the commit, and a change to a sibling its name
// would match does not.
func TestCommitPreflightChecksTheOneFile(t *testing.T) {
	for _, setting := range []string{"", "1"} {
		root := signingRepository(t, "exit 0\n")
		t.Setenv("GIT_LITERAL_PATHSPECS", setting)
		writeIn(t, root, sibling, "sibling\n")
		gitIn(t, root, "add", "--", sibling)
		if err := CommitPreflight(root, bracketed, false); err != nil {
			t.Errorf("GIT_LITERAL_PATHSPECS=%s: a staged sibling refuses the commit: %v", setting, err)
		}
		writeIn(t, root, bracketed, "changed\n")
		var le *errs.Located
		if err := CommitPreflight(root, bracketed, false); !errors.As(err, &le) || le.Code != "commit_refused" {
			t.Errorf("GIT_LITERAL_PATHSPECS=%s: CommitPreflight = %v, want commit_refused", setting, err)
		}
	}
}

// A repository's directory name may end with a space.
func TestCommitPreflightUnderASpacedDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows drops a trailing space")
	}
	root := signingRepository(t, "exit 0\n")
	spaced := root + " "
	if err := os.Rename(root, spaced); err != nil {
		t.Fatal(err)
	}
	if err := CommitPreflight(spaced, bracketed, false); err != nil {
		t.Error(err)
	}
}

// khub's own choice of literal paths stays out of the environment a hook sees,
// where it would change what the hook's `git add '*.md'` means.
func TestCommitLeavesTheHooksPathspecsAlone(t *testing.T) {
	root := signingRepository(t, "test -z \"$GIT_LITERAL_PATHSPECS\" && git add 'more*'\n")
	writeIn(t, root, "more.txt", "more\n")
	writeIn(t, root, bracketed, "two\n")
	if _, err := CommitSigned(root, bracketed, "two"); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, root, "show", "--format=", "--name-only", "HEAD"); got != bracketed+"\nmore.txt\n" {
		t.Errorf("the commit holds %q, want the hook's more.txt too", got)
	}
}
