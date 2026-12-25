package integrity

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func leftoverWorkspace(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	base := map[string]string{
		".khub/ontology.yaml": `version: 0.3.0.dev0
name: leftovers
ontology:
  - concept: note
    type: EntityType
    relationships:
      - { name: label, roles: [{ concept: String }], verbalizes: ["{note} has {label}"] }
  - { concept: vendor, type: EntityType }
`,
		".khub/storage.yaml": "storage:\n  note: { layout: file, path: notes }\n  vendor: { layout: collection, format: yaml, path: vendors.yaml }\n",
	}
	for _, set := range []map[string]string{base, files} {
		for name, text := range set {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o666); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

func checked(t *testing.T, root string) *CheckReport {
	t.Helper()
	r, err := Check(root, true, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

const stamped = "created: 2026-01-01\n"

func TestCheckListsUndeclaredKeys(t *testing.T) {
	root := leftoverWorkspace(t, map[string]string{
		"notes/a.md":   "---\ntype: note\n" + stamped + "label: x\nold: 1\nx-mine: 2\nrelated: [b]\n---\n",
		"notes/b.md":   "---\ntype: note\n" + stamped + "old: null\nsources:\n  - { resource: 'https://a.test', grade: A, x-g: 1 }\n  - { resource: 'https://b.test', grade: B }\nsources.grade: A\n---\n",
		"vendors.yaml": "acme:\n  " + stamped + "  title: Acme\n  seats: 3\n  related: [note/a]\n",
	})
	r := checked(t, root)
	want := []UndeclaredKey{
		{Type: "note", Key: "old", Entities: 2, IDs: []string{"note/a", "note/b"}},
		{Type: "note", Key: "sources.grade", Entities: 1, IDs: []string{"note/b"}},
		{Type: "vendor", Key: "seats", Entities: 1, IDs: []string{"vendor/acme"}},
	}
	if !reflect.DeepEqual(r.UndeclaredKeys, want) {
		t.Fatalf("undeclared = %+v", r.UndeclaredKeys)
	}
	if !r.Passed() || len(r.Findings()) != 0 {
		t.Fatalf("a leftover failed the gate: %+v", r.Findings())
	}
}

func TestCheckListsUnknownTypes(t *testing.T) {
	files := map[string]string{
		"notes/a.md":          "---\ntype: note\n" + stamped + "related: [b]\n---\n",
		"notes/b.md":          "---\ntype: note\n" + stamped + "---\n",
		"README.md":           "# no type\n",
		"docs/plain.md":       "---\ntitle: no type\n---\n",
		"docs/index.md":       "---\ntype: post\n---\n",
		"docs/list.md":        "---\ntype: [post]\n---\n",
		"docs/empty.md":       "---\ntype: ''\n---\n",
		".github/x.md":        "---\ntype: post\n---\n",
		"node_modules/x/a.md": "---\ntype: post\n---\n",
		"skipped/a.md":        "---\ntype: post\n---\n",
		".khub/ignore":        "skipped/\n",
		"data.yaml":           "type: post\n",
		"memos/one.md":        "---\ntype: memo\n---\n",
	}
	for i := range 12 {
		files[fmt.Sprintf("blog/p%02d.md", i)] = "---\ntype: post\n---\n"
	}
	r := checked(t, leftoverWorkspace(t, files))
	if len(r.UnknownTypes) != 2 || r.UnknownTypes[0].Type != "memo" || r.UnknownTypes[1].Type != "post" {
		t.Fatalf("unknown = %+v", r.UnknownTypes)
	}
	post := r.UnknownTypes[1]
	if post.Files != 12 || len(post.Paths) != 10 || post.Paths[0] != "blog/p00.md" {
		t.Fatalf("post = %+v", post)
	}
	if !r.Passed() {
		t.Fatal("an unknown type outside every layout failed the gate")
	}

	// Inside a layout the same file or row is a stray, which fails the gate.
	// The bucket adds the type it names.
	r = checked(t, leftoverWorkspace(t, map[string]string{
		"notes/a.md":   "---\ntype: memo\n---\n",
		"notes/b.md":   "---\ntitle: no type\n---\n",
		"notes/c.md":   "---\ntype: vendor\n---\n",
		"vendors.yaml": "acme:\n  type: memo\n",
	}))
	if want := []UnknownType{{Type: "memo", Files: 2, Paths: []string{"notes/a.md", "vendors.yaml#acme"}}}; !reflect.DeepEqual(r.UnknownTypes, want) {
		t.Fatalf("unknown = %+v", r.UnknownTypes)
	}
}
