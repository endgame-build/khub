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

// The Finder's file and git's placeholder refuse no move. One in a folder that
// moves goes along, and one with nowhere to go stays where it is.
func TestPlaceholdersStayInPlace(t *testing.T) {
	jsonl := layout.Target{Layout: "collection", Format: "jsonl"}
	for _, c := range []struct {
		name, typ, file, at string // at is where the file is after the move
		target              layout.Target
	}{
		{"beside files", "note", "notes/", "notes/", layout.Target{Path: "n2"}},
		{"files to a collection", "note", "notes/", "notes/", jsonl},
		{"beside folders", "dossier", "dossiers/", "dossiers/", layout.Target{Path: "d2"}},
		{"folder to file", "dossier", "dossiers/rich-dossier/", "dossiers/rich-dossier/", layout.Target{Layout: "file"}},
		{"in a folder that moves", "dossier", "dossiers/rich-dossier/", "d2/rich-dossier/", layout.Target{Path: "d2"}},
	} {
		for _, name := range []string{".DS_Store", ".gitkeep"} {
			t.Run(c.name+"/"+name, func(t *testing.T) {
				t.Parallel()
				root := newWS(t)
				put(t, root, c.file+name, "kept")
				migrate(t, root, c.typ, c.target)
				if got := read(t, root, c.at+name); got != "kept" {
					t.Fatalf("%s = %q", c.at+name, got)
				}
			})
		}
	}
	// One is at the destination already: neither is overwritten.
	root := newWS(t)
	put(t, root, "dossiers/rich-dossier/.DS_Store", "from")
	put(t, root, "d2/rich-dossier/.DS_Store", "to")
	if p := migrate(t, root, "dossier", layout.Target{Path: "d2"}); len(p.Attachments) != 0 {
		t.Fatalf("attachments = %v", p.Attachments)
	}
	if got := read(t, root, "dossiers/rich-dossier/.DS_Store") + read(t, root, "d2/rich-dossier/.DS_Store"); got != "fromto" {
		t.Fatalf("the two files hold %q", got)
	}
}

// A directory the move creates in place of another takes its permissions, one
// that denies writes included. A directory that exists keeps its own.
func TestFoldersKeepTheirModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a Windows directory has no permission bits")
	}
	root := dossierWithFiles(t)
	chmod := func(rel string, mode os.FileMode) {
		t.Helper()
		if err := os.Chmod(filepath.Join(root, rel), mode); err != nil {
			t.Fatal(err)
		}
	}
	mode := func(rel string) os.FileMode {
		t.Helper()
		info, err := os.Stat(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return info.Mode().Perm()
	}
	chmod("dossiers/rich-dossier/scans/2026", 0o700)
	chmod("dossiers/rich-dossier/inbox", 0o500)
	chmod("dossiers/rich-dossier", 0o750)
	chmod("dossiers", 0o711)
	migrate(t, root, "dossier", layout.Target{Path: "archive/dossiers"})
	for rel, want := range map[string]os.FileMode{
		"": 0o711, "/rich-dossier": 0o750, "/rich-dossier/scans/2026": 0o700, "/rich-dossier/inbox": 0o500,
	} {
		if got := mode("archive/dossiers" + rel); got != want {
			t.Errorf("archive/dossiers%s = %o, want %o", rel, got, want)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "d3"), 0o700); err != nil {
		t.Fatal(err)
	}
	migrate(t, root, "dossier", layout.Target{Path: "d3"})
	if mode("d3") != 0o700 || mode("d3/rich-dossier") != 0o750 {
		t.Fatalf("d3 = %o, d3/rich-dossier = %o", mode("d3"), mode("d3/rich-dossier"))
	}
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
		refusesNaming(t, root, "work/plain-note/a.png")
		refusesNaming(t, root, "work/plain-note/img/deep/a.png")
	})
	// The other type keeps a plain storage directory inside the folder: what
	// lies there is its own, with an entity in it or none.
	t.Run("holds another type's storage", func(t *testing.T) {
		root := setup(t, "work/{slug}/spec.md", "work/plain-note/cards")
		put(t, root, "work/plain-note/spec.md", note)
		put(t, root, "work/plain-note/cards/how-to.txt", "x")
		p, err := layout.Migrate(root, "note", folder, layout.Options{})
		if err != nil || len(p.Attachments) != 0 {
			t.Fatalf("no entity there: %+v %v", p, err)
		}
		put(t, root, "work/plain-note/cards/c.json", "{\"type\": \"card\", \"title\": \"C\", \"created\": \"2026-01-15\"}\n")
		if p, err := layout.Migrate(root, "note", folder, layout.Options{}); err != nil || len(p.Attachments) != 0 {
			t.Fatalf("one entity there: %+v %v", p, err)
		}
		refusesNaming(t, root, "work/plain-note/docs/d.txt")
		migrate(t, root, "note", folder)
		read(t, root, "work/plain-note/cards/how-to.txt")
	})
	t.Run("holds another type's folders", func(t *testing.T) {
		root := setup(t, "work/{slug}/spec.md", "work/{area}/cards/{slug}/card.json")
		put(t, root, "work/plain-note/spec.md", note)
		put(t, root, "work/plain-note/cards/c/card.json", "{\"type\": \"card\", \"title\": \"C\", \"created\": \"2026-01-15\", \"area\": \"plain-note\"}\n")
		put(t, root, "work/plain-note/cards/c/a.png", "x")
		refusesNaming(t, root, "work/plain-note/docs/d.txt")
		migrate(t, root, "note", folder)
		read(t, root, "work/plain-note/cards/c/a.png")
	})
}

// refusesNaming puts a file in the workspace, wants the move of note to kb/ to
// refuse and name it alone, and takes it away again.
func refusesNaming(t *testing.T, root, rel string) {
	t.Helper()
	put(t, root, rel, "x")
	err := layoutErr(root, "note", layout.Target{Layout: "folder", Path: "kb"})
	refuses(t, err, "migrate_unclean")
	if !strings.Contains(err.Error(), "1 file(s)") || !strings.Contains(err.Error(), rel) {
		t.Fatalf("the refusal does not name %s alone: %v", rel, err)
	}
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}
