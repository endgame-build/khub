package reindex

// Ports the library-level STORY-PRJ-001 rows of tests/test_projection.py plus
// the link-escaping row of tests/test_scan_hardening.py (Fix #10). CLI-level
// assertions are left to the golden fixtures.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/project"
	"github.com/endgame-build/khub/internal/schema"
)

// TS-PRJ-001-U01 (REQ-PRJ001-01, PRJ-001): one section per type, in schema
// order, slugs sorted within a type.
func TestGroupByTypeStableOrder(t *testing.T) {
	resolved, idx, _ := live(t, firmOpsWS(t))
	groups := GroupByType(idx.Nodes, resolved)

	var order []string
	for _, g := range groups {
		order = append(order, g.Type)
	}
	// firm-ops declares opportunity, project, meeting, ... person, client.
	want := []string{"opportunity", "project", "meeting", "person", "client"}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("section order = %v, want %v", order, want)
	}
	if !reflect.DeepEqual(groups[0].Slugs, []string{"initech-deal"}) {
		t.Errorf("opportunity slugs = %v", groups[0].Slugs)
	}
}

// TS-PRJ-001-U02 (REQ-PRJ001-01): a link per resolved edge; slug fallback when
// the target carries no title.
func TestCrossLinksEdgesAndSlugFallback(t *testing.T) {
	root := freshWS(t)
	seed(t, root, "fragments/titled.md",
		kv{"type", "fragment"}, kv{"stage", "raw"}, kv{"title", "Titled"})
	seed(t, root, "fragments/plain.md", kv{"type", "fragment"}, kv{"stage", "raw"})
	seed(t, root, "fragments/src.md", kv{"type", "fragment"}, kv{"stage", "raw"},
		kv{"related", []any{"titled", "plain"}})

	resolved, idx, g := live(t, root)
	links := CrossLinks(root, resolved, idx, g, index.Node{Type: "fragment", Slug: "src"})
	for _, want := range []string{
		"related → [Titled](fragments/titled.md)", // title used when present
		"related → [plain](fragments/plain.md)",   // slug fallback when absent
	} {
		if !containsStr(links, want) {
			t.Errorf("missing %q in %v", want, links)
		}
	}
}

// TS-PRJ-001-U03 (REQ-PRJ001-01, PRJ-002) + U06: a reindex with no prior
// index.md writes frontmatter holding okf_version alone (OKF §8.1), and an
// empty workspace renders the frontmatter alone.
func TestIndexStampsOKFVersion(t *testing.T) {
	cases := []struct {
		name      string
		root      func(*testing.T) string
		wantCount int
		wantBody  string
	}{
		{"seeded", firmOpsWS, 5, "initech-deal"},
		{"empty", freshWS, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := tc.root(t)
			_ = os.Remove(filepath.Join(root, "index.md"))
			result := mustReindex(t, root, false)
			if result.Count != tc.wantCount {
				t.Fatalf("count = %d, want %d", result.Count, tc.wantCount)
			}
			content := result.Content
			meta := frontmatterOf(t, content)
			if v, _ := meta.Get("okf_version"); v != OKFVersion {
				t.Errorf("okf_version = %v, want %q", v, OKFVersion)
			}
			if keys := meta.Keys(); len(keys) != 1 {
				t.Errorf("frontmatter keys = %v, want okf_version alone", keys)
			}
			if tc.wantBody == "" && content != "---\nokf_version: '0.3'\n---\n" {
				t.Errorf("empty index = %q", content)
			}
			if !strings.Contains(content, tc.wantBody) {
				t.Errorf("body does not contain %q:\n%s", tc.wantBody, content)
			}
		})
	}
}

