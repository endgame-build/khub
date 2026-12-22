package cli

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// scrubSnapshot keeps the --at scratch directory out of printed text, in
// every spelling, and scrubSnapshotJSON keeps the document valid whatever the
// ref holds.
func TestScrubSnapshot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "khub-at-1")
	defer func(at, sc string) { state.At, scrubbed = at, sc }(state.At, scrubbed)
	state.At, scrubbed = "HEAD~1", dir

	in := "Cannot parse schema: " + filepath.Join(dir, ".khub", "ontology.yaml") +
		"; also " + filepath.ToSlash(dir) + "/knowledge/a.md and " + dir
	want := "Cannot parse schema: HEAD~1:.khub/ontology.yaml; also HEAD~1:knowledge/a.md and HEAD~1:."
	if filepath.Separator == '\\' {
		want = "Cannot parse schema: HEAD~1:.khub\\ontology.yaml; also HEAD~1:knowledge/a.md and HEAD~1:."
	}
	if got := scrubSnapshot(in); got != want {
		t.Fatalf("got  %q\nwant %q", got, want)
	}

	state.At = `we"ird`
	doc, _ := json.Marshal(map[string]string{"message": filepath.Join(dir, "x.md")})
	out := scrubSnapshotJSON(string(doc))
	var back map[string]string
	if err := json.Unmarshal([]byte(out), &back); err != nil {
		t.Fatalf("scrubbed JSON no longer parses: %s: %v", out, err)
	}
	if back["message"] != `we"ird:x.md` {
		t.Fatalf("message %q", back["message"])
	}

	scrubbed = ""
	if got := scrubSnapshot(in); got != in {
		t.Fatal("no snapshot: text must pass through")
	}
}

// A Windows scratch path in a JSON document is spelled with escaped
// backslashes, and the document parses once the path is rewritten.
func TestScrubKeepsWindowsPathsParseable(t *testing.T) {
	defer func(at, sc string) { state.At, scrubbed = at, sc }(state.At, scrubbed)
	state.At, scrubbed = "HEAD~1", `C:\Temp\khub-at-1`

	for in, want := range map[string]string{
		`Cannot parse schema: C:\Temp\khub-at-1\.khub\ontology.yaml`: `Cannot parse schema: HEAD~1:.khub\ontology.yaml`,
		`C:\Temp\khub-at-1`: "HEAD~1:.",
	} {
		if got := scrubSnapshot(in); got != want {
			t.Errorf("text: got %q, want %q", got, want)
		}
		doc, err := json.Marshal(map[string]string{"message": in})
		if err != nil {
			t.Fatal(err)
		}
		var back map[string]string
		if err := json.Unmarshal([]byte(scrubSnapshotJSON(string(doc))), &back); err != nil {
			t.Errorf("%s no longer parses: %v", in, err)
		} else if back["message"] != want {
			t.Errorf("JSON: got %q, want %q", back["message"], want)
		}
	}
}

