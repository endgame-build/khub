package layout_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/layout"
	"github.com/endgame-build/khub/internal/workspace"
)

// Bytes no return trip gives back: the plan names the file for every pair, and
// names no file that does come back.
func TestRewrittenMatchesTheRealRoundTrip(t *testing.T) {
	files := map[string][]string{
		"note": {
			"notes/undeclared-date.md\x00---\ntype: note\ntitle: D\ncreated: 2026-01-15\nseen: 2026-03-04\n---\nBody.\n",
			"notes/plain.md\x00---\ntype: note\ntitle: P\ncreated: 2026-01-15\nseen: later\n---\nBody.\n",
			"notes/slugged.md\x00---\ntype: note\ntitle: S\ncreated: 2026-01-15\nslug: slugged\n---\nBody.\n",
			"notes/crlf.md\x00---\r\ntype: note\r\ntitle: C\r\ncreated: 2026-01-15\r\n---\r\nBody.\r\n",
		},
		"card": {
			"cards/spaced.json\x00{\n  \"type\": \"card\",\n  \"title\": \"S\",\n  \"created\": \"2026-01-15\",\n  \"body\": \"\\n\\n    indented code\\ntext  \\n\\n\\n\"\n}\n",
			"cards/datelike.json\x00{\n  \"type\": \"card\",\n  \"title\": \"D\",\n  \"created\": \"2026-01-15\",\n  \"seen\": \"2026-03-04\"\n}\n",
		},
		"sheet": {
			"sheets/undeclared-date.yaml\x00type: sheet\ntitle: D\ncreated: 2026-01-15\nseen: 2026-03-04\n",
			"sheets/noted.yaml\x00type: sheet\ntitle: N # why\ncreated: 2026-01-15\n",
		},
		"repo": {
			// Not in the order a directory lists b.json and a.json.
			"repos.jsonl\x00{\"slug\": \"b\", \"title\": \"B\"}\n{\"slug\": \"a\", \"title\": \"A\"}\n",
		},
		"account": {
			// In that order: `a-b.json` lists before `a.json`.
			"accounts.json\x00{\n  \"a-b\": {\n    \"title\": \"AB\"\n  },\n  \"a\": {\n    \"title\": \"A\"\n  }\n}\n",
		},
		"vendor": {
			"vendors.yaml\x00a:\n  title: A\n  created: 2026-01-15\n  seen: 2026-03-04\n",
		},
	}
	for typ, texts := range files {
		from := sources[typ]
		for _, to := range cells {
			if to == from || to.layout == "folder" { // a folder writes the same bytes as a file
				continue
			}
			t.Run(typ+"->"+to.String(), func(t *testing.T) {
				t.Parallel()
				root := newWS(t)
				for _, f := range texts {
					rel, text, _ := strings.Cut(f, "\x00")
					put(t, root, rel, text)
				}
				before := tree(t, root)
				p := migrate(t, root, typ, layout.Target{Layout: to.layout, Format: to.format})
				migrate(t, root, typ, layout.Target{Layout: from.layout, Format: from.format})
				back := tree(t, root)
				// Row order alone decides for these two, so pin the answers.
				if typ == "repo" && (len(p.Rewritten) == 0) != (to.layout == "collection") || typ == "account" && len(p.Rewritten) != 0 {
					t.Errorf("rewritten = %v", p.Rewritten)
				}
				for _, rel := range p.Remove {
					if changed := back[rel] != before[rel]; changed != slices.Contains(p.Rewritten, rel) {
						t.Errorf("%s changed=%v on the return trip, but rewritten = %v\n%s", rel, changed, p.Rewritten, back[rel])
					}
				}
			})
		}
	}
}