// OKF §8.1: a producer that regenerates index.md keeps the root frontmatter,
// the bundle metadata. reindex keeps every key, comment and quoting it did
// not change, and sets okf_version in place, or appends it.
func TestReindexKeepsRootFrontmatter(t *testing.T) {
	for name, tc := range map[string]struct{ in, want string }{
		"bump in place": {
			"---\n# bundle metadata\nokf_version: \"0.2\"   # bumped\ntitle: Acme\nlicense: CC-BY-4.0\nx-acme-owner: ana\n---\n# old\n",
			"---\n# bundle metadata\nokf_version: '0.3'   # bumped\ntitle: Acme\nlicense: CC-BY-4.0\nx-acme-owner: ana\n---\n",
		},
		"append":        {"---\ntitle: Acme\n---\n", "---\ntitle: Acme\nokf_version: '0.3'\n---\n"},
		"no fence":      {"# Index\n", "---\nokf_version: '0.3'\n---\n"},
		"empty block":   {"---\n---\nbody\n", "---\nokf_version: '0.3'\n---\n"},
		"comments only": {"---\n# owner: ana\n---\nbody\n", "---\n# owner: ana\nokf_version: '0.3'\n---\n"},
		"crlf and bom":  {"\ufeff---\r\ntitle: Acme\r\nokf_version: '0.3'\r\n---\r\n", "---\ntitle: Acme\nokf_version: '0.3'\n---\n"},
	} {
		got, err := RootFrontmatter(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("%s: RootFrontmatter = %q, %v; want %q", name, got, err, tc.want)
		}
	}
	for name, in := range map[string]string{
		"invalid yaml": "---\ntitle: [\n---\n",
		"scalar":       "---\njust text\n---\n",
		"unclosed":     "---\ntitle: Acme\n",
	} {
		var le *errs.Located
		if _, err := RootFrontmatter(in); !errors.As(err, &le) || le.Code != "malformed_index" {
			t.Errorf("%s: err = %v, want malformed_index", name, err)
		}
	}

	root := firmOpsWS(t)
	writeRaw(t, root, "index.md", "---\nokf_version: '0.2'\ntitle: Acme\n---\n# stale\n")
	result := mustReindex(t, root, false)
	if !strings.HasPrefix(result.Content, "---\nokf_version: '0.3'\ntitle: Acme\n---\n# ") {
		t.Errorf("reindex dropped the frontmatter:\n%s", result.Content)
	}
	if check, err := Check(root); err != nil || check.Stale {
		t.Errorf("check after reindex: %+v, %v", check, err)
	}
	writeRaw(t, root, "index.md", "---\ntitle: [\n---\n")
	if _, err := Reindex(root, false); err == nil {
		t.Error("reindex overwrote frontmatter it could not read")
	}
	if _, err := Check(root); err == nil {
		t.Error("check judged frontmatter it could not read")
	}
	if dry, err := Reindex(root, true); err != nil || !dry.Stale {
		t.Errorf("a dry run refused unreadable frontmatter: %+v, %v", dry, err)
	}
}

// TS-PRJ-001-U04 (REQ-PRJ001-03, PRJ-001): the index is built from the graph,
// never from a stored copy.
func TestReindexDerivedNotStored(t *testing.T) {
	root := firmOpsWS(t)
	writeRaw(t, root, "index.md",
		"---\nokf_version: '0.1'\n---\n# Index\n\nSTALE-MARKER only\n")
	content, _, err := BuildIndexDoc(root)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if strings.Contains(content, "STALE-MARKER") {
		t.Error("the prior index.md was read as input")
	}
	if !strings.Contains(content, "initech-deal") {
		t.Error("the live graph did not drive the output")
	}
}

// TS-PRJ-001-U05 (REQ-PRJ001-02): the dry-run diff is computed and nothing is
// written; an up-to-date index yields an empty diff.
func TestDryRunDiffComputedNoWrite(t *testing.T) {
	root := firmOpsWS(t)
	path := filepath.Join(root, "index.md")
	writeRaw(t, root, "index.md",
		"---\nokf_version: '0.1'\nentity_count: 0\n---\n# Index\n\n_No entities._\n")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	result := mustReindex(t, root, true)
	if result.Wrote {
		t.Error("dry-run reported a write")
	}
	if result.Diff == "" {
		t.Fatal("dry-run produced no diff")
	}
	if !strings.Contains(result.Diff, "initech-deal") {
		t.Errorf("the added rows are not in the diff:\n%s", result.Diff)
	}
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("dry-run wrote to index.md")
	}

	// An up-to-date index diffs to nothing (the CLI turns that into "up to date").
	mustReindex(t, root, false)
	if diff := mustReindex(t, root, true).Diff; diff != "" {
		t.Errorf("an up-to-date index produced a diff:\n%s", diff)
	}
}

