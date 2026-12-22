package layout_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/layout"
)

// dossierWithFiles is a workspace whose folder type holds two files the scan
// does not read, one of them two directories deep, and an empty directory.
func dossierWithFiles(t *testing.T) string {
	t.Helper()
	root := newWS(t)
	put(t, root, "dossiers/rich-dossier/contract.docx", "binary\x00\r\n")
	put(t, root, "dossiers/rich-dossier/scans/2026/run.sh", "#!/bin/sh\n")
	if err := os.Chmod(filepath.Join(root, "dossiers/rich-dossier/scans/2026/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "dossiers/rich-dossier/inbox"), 0o777); err != nil {
		t.Fatal(err)
	}
	return root
}

// A folder that moves takes every file in it, bytes and mode, and nothing of
// the old folder is left. The dry run lists the same files.
func TestFolderMoveTakesItsFiles(t *testing.T) {
	for _, format := range []string{"md", "json"} {
		t.Run(format, func(t *testing.T) {
			root := dossierWithFiles(t)
			target := layout.Target{Path: "archive/dossiers", Format: format}
			want := []layout.Attachment{
				{From: "dossiers/rich-dossier/contract.docx", To: "archive/dossiers/rich-dossier/contract.docx"},
				{From: "dossiers/rich-dossier/scans/2026/run.sh", To: "archive/dossiers/rich-dossier/scans/2026/run.sh"},
			}
			dry, err := layout.Migrate(root, "dossier", target, layout.Options{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(dry.Attachments, want) {
				t.Fatalf("attachments = %v", dry.Attachments)
			}
			if p := migrate(t, root, "dossier", target); !slices.Equal(p.Attachments, want) {
				t.Fatalf("attachments = %v", p.Attachments)
			}
			if got := read(t, root, want[0].To); got != "binary\x00\r\n" {
				t.Fatalf("contract = %q", got)
			}
			info, err := os.Stat(filepath.Join(root, want[1].To))
			if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o755 {
				t.Fatalf("run.sh: %v %v", info, err)
			}
			if info, err := os.Stat(filepath.Join(root, "archive/dossiers/rich-dossier/inbox")); err != nil || !info.IsDir() {
				t.Fatalf("the empty directory did not move: %v", err)
			}
			if _, err := os.Stat(filepath.Join(root, "dossiers")); !os.IsNotExist(err) {
				t.Fatalf("dossiers/ is still there: %v", err)
			}
		})
	}
}

// Changing the format in place moves no folder, so its files are no part of
// the plan.
func TestFolderFormatChangeLeavesItsFiles(t *testing.T) {
	root := dossierWithFiles(t)
	if p := migrate(t, root, "dossier", layout.Target{Format: "json"}); len(p.Attachments) != 0 {
		t.Fatalf("attachments = %v", p.Attachments)
	}
	read(t, root, "dossiers/rich-dossier/contract.docx")
	read(t, root, "dossiers/rich-dossier/scans/2026/run.sh")
}

// A file with no entity folder to move with refuses the move and is named.
func TestRefusesToLeaveAFileBehind(t *testing.T) {
	jsonl := layout.Target{Layout: "collection", Format: "jsonl"}
	for _, c := range []struct {
		name, typ, file string
		target          layout.Target
	}{
		{"folder to file", "dossier", "dossiers/rich-dossier/contract.docx", layout.Target{Layout: "file"}},
		{"folder to file elsewhere", "dossier", "dossiers/rich-dossier/contract.docx", layout.Target{Layout: "file", Path: "d2"}},
		{"folder to collection", "dossier", "dossiers/rich-dossier/scans/a.pdf", jsonl},
		{"beside the folders", "dossier", "dossiers/README.txt", layout.Target{Path: "d2"}},
		{"a folder with no entity", "dossier", "dossiers/lost/notes.txt", layout.Target{Path: "d2"}},
		{"files to another path", "note", "notes/diagram.png", layout.Target{Path: "n2"}},
		{"files to a collection", "note", "notes/img/diagram.png", jsonl},
		{"files to folders elsewhere", "note", "notes/diagram.png", layout.Target{Layout: "folder", Path: "n2"}},
		{"a repository", "dossier", "dossiers/rich-dossier/src/.git/HEAD", layout.Target{Path: "d2"}},
		{"the entity's own new name", "dossier", "dossiers/rich-dossier/_index.json", layout.Target{Path: "d2", Format: "json"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			root := newWS(t)
			put(t, root, c.file, "x")
			before := tree(t, root)
			_, err := layout.Migrate(root, c.typ, c.target, layout.Options{Execute: true})
			code := "migrate_unclean"
			if strings.HasSuffix(c.file, "_index.json") {
				code = "migrate_target_exists"
			}
			refuses(t, err, code)
			if want, _, _ := strings.Cut(c.file, "/HEAD"); !strings.Contains(err.Error(), want) {
				t.Fatalf("the refusal does not name %s: %v", want, err)
			}
			after := tree(t, root)
			for rel, data := range before {
				if after[rel] != data {
					t.Fatalf("%s changed by a refused move", rel)
				}
			}
		})
	}
	// Where the storage directory stays, so does a file in it.
	root := newWS(t)
	put(t, root, "notes/diagram.png", "x")
	migrate(t, root, "note", layout.Target{Format: "json"})
	migrate(t, root, "note", layout.Target{Layout: "folder"})
	read(t, root, "notes/diagram.png")
}

func TestRefusesASymlinkInAFolder(t *testing.T) {
	root := newWS(t)
	if err := os.Symlink("_index.md", filepath.Join(root, "dossiers", "rich-dossier", "latest")); err != nil {
		t.Skipf("symlinks: %v", err)
	}
	err := layoutErr(root, "dossier", layout.Target{Path: "d2"})
	refuses(t, err, "migrate_unclean")
	if !strings.Contains(err.Error(), "dossiers/rich-dossier/latest (a symlink)") {
		t.Fatalf("message: %v", err)
	}
}

// A template that names a directory after the entity gives it a folder. One
// that two types share, or that groups entities, is nobody's folder.
func TestTemplatedSourceAndItsFiles(t *testing.T) {
	setup := func(t *testing.T, notes, cards string) string {
		root := newWS(t)
		p := filepath.Join(root, ".khub", "storage.yaml")
		text, _ := os.ReadFile(p)
		s := strings.Replace(string(text), "    path: notes\n", "    path: "+notes+"\n", 1)
		if cards != "" {
			s = strings.Replace(s, "    path: cards\n", "    path: "+cards+"\n", 1)
		}
		if s == string(text) {
			t.Fatalf("storage.yaml shape:\n%s", text)
		}
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(root, "notes")); err != nil {
			t.Fatal(err)
		}
		return root
	}
	const note = "---\ntype: note\ntitle: N\ncreated: 2026-01-15\n---\n"
	folder := layout.Target{Layout: "folder", Path: "kb"}
	// note/plain-note is a link target of every rich entity.
	t.Run("own folder", func(t *testing.T) {
		root := setup(t, "work/{slug}/spec.md", "")
		put(t, root, "work/plain-note/spec.md", note)
		put(t, root, "work/plain-note/img/a.png", "x")
		put(t, root, "work/unrelated.txt", "x")
		p := migrate(t, root, "note", folder)
		if want := []layout.Attachment{{From: "work/plain-note/img/a.png", To: "kb/plain-note/img/a.png"}}; !slices.Equal(p.Attachments, want) {
			t.Fatalf("attachments = %v", p.Attachments)
		}
		read(t, root, "work/unrelated.txt")
	})
	t.Run("grouping directory", func(t *testing.T) {
		root := setup(t, "work/{area}/{slug}.md", "")
		put(t, root, "work/x/plain-note.md", strings.Replace(note, "title", "area: x\ntitle", 1))
		put(t, root, "work/x/a.png", "x")
		err := layoutErr(root, "note", folder)
		refuses(t, err, "migrate_unclean")
		if !strings.Contains(err.Error(), "work/x/a.png") {
			t.Fatalf("message: %v", err)
		}
	})
	t.Run("shared with another type", func(t *testing.T) {
		root := setup(t, "work/{slug}/spec.md", "work/{slug}/plan.json")
		put(t, root, "work/plain-note/spec.md", note)
		put(t, root, "work/plain-note/plan.json", "{\"type\": \"card\", \"title\": \"C\", \"created\": \"2026-01-15\"}\n")
		if p, err := layout.Migrate(root, "note", folder, layout.Options{}); err != nil || len(p.Attachments) != 0 {
			t.Fatalf("the other type's entity is no attachment: %+v %v", p, err)
		}
		put(t, root, "work/plain-note/a.png", "x")
		refuses(t, layoutErr(root, "note", folder), "migrate_unclean")
	})
}
