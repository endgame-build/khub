package entity_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect/introspecttest"
	"github.com/endgame-build/khub/internal/query"
	"github.com/endgame-build/khub/internal/retrieve"
	"github.com/endgame-build/khub/internal/trust"
)

// storageCells is one type per place an entity can live: every layout, and
// every format of a file and of a collection.
var storageCells = []string{"flat", "folded", "single", "asyaml", "asjson", "rowsjson", "rowsjsonl", "rowsyaml"}

// revisionWorkspace holds, for every cell, an entity `one` with a body and,
// where the layout allows a second, a sibling `two`.
func revisionWorkspace(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	var types strings.Builder
	for _, cell := range storageCells {
		types.WriteString("    " + cell + ":\n      attributes:\n        stage: {type: text}\n" +
			"      relations:\n        near: {to: any, many: true}\n")
	}
	auditWrite(t, root, ".khub/ontology.yaml",
		introspecttest.Layers(t, "ontology:\n  entities:\n"+types.String())["ontology.yaml"])
	auditWrite(t, root, ".khub/config.yaml", "preset: audit\nversion: 1\n")
	auditWrite(t, root, ".khub/storage.yaml", `storage:
  folded: {layout: folder}
  single: {layout: singleton, path: single.md}
  asyaml: {layout: file, format: yaml}
  asjson: {layout: file, format: json}
  rowsjson: {layout: collection, path: rows.json}
  rowsjsonl: {layout: collection, path: rows.jsonl}
  rowsyaml: {layout: collection, path: rows.yaml}
`)
	for _, cell := range storageCells {
		for _, slug := range []string{"one", "two"} {
			opts := entity.CreateOpts{ID: slug, Fields: auditFields("stage", "raw"), Body: "first " + slug}
			if cell == "single" {
				if slug == "two" {
					continue
				}
				opts.ID = ""
			}
			if _, err := entity.Create(root, cell, opts); err != nil {
				t.Fatalf("%s: %v", cell, err)
			}
		}
	}
	return root
}

func cellID(cell string) string {
	if cell == "single" {
		return "single/single"
	}
	return cell + "/one"
}

func revisionOf(t *testing.T, root, id string) string {
	t.Helper()
	view, err := entity.Get(root, id, false)
	if err != nil {
		t.Fatal(err)
	}
	if view.Revision == "" {
		t.Fatalf("%s carries no revision", id)
	}
	return view.Revision
}

