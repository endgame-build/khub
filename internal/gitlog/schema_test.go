package gitlog

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

func refusedAt(t *testing.T, root, ref, code string) string {
	t.Helper()
	_, _, err := SchemaAt(root, ref)
	var l *errs.Located
	if !errors.As(err, &l) || l.Code != code {
		t.Fatalf("SchemaAt(%q) = %v, want %s", ref, err, code)
	}
	if strings.Contains(l.Message, os.TempDir()) || strings.Contains(l.Message, "khub-schema-") {
		t.Errorf("the message names a scratch path: %s", l.Message)
	}
	return l.Message
}

func TestSchemaAt(t *testing.T) {
	repo := t.TempDir()
	gitInit(t, repo)
	writeRaw(t, repo, "README.md", "# before khub\n")
	commit(t, repo, "before", "")
	root := filepath.Join(repo, "docs", "kb") // a workspace in a subfolder
	initPreset(t, root, "build-hub")
	commit(t, repo, "init", "")
	git(t, repo, "", "tag", "-a", "v1", "-m", "v1")
	ontology := filepath.Join(root, ".khub", "ontology.yaml")
	writeRaw(t, root, ".khub/ontology.yaml", "ontology:\n  entities:\n    memo: {}\n")
	writeRaw(t, root, ".khub/storage.yaml", "storage: {}\n")
	writeRaw(t, root, ".khub/policy.yaml", "policy: {}\n")
	commit(t, repo, "khub's own vocabulary", "")
	writeRaw(t, root, ".khub/ontology.yaml", "ontology:\n  entities:\n    memo: { attributes: { status: { enum: [open, shut] } } }\n")
	commit(t, repo, "own status", "")
	writeRaw(t, root, ".khub/ontology.yaml", "ontology: [broken\n")
	commit(t, repo, "broken", "")
	if err := os.Remove(ontology); err != nil {
		t.Fatal(err)
	}
	linked := os.Symlink("policy.yaml", ontology) == nil // Windows may not allow it
	if linked {
		commit(t, repo, "link", "")
	}

	resolved, id, err := SchemaAt(root, "v1") // an annotated tag peels to its commit
	if err != nil || !resolved.Types.Has("adr") || id != strings.TrimSpace(gitIn(t, repo, "rev-parse", "v1^{commit}")) {
		t.Fatalf("v1 = %v at %s, %v", resolved, id, err)
	}
	if resolved, _, err = SchemaAt(root, strings.TrimSpace(gitIn(t, repo, "rev-parse", ":/vocabulary"))); err != nil || !resolved.Types.Has("memo") {
		t.Fatalf("khub's own vocabulary: %v", err)
	}
	refusedAt(t, root, "v1~1", "no_schema_at_ref")
	refusedAt(t, repo, "v1", "no_schema_at_ref") // the repository's root is no workspace
	refusedAt(t, root, strings.TrimSpace(gitIn(t, repo, "rev-parse", ":/broken")), "schema_at_ref_unreadable")
	// The advice for a workspace, to upgrade it, does not help with a commit.
	message := refusedAt(t, root, strings.TrimSpace(gitIn(t, repo, "rev-parse", ":/own status")), "schema_at_ref_unreadable")
	if !strings.HasSuffix(message, ". Name a commit made after `khub upgrade` renamed it") {
		t.Fatalf("message = %s", message)
	}
	if linked {
		refusedAt(t, root, "HEAD", "schema_at_ref_unreadable")
	}
	for _, ref := range []string{"nope", "", "-", "--help", "--output=x", "HEAD..v1", "HEAD v1", "a\x00b", "a\nb", "v1:docs"} {
		refusedAt(t, root, ref, "unknown_ref")
	}
	refusedAt(t, freshWS(t), "HEAD", "no_git_repository")
	empty := freshWS(t)
	gitInit(t, empty)
	refusedAt(t, empty, "HEAD", "unknown_ref")
}

// A shallow clone lacks older commits, and a partial one may lack the files of
// a commit it has. Both are named, and neither is fetched.
func TestSchemaAtNamesWhatACloneLacks(t *testing.T) {
	repo := freshWS(t)
	gitInit(t, repo)
	commit(t, repo, "one", "")
	writeRaw(t, repo, "a.md", "x\n")
	commit(t, repo, "two", "")
	shallow := filepath.Join(t.TempDir(), "shallow")
	if out, err := exec.Command("git", "clone", "-q", "--depth", "1", "file://"+filepath.ToSlash(repo), shallow).CombinedOutput(); err != nil {
		t.Skipf("no shallow clone here: %v %s", err, out)
	}
	if _, _, err := SchemaAt(shallow, "HEAD"); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []string{"HEAD~1", strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD~1"))} {
		if msg := refusedAt(t, shallow, ref, "ref_not_fetched"); !strings.Contains(msg, "git fetch --unshallow") {
			t.Errorf("message = %s", msg)
		}
	}

	id := strings.TrimSpace(gitIn(t, repo, "rev-parse", "HEAD:.khub/ontology.yaml"))
	if err := os.Remove(filepath.Join(repo, ".git", "objects", id[:2], id[2:])); err != nil {
		t.Fatal(err)
	}
	refusedAt(t, repo, "HEAD", "ref_not_fetched")
}