// The example `khub layout migrate --help` gives works on a new build-hub
// workspace. The type's template goes with the move, `khub upgrade` leaves it
// out while the type is no md, and brings it back once it is.
func TestHelpExampleOnANewBuildHub(t *testing.T) {
	root := filepath.Join(t.TempDir(), "ws")
	if _, err := workspace.Init("build-hub", root, workspace.InitOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := entity.Create(root, "repo", entity.CreateOpts{Fields: fields("title", "Alpha"), UseTemplate: true}); err != nil {
		t.Fatal(err)
	}
	const tpl = ".khub/templates/repo.yaml"
	shipped := read(t, root, tpl)
	p := migrate(t, root, "repo", layout.Target{Layout: "collection", Format: "jsonl"})
	if p.Template == nil || *p.Template != (layout.Template{Path: tpl}) {
		t.Fatalf("template = %+v", p.Template)
	}
	gone := func(when string) {
		t.Helper()
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(tpl))); !os.IsNotExist(err) {
			t.Fatalf("%s: the template is there (%v)", when, err)
		}
	}
	gone("after the move")
	upgrade := func() {
		t.Helper()
		if _, err := workspace.Upgrade(root, workspace.UpgradeOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	upgrade()
	gone("after an upgrade")
	if _, err := workspace.Init("build-hub", root, workspace.InitOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	gone("after init --force")
	migrate(t, root, "repo", layout.Target{Layout: "file", Format: "md"})
	upgrade()
	if got := read(t, root, tpl); got != shipped {
		t.Fatalf("restored template:\n%s", got)
	}

	// An edited template is the user's text, and the plan says so.
	put(t, root, tpl, shipped+"# mine\n")
	want := layout.Template{Path: tpl, Edited: true, Backup: tpl + ".bak"}
	p, err := layout.Migrate(root, "repo", layout.Target{Format: "json"}, layout.Options{})
	if err != nil || p.Template == nil || *p.Template != want {
		t.Fatalf("plan: %+v %v", p, err)
	}
	// It outlives the way back and the upgrade that ships the template again,
	// and a later backup replaces it.
	for _, edit := range []string{"# mine\n", "# mine too\n"} {
		put(t, root, tpl, shipped+edit)
		migrate(t, root, "repo", layout.Target{Format: "json"})
		gone("after the edited template's move")
		migrate(t, root, "repo", layout.Target{Format: "md"})
		upgrade()
		if got := read(t, root, tpl); got != shipped {
			t.Fatalf("restored template:\n%s", got)
		}
		if got := read(t, root, want.Backup); got != shipped+edit {
			t.Fatalf("backup:\n%s", got)
		}
	}
}

// A template another md type reads stays. A `template` key goes with the move,
// since the resolver refuses it on a type that reads none, and the plan says so.
func TestSharedTemplateAndTemplateKey(t *testing.T) {
	root := newWS(t)
	const tpl = ".khub/templates/shared.yaml"
	put(t, root, tpl, "title: Shared\nsections: []\n")
	p := filepath.Join(root, ".khub", "storage.yaml")
	text, _ := os.ReadFile(p)
	bound := strings.Replace(string(text), "    path: notes\n", "    path: notes\n    template: shared\n", 1)
	bound = strings.Replace(bound, "    path: dossiers\n", "    path: dossiers\n    template: shared\n", 1)
	if strings.Count(bound, "template: shared") != 2 {
		t.Fatalf("storage.yaml shape:\n%s", text)
	}
	if err := os.WriteFile(p, []byte(bound), 0o644); err != nil {
		t.Fatal(err)
	}
	plan := migrate(t, root, "note", layout.Target{Format: "json"})
	if plan.Template != nil || !slices.Equal(plan.StorageDropped, []string{"template: shared"}) {
		t.Fatalf("plan: %+v", plan)
	}
	read(t, root, tpl)
	plan = migrate(t, root, "dossier", layout.Target{Format: "json"})
	if plan.Template == nil || plan.Template.Path != tpl || !plan.Template.Edited {
		t.Fatalf("template = %+v", plan.Template)
	}
}

// The plan names each comment the rewrite of storage.yaml drops, and only
// those.
func TestPlanNamesDroppedComments(t *testing.T) {
	for _, c := range []struct {
		name, storage string
		want          []string
	}{
		{"block entry", "# head\nstorage:\n  # above\n  note:\n    # why files\n    layout: file\n    path: notes # here\n  card: { layout: file, format: json, path: cards } # kept\n",
			[]string{"# why files", "# here"}},
		{"flow entry", "storage:\n  note:   { layout: file, path: notes }  # aligned\n  card: { layout: file, format: json, path: cards } # kept\n",
			[]string{"# aligned"}},
		{"flow storage", "# head\nstorage: { note: { layout: file, path: notes }, card: { layout: file, format: json, path: cards } } # tail\n",
			[]string{"# tail"}},
		{"none", "# head\nstorage:\n  note: { layout: file, path: notes }\n  card: { layout: file, format: json, path: cards }\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := newWS(t)
			storage := read(t, root, ".khub/storage.yaml")
			_, rest, _ := strings.Cut(storage, "  sheet:")
			full := c.storage
			if !strings.Contains(full, "storage: {") {
				full += "  sheet:" + rest
			}
			put(t, root, ".khub/storage.yaml", full)
			p := migrate(t, root, "note", layout.Target{Path: "n2"})
			if !slices.Equal(p.StorageDropped, append([]string{}, c.want...)) {
				t.Fatalf("dropped %q, want %q", p.StorageDropped, c.want)
			}
			after := read(t, root, ".khub/storage.yaml")
			for _, gone := range c.want {
				if strings.Contains(after, gone) {
					t.Fatalf("%q is reported dropped and is still there:\n%s", gone, after)
				}
			}
			if strings.Contains(full, "# kept") && !strings.Contains(after, "# kept") {
				t.Fatalf("another entry's comment went:\n%s", after)
			}
		})
	}
}

// A link that still names a file, though another one, is listed with both.
func TestPlanListsTheLinksItRetargets(t *testing.T) {
	root := newWS(t)
	put(t, root, "CONTRACT.md", "root\n")
	put(t, root, "docs/CONTRACT.md", "docs\n")
	put(t, root, "docs/node_modules/p/R.md", "x\n")
	put(t, root, "node_modules/p/R.md", "x\n")
	put(t, root, "notes/linked.md", "---\ntype: note\ntitle: Linked\ncreated: 2026-01-15\n---\n"+
		"[c](../CONTRACT.md) [beside](plain-note.md) [all](../notes) [v](../node_modules/p/R.md) [out](../../elsewhere.md)\n")
	put(t, root, "dossiers/rich-dossier/scan.pdf", "x")
	put(t, root, "dossiers/rich-dossier/_index.md", read(t, root, "dossiers/rich-dossier/_index.md")+"\n[scan](scan.pdf) [self](../rich-dossier)\n")
	list := func(typ string, target layout.Target) string {
		t.Helper()
		p, err := layout.Migrate(root, typ, target, layout.Options{})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, l := range p.MovedLinks {
			got = append(got, l.ID+" "+l.Link+": "+l.From+" -> "+l.To)
		}
		return strings.Join(got, "\n")
	}
	want := "note/linked ../CONTRACT.md: CONTRACT.md -> docs/CONTRACT.md\n" +
		"note/linked ../node_modules/p/R.md: node_modules/p/R.md -> docs/node_modules/p/R.md\n" +
		"note/linked ../../elsewhere.md: ../elsewhere.md -> elsewhere.md"
	if got := list("note", layout.Target{Path: "docs/notes"}); got != want {
		t.Errorf("moved links\n got %s\nwant %s", got, want)
	}
	// The folder's own files and folder move with it, so links to them hold.
	if got := list("dossier", layout.Target{Path: "docs/dossiers"}); got != "" {
		t.Errorf("moved links = %s", got)
	}
	// A move up takes a link out of the workspace, where khub does not look.
	put(t, root, "docs/deep/a.md", "x\n")
	migrate(t, root, "note", layout.Target{Path: "docs/notes"})
	if got := list("note", layout.Target{Path: "notes"}); !strings.Contains(got, "../../elsewhere.md: elsewhere.md -> ../elsewhere.md") && !strings.Contains(got, "../CONTRACT.md: docs/CONTRACT.md -> CONTRACT.md") {
		t.Errorf("moved links = %s", got)
	}
}
