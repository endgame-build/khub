package layout_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/layout"
	"github.com/endgame-build/khub/internal/trust"
)

func put(t *testing.T, root, rel, text string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func verify(t *testing.T, root, id string) {
	t.Helper()
	if _, err := entity.Verify(root, id, "human:reviewer", "", nil, nil); err != nil {
		t.Fatal(err)
	}
}

// tier is the review tier and the body the graph reads for one entity.
func tier(t *testing.T, root, typeName, slug string) (string, string) {
	t.Helper()
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	idx, err := index.BuildWithBodies(root, resolved)
	if err != nil {
		t.Fatal(err)
	}
	node := index.Node{Type: typeName, Slug: slug}
	rtype, _ := resolved.Types.Get(typeName)
	return trust.Tier(rtype, idx.Meta[node], idx.Body[node]), idx.Body[node]
}

// The scan drops the blank space around an md body and keeps it in every
// other format, so a move off md carries the body the graph reads: a review
// recorded before the move counts after it.
func TestReviewsSurviveAMoveOffMd(t *testing.T) {
	bodies := map[string]string{
		"plain":  "Text.\n",
		"lead":   "\nA blank line first.\n",
		"leads":  "\n \t\n\nMore of them.\n",
		"tail":   "Blank lines last.\n\n\n",
		"spaces": "Two spaces last.  \n",
		"both":   "\nBoth.\t\n\n",
		"crlf":   "\r\nCRLF.\r\n",
	}
	for _, to := range cells {
		if to.format == "md" {
			continue
		}
		t.Run(to.String(), func(t *testing.T) {
			t.Parallel()
			root := newWS(t)
			for slug, body := range bodies {
				text := "---\ntype: note\ntitle: " + slug + "\ncreated: 2026-01-15\n---\n" + body
				if slug == "crlf" {
					text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\n", "\r\n")
				}
				put(t, root, "notes/"+slug+".md", text)
				verify(t, root, "note/"+slug)
			}
			p := migrate(t, root, "note", layout.Target{Layout: to.layout, Format: to.format})
			for slug := range bodies {
				if got, body := tier(t, root, "note", slug); got != trust.Human {
					t.Errorf("%s: tier %s after the move, body %q", slug, got, body)
				}
			}
			// A body whose blank space went is one the way back does not restore.
			for _, slug := range []string{"lead", "leads", "spaces", "both", "crlf"} {
				if !strings.Contains(strings.Join(p.Rewritten, " "), "notes/"+slug+".md") {
					t.Errorf("rewritten does not name %s: %v", slug, p.Rewritten)
				}
			}
			for _, slug := range []string{"plain", "tail"} {
				if strings.Contains(strings.Join(p.Rewritten, " "), "notes/"+slug+".md") {
					t.Errorf("rewritten names %s, which round-trips: %v", slug, p.Rewritten)
				}
			}
			migrate(t, root, "note", layout.Target{Layout: "file", Format: "md"})
			for slug := range bodies {
				if got, _ := tier(t, root, "note", slug); got != trust.Human {
					t.Errorf("%s: tier %s back in md", slug, got)
				}
			}
			if got := read(t, root, "notes/tail.md"); !strings.HasSuffix(got, "---\nBlank lines last.\n\n\n") {
				t.Errorf("tail.md after the round trip:\n%q", got)
			}
		})
	}
}

// No md file can hold a body that starts or ends with blank space for the
// graph, so a move to md refuses where a review would lapse, and only there.
func TestRefusesAMoveThatVoidsAReview(t *testing.T) {
	root := newWS(t)
	put(t, root, "cards/lead.json", "{\n  \"type\": \"card\",\n  \"title\": \"Lead\",\n  \"created\": \"2026-01-15\",\n  \"body\": \"\\nText.\\n\"\n}\n")
	target := layout.Target{Format: "md"}
	if err := layoutErr(root, "card", target); err != nil {
		t.Fatalf("an unreviewed body refuses nothing: %v", err)
	}
	verify(t, root, "card/lead")
	err := layoutErr(root, "card", target)
	refuses(t, err, "migrate_lossy")
	if !strings.Contains(err.Error(), "1 review(s) would no longer count") || !strings.Contains(err.Error(), "card/lead by 'human:reviewer'") {
		t.Fatalf("message: %v", err)
	}

	// An indented first line is Markdown, so it is kept, and its review refuses.
	put(t, root, "notes/code.md", "---\ntype: note\ntitle: Code\ncreated: 2026-01-15\n---\n\n    code\n")
	verify(t, root, "note/code")
	err = layoutErr(root, "note", layout.Target{Format: "json"})
	refuses(t, err, "migrate_lossy")
	if !strings.Contains(err.Error(), "note/code by 'human:reviewer'") {
		t.Fatalf("message: %v", err)
	}

	// A review that lapsed before the move is not the move's doing.
	put(t, root, "cards/lead.json", strings.Replace(read(t, root, "cards/lead.json"), "Text.", "Other text.", 1))
	if err := layoutErr(root, "card", target); err != nil {
		t.Fatalf("a superseded review refuses nothing: %v", err)
	}
}

// The plan lists each body link the move breaks, in the moved files and in the
// ones that point at them, and no link that was dead already or still works.
func TestPlanListsTheLinksItBreaks(t *testing.T) {
	root := newWS(t)
	put(t, root, "node_modules/pkg/README.md", "x\n")
	put(t, root, "notes/linked.md", "---\ntype: note\ntitle: Linked\ncreated: 2026-01-15\n---\n"+
		"[card](../cards/plain-card.json) [beside](plain-note.md) [gone](gone.md) [vendored](../node_modules/pkg/README.md)\n")
	put(t, root, "dossiers/rich-dossier/_index.md", read(t, root, "dossiers/rich-dossier/_index.md")+
		"\n[note](../../notes/plain-note.md) [all](../../notes) [card](../../cards/plain-card.json)\n")
	for _, c := range []struct {
		name   string
		target layout.Target
		want   string
	}{
		{"path", layout.Target{Path: "kb/deep/notes"}, "dossier/rich-dossier ../../notes/plain-note.md|dossier/rich-dossier ../../notes|" +
			"note/linked ../cards/plain-card.json|note/linked ../node_modules/pkg/README.md"},
		{"collection", layout.Target{Layout: "collection", Format: "jsonl"},
			"dossier/rich-dossier ../../notes/plain-note.md|dossier/rich-dossier ../../notes"},
		{"sibling", layout.Target{Path: "notes2"}, "dossier/rich-dossier ../../notes/plain-note.md|dossier/rich-dossier ../../notes"},
	} {
		p, err := layout.Migrate(root, "note", c.target, layout.Options{})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got []string
		for _, l := range p.DeadLinks {
			got = append(got, l.ID+" "+l.Link)
		}
		if strings.Join(got, "|") != c.want {
			t.Errorf("%s: dead links\n got %s\nwant %s", c.name, strings.Join(got, "|"), c.want)
		}
	}
}

// `khub review --record` writes `x-khub-lenses[].at` as a timestamp under a
// key no schema declares; it comes back from json as one.
func TestLensVerdictsRoundTrip(t *testing.T) {
	for _, format := range []string{"json", "yaml"} {
		root := newWS(t)
		text := "---\ntype: note\ntitle: Judged\ncreated: 2026-01-15\nx-khub-lenses:\n" +
			"- by: agent/reviewer\n  at: 2026-01-15T00:00:00Z\n  rev: f1a5aefcb2fd\n  lens: clarity\n  verdict: pass\n  q: 0a1b2c3d\n---\nText.\n"
		put(t, root, "notes/judged.md", text)
		migrate(t, root, "note", layout.Target{Format: format})
		migrate(t, root, "note", layout.Target{Format: "md"})
		if got := read(t, root, "notes/judged.md"); got != text {
			t.Errorf("%s: judged.md after the round trip:\n%s", format, fmt.Sprint(got))
		}
	}
}