// A real write lands the rendered content and reports it.
func TestReindexWritesTheIndex(t *testing.T) {
	root := firmOpsWS(t)
	result := mustReindex(t, root, false)
	if !result.Wrote || result.Count != 5 || result.Diff != "" {
		t.Fatalf("result = %+v", result)
	}
	text := readRaw(t, root, "index.md")
	for _, heading := range []string{
		"# opportunity\n", "# project\n", "# meeting\n", "# person\n", "# client\n",
	} {
		if !strings.Contains(text, heading) {
			t.Errorf("missing %q", heading)
		}
	}
	for _, xlink := range []string{
		"\n  * owner → [Noor P](identity/team/noor.md)\n",
		"\n  * engagement → [Initech PoV](projects/initech-pov/_index.md)\n",
	} {
		if !strings.Contains(text, xlink) {
			t.Errorf("missing cross-link %q", xlink)
		}
	}
}

// An entry is `* [Title](link) - description` (OKF 0.2 §8), the description
// folded onto one line, and an entry without one ends at the link. The written
// index is itself conformant.
func TestIndexEntriesCarryTheDescription(t *testing.T) {
	root := freshWS(t)
	seed(t, root, "fragments/described.md", kv{"type", "fragment"}, kv{"stage", "raw"},
		kv{"title", "Described"}, kv{"description", "Line one\n  and two"})
	seed(t, root, "fragments/plain.md", kv{"type", "fragment"}, kv{"stage", "raw"})
	mustReindex(t, root, false)
	text := readRaw(t, root, "index.md")
	for _, want := range []string{
		"\n* [Described](fragments/described.md) - Line one and two\n",
		"\n* [plain](fragments/plain.md)\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
	bad, err := project.OKFNonconformant(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(bad, "index.md") {
		t.Errorf("the written index is not OKF-conformant:\n%s", text)
	}
}

// Finding #2: a title with `](url)` is escaped, never emitted as a live link
// target.
func TestReindexEscapesMarkdownTitle(t *testing.T) {
	root := freshWS(t)
	seed(t, root, "fragments/evil.md", kv{"type", "fragment"}, kv{"stage", "raw"},
		kv{"title", "Deal](http://evil.example)"})
	content, _, err := BuildIndexDoc(root)
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if !strings.Contains(content, `Deal\](http://evil.example)`) {
		t.Errorf("the ] was not escaped:\n%s", content)
	}
	if strings.Contains(content, "[Deal](http://evil.example)") {
		t.Errorf("an injected link target survived:\n%s", content)
	}
}

// Fix #10 (scan hardening): a link path with a space is percent-encoded, a
// URI reference as OKF 0.3 §6 asks; a clean path is left bare.
func TestEntityLinkWrapsProblematicPaths(t *testing.T) {
	root := t.TempDir()
	resolved := resolveInline(t,
		"ontology:\n  entities:\n    doc: {}\n    note: {}\n"+
			"storage:\n  doc: { layout: file, path: 'my docs' }\n"+
			"  note: { layout: file, path: clean }\n")
	cases := []struct{ typeName, want string }{
		{"doc", "my%20docs/foo.md"},
		{"note", "clean/foo.md"},
	}
	for _, tc := range cases {
		idx := &index.Index{Resolved: resolved}
		node := index.Node{Type: tc.typeName, Slug: "foo"}
		if got := EntityLink(root, idx, node); got != tc.want {
			t.Errorf("EntityLink(%s) = %q, want %q", tc.typeName, got, tc.want)
		}
	}
}

// 0.11.0: a malformed file is not in the graph, so reindex used to write an
// index with an entire type erased and exit 0 — a silent partial write.
func TestReindexRefusesWhenACollectionIsMalformed(t *testing.T) {
	root := collectionWS(t)
	create(t, root, "repo", "svc-a", "repo", "acme/a", "state", "active")
	mustReindex(t, root, false)
	if !strings.Contains(readRaw(t, root, "index.md"), "svc-a") {
		t.Fatal("the healthy index did not carry the repo row")
	}
	before := readRaw(t, root, "index.md")

	collection := "knowledge/architecture/repos.yaml"
	writeRaw(t, root, collection,
		readRaw(t, root, collection)+"svc-a:\n  repo: acme/dup\n  state: active\n")

	_, err := Reindex(root, false)
	if err == nil {
		t.Fatal("reindex wrote a partial index over a malformed scan")
	}
	if code := locatedCode(err); code != "malformed_projection" {
		t.Fatalf("code = %q, want malformed_projection", code)
	}
	if readRaw(t, root, "index.md") != before {
		t.Error("the stale index was not left intact")
	}
}

// Check is the dry-run diff as a gate: it writes nothing, reports a missing
// file as missing, and refuses a malformed scan instead of judging a partial
// graph.
func TestCheckStaleMissingAndMalformed(t *testing.T) {
	root := collectionWS(t)
	create(t, root, "repo", "svc-a", "repo", "acme/a", "state", "active")
	_ = os.Remove(filepath.Join(root, "index.md"))

	result, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Missing || !result.Stale || result.Diff == "" || result.Wrote {
		t.Fatalf("missing index: Missing=%v Stale=%v Wrote=%v diff=%q",
			result.Missing, result.Stale, result.Wrote, result.Diff)
	}
	if _, serr := os.Stat(filepath.Join(root, "index.md")); !os.IsNotExist(serr) {
		t.Fatal("check wrote index.md")
	}

	mustReindex(t, root, false)
	result, err = Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if result.Missing || result.Stale || result.Diff != "" {
		t.Fatalf("current index: Missing=%v Stale=%v diff=%q", result.Missing, result.Stale, result.Diff)
	}

	collection := "knowledge/architecture/repos.yaml"
	writeRaw(t, root, collection,
		readRaw(t, root, collection)+"svc-a:\n  repo: acme/dup\n  state: active\n")
	if _, err := Check(root); locatedCode(err) != "malformed_projection" {
		t.Fatalf("check over a malformed scan: err = %v, want malformed_projection", err)
	}
}

// A CRLF checkout of a current index.md (git's core.autocrlf on Windows) is
// current: index.md is read with universal newlines, as every khub text read is.
func TestCheckReadsCRLFAsCurrent(t *testing.T) {
	root := firmOpsWS(t)
	mustReindex(t, root, false)
	crlf := strings.ReplaceAll(readRaw(t, root, "index.md"), "\n", "\r\n")
	writeRaw(t, root, "index.md", crlf)

	result, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if result.Stale || result.Diff != "" {
		t.Fatalf("CRLF index: Stale=%v diff=%q", result.Stale, result.Diff)
	}
}

// index.md is khub's own output and is compared, never parsed, so the cap on
// documents khub parses does not apply. A large workspace writes an index past
// it, and the check must read that index back.
func TestCheckReadsAnIndexPastTheTextCap(t *testing.T) {
	root := firmOpsWS(t)
	mustReindex(t, root, false)
	filler := strings.Repeat("* [entry](entry.md)\n", canon.MaxTextBytes/20+1)
	writeRaw(t, root, "index.md", readRaw(t, root, "index.md")+filler)

	result, err := Check(root)
	if err != nil {
		t.Fatalf("check over an index past the cap: %v", err)
	}
	if !result.Stale || result.Missing {
		t.Fatalf("large index: Stale=%v Missing=%v", result.Stale, result.Missing)
	}
}

// Staleness is decided on bytes. The display diff splits lines over runes, so
// an invalid byte decodes to U+FFFD and would match a real U+FFFD; the verdict
// must not depend on it.
func TestCheckStaleOnBytesTheDiffCannotSee(t *testing.T) {
	root := firmOpsWS(t)
	create(t, root, "person", "ada", "name", "Ada", "role", "partner",
		"title", "Bad\uFFFDTitle")
	mustReindex(t, root, false)
	text := readRaw(t, root, "index.md")
	if !strings.Contains(text, "\uFFFD") {
		t.Fatal("index.md does not carry the title")
	}
	writeRaw(t, root, "index.md", strings.ReplaceAll(text, "\uFFFD", "\xff"))

	result, err := Check(root)
	if err != nil {
		t.Fatal(err)
	}
	if !result.Stale || result.Missing {
		t.Fatalf("invalid byte: Stale=%v Missing=%v diff=%q", result.Stale, result.Missing, result.Diff)
	}
}

// An index.md that cannot be read is a refusal, as it is for the reindex a
// stale verdict would name, never a stale verdict: a symlink is unsafe_path,
// a directory or an unreadable file is an OS error.
func TestCheckRefusesWhatReindexRefuses(t *testing.T) {
	t.Run("symlink", func(t *testing.T) {
		root := firmOpsWS(t)
		mustReindex(t, root, false)
		writeRaw(t, root, "real.md", readRaw(t, root, "index.md"))
		index := filepath.Join(root, "index.md")
		if err := os.Remove(index); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real.md", index); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		_, err := Check(root)
		if locatedCode(err) != "unsafe_path" {
			t.Fatalf("check over a symlink: err = %v, want unsafe_path", err)
		}
		if _, rerr := Reindex(root, false); locatedCode(rerr) != "unsafe_path" {
			t.Fatalf("reindex over a symlink: err = %v, want unsafe_path", rerr)
		}
	})
	t.Run("directory", func(t *testing.T) {
		root := firmOpsWS(t)
		if err := os.Mkdir(filepath.Join(root, "index.md"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, cerr := Check(root)
		_, rerr := Reindex(root, false)
		if cerr == nil || rerr == nil || !errors.Is(cerr, fs.ErrInvalid) || !errors.Is(rerr, fs.ErrInvalid) {
			t.Fatalf("directory index.md: check err = %v, reindex err = %v, want both invalid", cerr, rerr)
		}
		// A dry run stays a lenient preview.
		if result := mustReindex(t, root, true); !result.Stale {
			t.Fatal("dry run over a directory index.md: want the whole index as the diff")
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("chmod does not deny reads on Windows")
		}
		root := firmOpsWS(t)
		mustReindex(t, root, false)
		index := filepath.Join(root, "index.md")
		if err := os.Chmod(index, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(index, 0o644) })
		if f, err := os.Open(index); err == nil {
			_ = f.Close()
			t.Skip("running as a user chmod does not bind")
		}
		_, err := Check(root)
		if err == nil || !errors.Is(err, fs.ErrPermission) {
			t.Fatalf("check over an unreadable index.md: err = %v, want permission denied", err)
		}
	})
}

// --- helpers -----------------------------------------------------------------

func frontmatterOf(t *testing.T, content string) *omap.Map {
	t.Helper()
	meta, _, err := canon.Parse(content, "md")
	if err != nil {
		t.Fatalf("parse rendered index: %v", err)
	}
	return meta
}

// resolveInline resolves a layered inline doc over the embedded core base,
// the way LoadSchema does for a live workspace: the core document goes to
// ResolveWith as the base doc — an authored ontology.base is forbidden.
func resolveInline(t *testing.T, presetYAML string) *schema.ResolvedSchema {
	t.Helper()
	coreRaw, err := os.ReadFile(filepath.Join("..", "..", "presets", "core", "ontology.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	coreVal, err := canon.LoadDocMode(string(coreRaw), canon.Mode12)
	if err != nil {
		t.Fatalf("parse core base: %v", err)
	}
	coreDoc, ok := coreVal.(*omap.Map)
	if !ok {
		t.Fatalf("core base top level is %T, not a mapping", coreVal)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "ontology.yaml")
	if err := os.WriteFile(path, []byte(presetYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.ResolveWith(coreDoc, []string{path})
	if err != nil {
		t.Fatalf("resolve inline schema: %v", err)
	}
	return resolved
}