// captured returns what write prints to the standard streams.
func captured(t *testing.T, write func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, stderr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = w, w
	defer func() { os.Stdout, os.Stderr = stdout, stderr }()
	write()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	text, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

// Nothing khub prints names the scratch directory, whichever way it leaves.
func TestEveryOutputIsScrubbed(t *testing.T) {
	defer func(at, sc string) { state.At, scrubbed = at, sc }(state.At, scrubbed)
	state.At, scrubbed = "HEAD~1", filepath.Join(t.TempDir(), "khub-at-1")
	file := filepath.ToSlash(scrubbed) + "/a.md"
	refusal := &errs.Located{Code: "x", Message: "message " + file, Expected: []string{"expected " + file}, Suggestion: "suggestion " + file}
	for name, write := range map[string]func(){
		"note":         func() { Note(file) },
		"warning":      func() { Warn(file) },
		"document":     func() { _ = Emit(map[string]any{}, "json", nil); _ = Emit([]any{file}, "json", nil) },
		"refusal":      func() { _ = FailLocated(refusal, "table") },
		"refusal JSON": func() { _ = FailLocated(refusal, "json") },
	} {
		got := captured(t, write)
		if strings.Contains(got, "khub-at-1") || !strings.Contains(got, "HEAD~1:a.md") {
			t.Errorf("%s: %s", name, got)
		}
	}
}

// notAt is every read call that refuses --at, with the reason.
var notAt = map[string]string{
	"doctor":     "inspects the installation and the live tree",
	"review":     "asks about the changes in the working tree",
	"completion": "reads no workspace",
	"viz":        "writes a file",
	"export":     "writes a bundle",
	"reindex":    "writes; the read call is a dry run",
	"backfill":   "writes; the read call is a dry run",
	"wire":       "writes; the read call is a dry run",
	"upgrade":    "writes; the read call is a dry run",
	"add":        "writes; the read call is a dry run",
	"edit":       "writes; the read call is a dry run",
	"link":       "writes; the read call is a dry run",
	"unlink":     "writes; the read call is a dry run",
	"remove":     "writes; the read call is a dry run",
}

// A new read command either runs under --at or says here why it does not.
func TestEveryReadIsDecidedForAt(t *testing.T) {
	for name := range readCalls {
		_, excluded := notAt[name]
		if readsAt["khub "+name] == excluded {
			t.Errorf("%q must be in exactly one of readsAt and notAt", name)
		}
	}
	for call := range readsAt {
		if _, ok := readCalls[strings.TrimPrefix(call, "khub ")]; !ok {
			t.Errorf("readsAt has %q, which is no read call", call)
		}
	}
	for name := range notAt {
		if _, ok := readCalls[name]; !ok {
			t.Errorf("notAt has %q, which is no read call", name)
		}
	}
}

// commitAll commits the whole tree of ws at when.
func commitAll(t *testing.T, ws, when string) {
	t.Helper()
	for _, args := range [][]string{{"init", "-q", "."}, {"add", "-A"}, {"commit", "-qm", when}} {
		git := exec.Command("git", args...)
		git.Dir = ws
		git.Env = append(cliEnv(false), "GIT_AUTHOR_DATE="+when, "GIT_COMMITTER_DATE="+when)
		if out, err := git.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// atWorkspace holds one requirement at its first commit, 2025-06-01, and two
// at its second, 2025-09-01. The first expires on 2025-07-01 at noon.
func atWorkspace(t *testing.T) (self, ws string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not on the PATH")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws = t.TempDir()
	write := func(slug, day, extra string) {
		text := "---\ntype: requirement\ntitle: " + slug + "\nkind: functional\ncreated: " + day +
			"\nupdated: " + day + "\n" + extra + "---\nThe ledger balances.\n"
		path := filepath.Join(ws, "knowledge", "requirements", "req-"+slug+".md")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{
		{"init", "build-hub", ".", "--no-wire"},
		{"query", "--type", "requirement", "--save-as", "reqs"},
	} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 {
			t.Fatalf("khub %v:\n%s", args, r)
		}
	}
	write("first", "2025-06-01", "stale_after: 2025-07-01T12:00:00Z\n")
	commitAll(t, ws, "2025-06-01T10:00:00Z")
	write("second", "2025-09-01", "")
	commitAll(t, ws, "2025-09-01T10:00:00Z")
	return self, ws
}

func expiredCount(t *testing.T, r runResult) float64 {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("%v\n%s", err, r)
	}
	return doc["expired"].(float64)
}

// A date means the end of that day, so what falls due during it is due.
func TestADateIsTheEndOfItsDay(t *testing.T) {
	self, ws := atWorkspace(t)
	for _, option := range []string{"--at", "--as-of"} {
		for day, want := range map[string]float64{"2025-06-30": 0, "2025-07-01": 1} {
			if got := expiredCount(t, runCLI(t, self, ws, false, option, day, "status")); got != want {
				t.Errorf("%s %s: expired = %v, want %v", option, day, got, want)
			}
		}
	}
}

// --as-of reaches every read that judges a date.
func TestAsOfReachesEveryDatedRead(t *testing.T) {
	self, ws := atWorkspace(t)
	for _, call := range [][]string{
		{"status"}, {"query"}, {"run", "reqs"}, {"search", "ledger"}, {"retrieve", "ledger"},
		{"check", "--stale"}, {"stale"}, {"recent"},
	} {
		early := runCLI(t, self, ws, false, append([]string{"--as-of", "2025-06-02"}, call...)...)
		late := runCLI(t, self, ws, false, append([]string{"--as-of", "2025-12-01"}, call...)...)
		if early.code == 2 || late.code == 2 || early.stdout == late.stdout {
			t.Errorf("khub %v reads the same on both dates:\n%s", call, early)
		}
	}
}

// Every command that can write refuses both options before it runs.
func TestWritesRefuseAPointInTime(t *testing.T) {
	self, ws := atWorkspace(t)
	before := treeDigest(t, ws)
	for _, point := range [][]string{{"--at", "HEAD"}, {"--as-of", "2025-06-02"}} {
		for _, call := range [][]string{
			{"add", "requirement", "--title", "X", "--kind", "functional"},
			{"edit", "req-first", "title", "X"}, {"verify", "req-first", "--by", "human/x"},
			{"remove", "req-first"}, {"reindex"}, {"schema", "snapshot"},
			{"query", "--type", "requirement", "--save-as", "other"},
		} {
			r := runCLI(t, self, ws, false, append(append([]string{}, point...), call...)...)
			if r.code != 2 || !strings.Contains(r.stdout+r.stderr, point[0]) {
				t.Errorf("khub %v %v:\n%s", point, call, r)
			}
		}
	}
	// add and edit parse their own flags, and still answer as asked.
	if r := runCLI(t, self, ws, true, "--at", "HEAD", "edit", "req-first", "title", "X", "--format", "json"); r.code != 2 ||
		!strings.Contains(r.stdout, `"read_only_at"`) {
		t.Errorf("a refusal ignored --format json:\n%s", r)
	}
	if r := runCLI(t, self, ws, false, "--at", "HEAD", "add", "--help"); r.code != 0 || !strings.Contains(r.stdout, "Usage") {
		t.Errorf("add --help:\n%s", r)
	}
	after := treeDigest(t, ws)
	if len(after) != len(before) {
		t.Fatalf("the tree went from %d to %d files", len(before), len(after))
	}
	for path, sum := range before {
		if after[path] != sum {
			t.Errorf("%s changed", path)
		}
	}
}

// recent, retrieve, run and get --path answer from the commit.
func TestReadsAtACommit(t *testing.T) {
	self, ws := atWorkspace(t)
	for _, call := range [][]string{
		{"recent", "--days", "10000"}, {"retrieve", "ledger"}, {"run", "reqs"}, {"query", "--type", "requirement"},
	} {
		now := runCLI(t, self, ws, false, call...)
		then := runCLI(t, self, ws, false, append([]string{"--at", "HEAD~1"}, call...)...)
		if now.code != 0 || !strings.Contains(now.stdout, "req-second") {
			t.Fatalf("khub %v:\n%s", call, now)
		}
		if then.code != 0 || !strings.Contains(then.stdout, "req-first") || strings.Contains(then.stdout, "req-second") {
			t.Errorf("khub --at HEAD~1 %v:\n%s", call, then)
		}
	}

	file := filepath.Join(ws, "knowledge", "requirements", "req-first.md")
	if err := os.WriteFile(file, []byte("not an entity\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for dir, arg := range map[string]string{
		ws: "knowledge/requirements/req-first.md", filepath.Dir(file): "req-first.md", t.TempDir(): file,
	} {
		r := runCLI(t, self, dir, false, "-C", ws, "--at", "HEAD", "get", "--path", arg)
		if r.code != 0 || !strings.Contains(r.stdout, `"first"`) {
			t.Errorf("get --path %s:\n%s", arg, r)
		}
	}
	for _, arg := range []string{"knowledge/requirements/none.md", "../outside.md"} {
		if r := runCLI(t, self, ws, false, "--at", "HEAD", "get", "--path", arg); r.code != 2 || strings.Contains(r.String(), snapshotPrefix) {
			t.Errorf("get --path %s:\n%s", arg, r)
		}
	}
}

// The envelope conform scores is a file of today, and the workspace it is
// scored against is the commit's.
func TestConformScoresAgainstTheCommit(t *testing.T) {
	self, ws := atWorkspace(t)
	envelope := `{"entities": [{"type": "requirement", "fields": {"title": "second", "kind": "functional"}, "body": "The ledger balances."}]}`
	if err := os.WriteFile(filepath.Join(ws, "envelope.json"), []byte(envelope), 0o644); err != nil {
		t.Fatal(err)
	}
	now := runCLI(t, self, ws, false, "schema", "conform", "envelope.json")
	if now.code != 1 || !strings.Contains(now.stdout, "req-second") {
		t.Errorf("the id is taken today:\n%s", now)
	}
	then := runCLI(t, self, ws, false, "--at", "2025-06-02", "schema", "conform", "envelope.json")
	if then.code != 0 || !strings.Contains(then.stdout, `"conformant": 1`) {
		t.Errorf("the id was free at the commit:\n%s", then)
	}
	for _, args := range [][]string{{"--at", "HEAD", "schema", "scaffold"}, {"--as-of", "2025-06-02", "schema", "scaffold"}} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 || !strings.Contains(r.stdout, `"requirement"`) {
			t.Errorf("khub %v:\n%s", args, r)
		}
	}
}