// tree is every file of the workspace with its bytes.
func tree(t *testing.T, root string) string {
	t.Helper()
	var out strings.Builder
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		out.WriteString(path + "\x00" + string(raw) + "\x00")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The writes a revision guards, each a change to the entity at id.
type guarded func(root, id string, dry bool, ifRevision *string) (revision string, err error)

var guardedWrites = map[string]guarded{
	"edit": func(root, id string, dry bool, rev *string) (string, error) {
		body := "replaced"
		res, err := entity.Update(root, id, entity.UpdateOpts{Body: &body, DryRun: dry, IfRevision: rev})
		if err != nil {
			return "", err
		}
		return res.Revision, nil
	},
	"link": func(root, id string, dry bool, rev *string) (string, error) {
		res, err := entity.Link(root, id, "near", "flat/two", "", dry, rev)
		if err != nil {
			return "", err
		}
		return res.Revision, nil
	},
	"unlink": func(root, id string, dry bool, rev *string) (string, error) {
		res, err := entity.Unlink(root, id, "near", "folded/two", "", dry, rev)
		if err != nil {
			return "", err
		}
		return res.Revision, nil
	},
	"remove": func(root, id string, dry bool, rev *string) (string, error) {
		_, err := entity.Delete(root, id, false, dry, rev)
		return "", err
	},
	"verify": func(root, id string, dry bool, rev *string) (string, error) {
		if dry {
			return "", errNoDryRun
		}
		res, err := entity.Verify(root, id, "human:ana", "", rev, nil)
		if err != nil {
			return "", err
		}
		return res.Revision, nil
	},
}

var errNoDryRun = errors.New("verify has no dry run")

func eachGuardedWrite(t *testing.T, fn func(t *testing.T, root, id, verb string, write guarded)) {
	for _, cell := range storageCells {
		for verb, write := range guardedWrites {
			t.Run(cell+"/"+verb, func(t *testing.T) {
				t.Parallel()
				root := revisionWorkspace(t)
				id := cellID(cell)
				if _, err := entity.Link(root, id, "near", "folded/two", "", false, nil); err != nil {
					t.Fatal(err)
				}
				fn(t, root, id, verb, write)
			})
		}
	}
}

// Another writer's edit after the read refuses the guarded write, dry or real,
// and changes nothing. A tag edit counts, though trust.Rev does not see it.
func TestStaleRevisionRefuses(t *testing.T) {
	eachGuardedWrite(t, func(t *testing.T, root, id, _ string, write guarded) {
		read := revisionOf(t, root, id)
		if _, err := entity.Update(root, id, entity.UpdateOpts{Fields: auditFields("tags", "theirs")}); err != nil {
			t.Fatal(err)
		}
		now, before := revisionOf(t, root, id), tree(t, root)
		if now == read {
			t.Fatal("a tag edit left the revision standing")
		}
		for _, dry := range []bool{true, false} {
			_, err := write(root, id, dry, &read)
			if errors.Is(err, errNoDryRun) {
				continue
			}
			var located *errs.Located
			if !errors.As(err, &located) || located.Code != "concurrent_modification" {
				t.Fatalf("dry=%v: want concurrent_modification, got %v", dry, err)
			}
			if !slices.Equal(located.Expected, []string{now}) {
				t.Errorf("expected = %v, want the current revision %s", located.Expected, now)
			}
			if !strings.Contains(located.Message, "khub get "+id) {
				t.Errorf("the refusal does not name the next call: %s", located.Message)
			}
			if tree(t, root) != before {
				t.Fatalf("dry=%v: a refused write changed the workspace", dry)
			}
		}
	})
}

// The current revision lets the write through, and the result carries the
// revision the next read reports, so the caller goes on without a read.
func TestWriteReturnsTheNextRevision(t *testing.T) {
	eachGuardedWrite(t, func(t *testing.T, root, id, verb string, write guarded) {
		read := revisionOf(t, root, id)
		before := tree(t, root)
		if dry, err := write(root, id, true, &read); !errors.Is(err, errNoDryRun) {
			if err != nil || tree(t, root) != before {
				t.Fatalf("dry run: err=%v, changed=%v", err, tree(t, root) != before)
			}
			if verb != "remove" && dry != read {
				t.Errorf("a dry run reports %s, the stored revision is %s", dry, read)
			}
		}
		next, err := write(root, id, false, &read)
		if err != nil {
			t.Fatal(err)
		}
		if verb == "remove" {
			if _, err := entity.Get(root, id, false); err == nil {
				t.Fatal("the entity is still there")
			}
			return
		}
		if next == read {
			t.Fatal("the write left the revision standing")
		}
		if got := revisionOf(t, root, id); got != next {
			t.Fatalf("the write reported %s, a read says %s", next, got)
		}
		if _, err := entity.Update(root, id, entity.UpdateOpts{Fields: auditFields("stage", "next"), IfRevision: &next}); err != nil {
			t.Fatalf("the returned revision does not carry on: %v", err)
		}
		if _, err := entity.Update(root, id, entity.UpdateOpts{Fields: auditFields("stage", "again"), IfRevision: &read}); err == nil {
			t.Fatal("the token from before the caller's own write still passes")
		}
	})
}

// A write that changes nothing leaves the token good, and says so.
func TestNoOpWriteKeepsTheRevision(t *testing.T) {
	root := revisionWorkspace(t)
	for _, cell := range storageCells {
		id := cellID(cell)
		read := revisionOf(t, root, id)
		res, err := entity.Update(root, id, entity.UpdateOpts{Fields: auditFields("stage", "raw"), IfRevision: &read})
		if err != nil || res.Changed || res.Revision != read {
			t.Errorf("%s: edit = %+v, %v; want unchanged at %s", cell, res, err, read)
		}
		un, err := entity.Unlink(root, id, "near", "folded/two", "", false, &read)
		if err != nil || un.Changed || un.Revision != read {
			t.Errorf("%s: unlink = %+v, %v; want unchanged at %s", cell, un, err, read)
		}
	}
}

// Rows share a file, not a revision.
func TestAnotherRowKeepsTheRevision(t *testing.T) {
	for _, cell := range []string{"rowsjson", "rowsjsonl", "rowsyaml"} {
		t.Run(cell, func(t *testing.T) {
			root := revisionWorkspace(t)
			read := revisionOf(t, root, cell+"/one")
			body := "their body"
			if _, err := entity.Update(root, cell+"/two", entity.UpdateOpts{Body: &body}); err != nil {
				t.Fatal(err)
			}
			if _, err := entity.Create(root, cell, entity.CreateOpts{ID: "three", Fields: auditFields("stage", "raw")}); err != nil {
				t.Fatal(err)
			}
			if _, err := entity.Delete(root, cell+"/two", false, false, nil); err != nil {
				t.Fatal(err)
			}
			if got := revisionOf(t, root, cell+"/one"); got != read {
				t.Fatalf("another row moved the revision: %s to %s", read, got)
			}
			if _, err := entity.Update(root, cell+"/one", entity.UpdateOpts{Body: &body, IfRevision: &read}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The revision is of the file's bytes, so a change no parsed value shows moves
// it, and an empty token never matches.
func TestRevisionIsOfTheStoredBytes(t *testing.T) {
	root := revisionWorkspace(t)
	path := filepath.Join(root, "flat", "one.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{revisionOf(t, root, "flat/one"): "as written"}
	for name, text := range map[string]string{
		"a comment": strings.Replace(string(raw), "stage: raw", "stage: raw  # theirs", 1),
		"CRLF":      strings.ReplaceAll(string(raw), "\n", "\r\n"),
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		rev := revisionOf(t, root, "flat/one")
		if prior, dup := seen[rev]; dup {
			t.Errorf("%s has the revision of the file %s", name, prior)
		}
		seen[rev] = name
	}
	empty := ""
	if _, err := entity.Update(root, "flat/one", entity.UpdateOpts{Fields: auditFields("stage", "x"), IfRevision: &empty}); err == nil {
		t.Fatal("an empty token passed as if none was given")
	}
}

// Every read that carries a revision names the one `get` does.
func TestReadsAgreeOnTheRevision(t *testing.T) {
	root := revisionWorkspace(t)
	matches, err := query.Query(root, query.Filters{}, time.Now())
	if err != nil || len(matches) == 0 {
		t.Fatalf("query: %d rows, %v", len(matches), err)
	}
	ids := []string{}
	for _, m := range matches {
		id := m.Type + "/" + m.Slug
		ids = append(ids, id)
		got, err := m.Revision()
		if want := revisionOf(t, root, id); err != nil || got != want {
			t.Errorf("query: %s at %q (%v), get says %s", id, got, err, want)
		}
	}
	res, err := retrieve.Retrieve(root, retrieve.Options{IDs: ids})
	if err != nil || len(res.Records) != len(ids) {
		t.Fatalf("retrieve: %v", err)
	}
	for _, r := range res.Records {
		if want := revisionOf(t, root, r.Node.ID()); r.View.Revision != want {
			t.Errorf("retrieve: %s at %q, get says %s", r.Node.ID(), r.View.Revision, want)
		}
	}
}

// add returns the revision of what it wrote; its dry run wrote nothing to name.
func TestCreateReturnsTheRevision(t *testing.T) {
	root := revisionWorkspace(t)
	for _, cell := range storageCells {
		if cell == "single" {
			if _, err := entity.Delete(root, "single/single", false, false, nil); err != nil {
				t.Fatal(err)
			}
		}
		opts := entity.CreateOpts{ID: "new", Fields: auditFields("stage", "raw", "created", "2025-02-03"), Body: "b", DryRun: true}
		if cell == "single" {
			opts.ID = ""
		}
		dry, err := entity.Create(root, cell, opts)
		if err != nil || dry.Revision != "" {
			t.Fatalf("%s: dry run = %+v, %v", cell, dry, err)
		}
		opts.DryRun = false
		res, err := entity.Create(root, cell, opts)
		if err != nil {
			t.Fatal(err)
		}
		if want := revisionOf(t, root, cell+"/"+res.Slug); res.Revision != want {
			t.Errorf("%s: add says %q, get says %s", cell, res.Revision, want)
		}
	}
}

// A failed --commit restores the file, so the token the caller read holds.
func TestFailedPublishKeepsTheRevision(t *testing.T) {
	root := revisionWorkspace(t)
	read := revisionOf(t, root, "flat/one")
	refused := errors.New("no commit")
	if _, err := entity.Verify(root, "flat/one", "human:ana", "", &read, func(string) error { return refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if got := revisionOf(t, root, "flat/one"); got != read {
		t.Fatalf("revision %s, want %s", got, read)
	}
}

// The content revision a review records is not the token: it skips bookkeeping.
func TestRevisionIsNotTheReviewRev(t *testing.T) {
	if !trust.Bookkeeping("tags") {
		t.Fatal("tags is content now, so TestStaleRevisionRefuses proves less than it says")
	}
}
