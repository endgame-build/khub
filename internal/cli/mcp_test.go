package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/spf13/cobra"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// notMcpTools are the commands `khub mcp` leaves out: the ones that write, the
// operator commands a person runs, and the two halves of an extraction, which
// passes its result as a file. doctor writes a probe file on Windows.
var notMcpTools = []string{
	"init", "upgrade", "add", "edit", "link", "unlink", "remove", "verify", "import", "schema snapshot", "schema scaffold", "schema conform",
	"reindex", "export", "viz", "serve", "mcp", "doctor", "backfill", "wire", "completion",
}

func TestMcpExposesEachReadCommand(t *testing.T) {
	seen := map[string]bool{}
	var walk func(prefix string, cmd *cobra.Command)
	walk = func(prefix string, cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			if sub.Hidden || sub.Name() == "" {
				continue
			}
			name := strings.TrimSpace(prefix + " " + sub.Name())
			seen[name] = true
			spec, exposed := mcpSpecs[name]
			if exposed == slices.Contains(notMcpTools, name) {
				t.Errorf("command %q must be in exactly one of mcpSpecs and notMcpTools", name)
			}
			for _, option := range spec.writes {
				if sub.Flags().Lookup(option) == nil {
					t.Errorf("mcpSpecs[%q].writes names --%s, which the command does not have", name, option)
				}
			}
			walk(name, sub)
		}
	}
	walk("", newRoot())
	for name := range mcpSpecs {
		if !seen[name] {
			t.Errorf("mcpSpecs names %q, which is no command", name)
		}
	}
}

// An option whose help line speaks of writing or saving must be one the tool
// withholds, so a new write option on a read command does not slip through.
func TestMcpOffersNoWriteOption(t *testing.T) {
	for _, tool := range mcpTools(newRoot()) {
		names := map[string]bool{}
		for _, a := range tool.args {
			if names[a.name] {
				t.Errorf("%s has two arguments named %q", tool.name, a.name)
			}
			names[a.name] = true
			usage := strings.ToLower(a.usage)
			for _, word := range []string{"save", "overwrite", "record a", "write nothing"} {
				if strings.Contains(usage, word) {
					t.Errorf("%s offers %q, whose help says it writes: %s", tool.name, a.name, a.usage)
				}
			}
		}
	}
}

func TestMcpArgv(t *testing.T) {
	tools := map[string]mcpTool{}
	for _, tool := range mcpTools(newRoot()) {
		tools[tool.name] = tool
	}
	for _, c := range []struct{ tool, args, want string }{
		{"khub_status", `{}`, `status --format=json`},
		{"khub_schema_show", `{"type":"x"}`, `schema show --format=json -- x`},
		{"khub_get", `{"id":["a","b"],"edges":true}`, `get --format=json --edges=true -- a b`},
		{"khub_get", `{"id":"a"}`, `get --format=json -- a`},
		{"khub_query", `{"in_count":[">=2","<9"],"limit":3.0,"type":null}`, `query --format=json --in-count=>=2 --in-count=<9 --limit=3`},
		{"khub_query", `{"fields":{"some-field":"--save-as=x","n":4,"f":1.5}}`, `query --format=json -- --some-field=--save-as=x --n=4 --f=1.5`},
		{"khub_query", `{"tag":"--save-as"}`, `query --format=json --tag=--save-as`},
		{"khub_check", `{"changed":true,"require_lenses":true,"path":["a"]}`, `check --format=json --changed=true --require-lenses=true -- a`},
		{"khub_query", `{"save_as":"x"}`, `unknown_argument save_as`},
		{"khub_query", `{"format":"ids"}`, `unknown_argument format`},
		{"khub_review", `{"record":"-"}`, `unknown_argument record`},
		{"khub_status", `{"x":1}`, `unknown_argument x`},
		{"khub_search", `{}`, `invalid_argument text`},
		{"khub_get", `{}`, `invalid_argument id`},
		{"khub_query", `{"type":["a"]}`, `invalid_argument type`},
		{"khub_query", `{"fields":"a"}`, `invalid_argument fields`},
		{"khub_query", `{"fields":{"a=b":"c"}}`, `invalid_argument fields.a=b`},
		{"khub_query", `{"fields":{"a":[1]}}`, `invalid_argument fields.a`},
		{"khub_get", `{"id":[["a"]]}`, `invalid_argument id`},
		{"khub_get", `{"id":["a\u0000"]}`, `invalid_argument id`},
		{"khub_query", `{"limit":"abc"}`, `invalid_argument limit`},
		{"khub_query", `{"limit":2.5}`, `invalid_argument limit`},
		{"khub_query", `{"limit":true}`, `invalid_argument limit`},
		{"khub_query", `{"limit":99999999999999999999}`, `invalid_argument limit`},
		{"khub_query", `{"limit":"5"}`, `query --format=json --limit=5`},
		{"khub_query", `{"orphan":"yes"}`, `invalid_argument orphan`},
		{"khub_query", `{"orphan":false}`, `query --format=json --orphan=false`},
		{"khub_get", `{"id":["a","b","a"]}`, `get --format=json -- a b a`},
	} {
		v, err := canon.DecodeOrderedJSONStrict([]byte(c.args))
		if err != nil {
			t.Fatal(err)
		}
		argv, refused := tools[c.tool].argv(v.(*omap.Map))
		got := strings.Join(argv, " ")
		if refused != nil {
			got = refused.Code + " " + refused.Field
		}
		if got != c.want {
			t.Errorf("%s %s\n got %s\nwant %s", c.tool, c.args, got, c.want)
		}
	}
}

// The generator holds no entity type and no field. A word of a preset may
// still appear in it as a command name or as a key khub's own records use, such
// as title.
func TestMcpGeneratorNamesNoTypeOrField(t *testing.T) {
	own := map[string]bool{}
	var collect func(v any)
	collect = func(v any) {
		switch x := v.(type) {
		case *omap.Map:
			for _, k := range x.Keys() {
				own[k] = true
				collect(x.Value(k))
			}
		case []any:
			for _, item := range x {
				collect(item)
			}
		case string:
			own[x] = true
		}
	}
	for _, tool := range mcpTools(newRoot()) {
		own[strings.Join(tool.path, " ")] = true
		described := tool.describe(nil)
		collect(described.Input)
		collect(described.Output)
	}

	literals := map[string]string{}
	for _, file := range []string{"mcp.go", "mcp_tools.go", "mcp_shapes.go"} {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(parsed, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil {
					literals[s] = file
				}
			}
			return true
		})
	}
	for _, preset := range []string{"build-hub", "firm-ops"} {
		resolved := presetSchema(t, preset)
		for _, name := range resolved.Types.Keys() {
			if file, found := literals[name]; found {
				t.Errorf("%s names the %s type %q", file, preset, name)
			}
		}
		for _, name := range mcpFieldNames(resolved) {
			if file, found := literals[name]; found && !own[name] {
				t.Errorf("%s names the %s field %q", file, preset, name)
			}
		}
	}
}

func presetSchema(t *testing.T, preset string) *schema.ResolvedSchema {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", preset, ".", "--no-wire"); r.code != 0 {
		t.Fatalf("init %s: %s", preset, r)
	}
	resolved, err := introspect.LoadSchema(ws)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

// Every document a parity case records for an exposed command validates
// against that tool's output schema. The schema is closed first, so a key the
// shape does not declare fails here even though it would pass a client.
func TestMcpOutputSchemasMatchParityFixtures(t *testing.T) {
	root := newRoot()
	schemas := map[string]*jsonschema.Schema{}
	for _, tool := range mcpTools(root) {
		schemas[strings.Join(tool.path, " ")] = compileClosed(t, tool.name, tool.describe(nil).Output)
	}
	proven, printed := map[string]bool{}, map[string]bool{}
	cases := filepath.Join("..", "..", "parity", "cases")
	err := filepath.WalkDir(cases, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Name() != "case.yaml" {
			return err
		}
		text, err := canon.ReadText(path)
		if err != nil {
			return err
		}
		doc, err := canon.LoadDoc(text)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		n := 0
		for _, step := range doc.(*omap.Map).Value("steps").([]any) {
			argv, isCall := step.(*omap.Map).Value("argv").([]any)
			if !isCall {
				continue
			}
			n++
			command, schema := exposedCommand(root, argv, schemas)
			base := filepath.Join(filepath.Dir(path), "expected", "steps", fmt.Sprintf("%02d", n))
			exit, err := os.ReadFile(base + ".exit")
			if err != nil {
				return err
			}
			stdout, err := os.ReadFile(base + ".stdout")
			if err != nil {
				return err
			}
			if strings.TrimSpace(string(exit)) == "2" || !json.Valid(stdout) || slices.Contains(argv, any("raw")) {
				continue // a refusal, or a format the tool never asks for
			}
			value, err := jsonschema.UnmarshalJSON(bytes.NewReader(stdout))
			if err != nil {
				return err
			}
			collectKeys(value, printed)
			if schema == nil {
				continue
			}
			proven[command] = true
			if err := schema.Validate(value); err != nil {
				t.Errorf("%s step %d (khub %s): %v", path, n, command, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range mcpTools(root) {
		if command := strings.Join(tool.path, " "); !proven[command] {
			t.Errorf("no parity case prints JSON for khub %s, so its output schema is unproven", command)
		}
		for _, key := range declaredKeys(tool.describe(nil).Output) {
			if !printed[key] {
				t.Errorf("the output schema of %s declares %q, which no parity case prints", tool.name, key)
			}
		}
	}
}

func collectKeys(v any, into map[string]bool) {
	switch x := v.(type) {
	case map[string]any:
		for key, value := range x {
			into[key] = true
			collectKeys(value, into)
		}
	case []any:
		for _, value := range x {
			collectKeys(value, into)
		}
	}
}

// declaredKeys lists the property names an output schema declares at any depth.
func declaredKeys(v any) []string {
	keys := []string{}
	x, ok := v.(*omap.Map)
	if !ok {
		return keys
	}
	for _, holder := range []string{"properties", "$defs"} {
		named, ok := x.Value(holder).(*omap.Map)
		if !ok {
			continue
		}
		if holder == "properties" {
			keys = append(keys, named.Keys()...)
		}
		for _, k := range named.Keys() {
			keys = append(keys, declaredKeys(named.Value(k))...)
		}
	}
	keys = append(keys, declaredKeys(x.Value("items"))...)
	return append(keys, declaredKeys(x.Value("additionalProperties"))...)
}

// exposedCommand finds the exposed command a case step runs, reading past the
// root's own options. A step that writes prints another document.
func exposedCommand(root *cobra.Command, argv []any, schemas map[string]*jsonschema.Schema) (string, *jsonschema.Schema) {
	words := []string{}
	for _, a := range argv {
		words = append(words, fmt.Sprint(a))
	}
	for len(words) > 0 && strings.HasPrefix(words[0], "-") {
		if words[0] == "-C" || words[0] == "--workspace" {
			words = words[1:]
		}
		words = words[min(1, len(words)):]
	}
	cmd, name := root, ""
	for _, w := range words {
		i := slices.IndexFunc(cmd.Commands(), func(c *cobra.Command) bool { return c.Name() == w })
		if i < 0 {
			break
		}
		cmd = cmd.Commands()[i]
		name = strings.TrimSpace(name + " " + w)
	}
	for _, option := range mcpSpecs[name].writes {
		if slices.Contains(words, "--"+option) && name == "review" {
			return name, nil
		}
	}
	return name, schemas[name]
}

func compileClosed(t *testing.T, name string, output *omap.Map) *jsonschema.Schema {
	t.Helper()
	text, err := canon.EncodeCLI(output)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := jsonschema.UnmarshalJSON(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	closeObjects(doc)
	c := jsonschema.NewCompiler()
	if err := c.AddResource(name, doc); err != nil {
		t.Fatal(err)
	}
	compiled, err := c.Compile(name)
	if err != nil {
		t.Fatalf("the output schema of %s does not compile: %v", name, err)
	}
	return compiled
}

// closeObjects reads a name under `properties` or `$defs` as a name, since a
// shape may declare a key called "properties".
func closeObjects(v any) {
	switch x := v.(type) {
	case map[string]any:
		if _, declares := x["properties"].(map[string]any); declares {
			x["additionalProperties"] = false
		}
		for key, value := range x {
			named, ok := value.(map[string]any)
			if !ok || key != "properties" && key != "$defs" {
				closeObjects(value)
				continue
			}
			for _, schema := range named {
				closeObjects(schema)
			}
		}
	case []any:
		for _, value := range x {
			closeObjects(value)
		}
	}
}

// Each tool answers with the bytes the CLI prints for the same call, as text,
// and with the same document as structured content.
func TestMcpAnswersWithTheCLIsBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("starts one process per call")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := repeatWorkspace(t, self)
	calls := []struct {
		tool, args string
		argv       []string
	}{
		{"khub_status", `{}`, []string{"status"}},
		{"khub_get", `{"id":"cmp-c00","edges":true}`, []string{"get", "cmp-c00", "--edges"}},
		{"khub_get", `{"id":["cmp-c04","cmp-c06"]}`, []string{"get", "cmp-c04", "cmp-c06"}},
		{"khub_review", `{}`, []string{"review"}},
		{"khub_query", `{"fields":{"kind":"service"},"limit":5,"receipt":true}`,
			[]string{"query", "--kind", "service", "--limit", "5", "--receipt"}},
		{"khub_query", `{"under":"sys-core","via":"system"}`, []string{"query", "--under", "sys-core", "--via", "system"}},
		{"khub_run", `{"name":"core"}`, []string{"run", "core"}},
		{"khub_search", `{"text":"ledger","also":["shard"]}`, []string{"search", "ledger", "--also", "shard"}},
		{"khub_retrieve", `{"text":"ledger","max_bytes":4000}`, []string{"retrieve", "ledger", "--max-bytes", "4000"}},
		{"khub_neighbors", `{"id":"cmp-c00","in":true,"depth":3}`, []string{"neighbors", "cmp-c00", "--in", "--depth", "3"}},
		{"khub_impact", `{"id":"cmp-c00","reverse":true}`, []string{"impact", "cmp-c00", "--reverse"}},
		{"khub_history", `{"id":"ad-2026-01-15-a4"}`, []string{"history", "ad-2026-01-15-a4"}},
		{"khub_validate", `{"target":"component/cmp-dangle"}`, []string{"validate", "component/cmp-dangle"}},
		{"khub_check", `{"strict":true}`, []string{"check", "--strict"}},
		{"khub_stale", `{}`, []string{"stale"}},
		{"khub_recent", `{"days":10000,"limit":12}`, []string{"recent", "--days", "10000", "--limit", "12"}},
		{"khub_schema", `{}`, []string{"schema"}},
		{"khub_schema_types", `{}`, []string{"schema", "types"}},
		{"khub_schema_show", `{"type":"component"}`, []string{"schema", "show", "component"}},
		{"khub_schema_edges", `{}`, []string{"schema", "edges"}},
		{"khub_schema_base", `{}`, []string{"schema", "base"}},
		{"khub_schema_diff", `{}`, []string{"schema", "diff"}},
		{"khub_schema_jsonschema", `{}`, []string{"schema", "jsonschema"}},
	}
	called := map[string]bool{}
	for _, c := range calls {
		called[c.tool] = true
		want := runCLI(t, self, ws, false, append(c.argv, "--format", "json")...)
		if want.code > 1 {
			t.Fatalf("khub %v refused: %s", c.argv, want)
		}
		got := callTool(t, self, ws, c.tool, c.args)
		if got.IsError || len(got.Content) == 0 || got.Content[0].Text != want.stdout {
			t.Errorf("%s %s does not answer with the bytes of khub %v", c.tool, c.args, c.argv)
			continue
		}
		var structured, printed any
		if err := json.Unmarshal(got.StructuredContent, &structured); err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		if err := json.Unmarshal([]byte(want.stdout), &printed); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(structured, printed) {
			t.Errorf("%s: the structured content is not the document khub %v prints", c.tool, c.argv)
		}
	}
	for _, tool := range mcpTools(newRoot()) {
		if !called[tool.name] {
			t.Errorf("%s has no call in this test", tool.name)
		}
	}
}

// A tool reads a partial clone without fetching, and says so when that leaves
// an entity undated.
func TestMcpFetchesNothingInAPartialClone(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com",
			"-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v", args, err)
		}
		return string(out)
	}
	top := t.TempDir()
	source, clone := filepath.Join(top, "source"), filepath.Join(top, "clone")
	if r := runCLI(t, self, top, false, "init", "build-hub", source, "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	// Only git can date an entity whose file holds no date.
	entity := filepath.Join(source, "knowledge", "components", "cmp-undated.md")
	if err := os.MkdirAll(filepath.Dir(entity), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entity, []byte("---\ntype: component\ntitle: Undated\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(source, "init", "-q")
	git(source, "config", "uploadpack.allowFilter", "true")
	git(source, "add", "-A")
	git(source, "commit", "-q", "-m", "one")
	for _, text := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(source, "notes.txt"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		git(source, "add", "-A")
		git(source, "commit", "-q", "-m", text)
	}
	git(top, "clone", "-q", "--filter=tree:0", "file://"+filepath.ToSlash(source), clone)
	objects := func() string {
		return git(clone, "cat-file", "--batch-all-objects", "--batch-check")
	}
	before := objects()
	for _, tool := range []string{"khub_recent", "khub_stale"} {
		got := callTool(t, self, clone, tool, `{}`)
		if got.IsError || len(got.Content) != 2 || !strings.Contains(got.Content[1].Text, "partial clone") {
			t.Errorf("%s does not say that history is missing: %+v", tool, got.Content)
		}
	}
	if objects() != before {
		t.Error("a tool call fetched objects")
	}
}

// Impact follows one relation, so nothing may offer it as the whole answer to
// what depends on an entity.
func TestMcpSaysWhatImpactFollows(t *testing.T) {
	impact := mcpSpecs["impact"].describe
	for _, word := range []string{"one relation", "depends_on", "predicate", "khub_neighbors"} {
		if !strings.Contains(impact, word) {
			t.Errorf("khub_impact's description does not say %q: %s", word, impact)
		}
	}
	if !strings.Contains(mcpInstructions, "khub_impact follows depends_on, or the predicate you name") {
		t.Error("the instructions do not say which relation khub_impact follows")
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	for _, args := range [][]string{
		{"init", "build-hub", ".", "--no-wire"},
		{"add", "system", "--title", "Core", "--id", "core"},
		{"add", "component", "--title", "Gate", "--kind", "service", "--system", "core"},
	} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 {
			t.Fatal(r)
		}
	}
	id := "system/core"
	for args, found := range map[string]bool{
		`{"id":"` + id + `","reverse":true}`:                      false,
		`{"id":"` + id + `","reverse":true,"predicate":"system"}`: true,
	} {
		got := callTool(t, self, ws, "khub_impact", args)
		if got.IsError || strings.Contains(string(got.StructuredContent), "cmp-gate") != found {
			t.Errorf("khub_impact %s finds the component: want %v: %+v", args, found, got.Content)
		}
	}
	if got := callTool(t, self, ws, "khub_neighbors", `{"id":"`+id+`"}`); !strings.Contains(string(got.StructuredContent), "cmp-gate") {
		t.Errorf("khub_neighbors misses the component: %+v", got.Content)
	}
}

// An answer past the limit is refused with a code and the way out, and the
// instructions and the docs state the limit the server holds.
func TestMcpRefusesAnAnswerPastTheLimit(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte(strings.Repeat("word ", mcpMaxAnswer/5)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "build-hub", ".", "--no-wire"},
		{"add", "component", "--title", "Large", "--kind", "service", "--body-file", body},
	} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 {
			t.Fatal(r)
		}
	}
	got := callTool(t, self, ws, "khub_get", `{"id":["cmp-large"]}`)
	if !got.IsError || len(got.Content) != 1 || !strings.Contains(got.Content[0].Text, `"answer_too_large"`) ||
		!strings.Contains(got.Content[0].Text, "narrow the call with id\"") {
		t.Errorf("an answer past the limit: refused %v, %.300s", got.IsError, got.Content)
	}
	if got := callTool(t, self, ws, "khub_query", `{}`); got.IsError {
		t.Errorf("an answer inside the limit is refused: %+v", got.Content)
	}
	docs, err := os.ReadFile("../../docs/cli.md")
	if err != nil {
		t.Fatal(err)
	}
	if mcpMaxAnswer != 1<<20 || !strings.Contains(mcpInstructions, "over 1 MiB is refused") || !strings.Contains(string(docs), "larger than 1,048,576 bytes") {
		t.Error("the limit, the instructions and docs/cli.md disagree")
	}
}

// One entity named through many spellings costs the memory of one, and the
// answer that repeats it is refused by its size.
func TestMcpManySpellingsOfOneEntity(t *testing.T) {
	if testing.Short() || raceEnabled() {
		t.Skip("measures a child's memory")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	body := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(body, []byte(strings.Repeat("word ", 400_000)), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "build-hub", ".", "--no-wire"},
		{"add", "component", "--title", "Large", "--kind", "service", "--body-file", body},
	} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 {
			t.Fatal(r)
		}
	}
	var record []struct{ Path string }
	if r := runCLI(t, self, ws, false, "get", "cmp-large", "cmp-large", "--format", "json"); r.code != 0 {
		t.Fatal(r)
	} else if err := json.Unmarshal([]byte(r.stdout), &record); err != nil {
		t.Fatal(err)
	}
	var spellings []string
	for i := range 150 {
		spellings = append(spellings, strings.Repeat("./", i)+record[0].Path)
	}
	list, err := json.Marshal(spellings)
	if err != nil {
		t.Fatal(err)
	}
	got := callTool(t, self, ws, "khub_get", `{"path":true,"id":`+string(list)+`}`)
	if !got.IsError || !strings.Contains(got.Content[0].Text, `"answer_too_large"`) {
		t.Errorf("many spellings of a large entity: refused %v, %.300s", got.IsError, got.Content)
	}

	cmd := exec.Command(self, append([]string{"get", "--path", "--edges", "--format", "json"}, spellings...)...)
	cmd.Dir, cmd.Env = ws, cliEnv(false)
	if err := cmd.Run(); err != nil { // the output is dropped
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return // Rusage has no peak there
	}
	peak := reflect.ValueOf(cmd.ProcessState.SysUsage()).Elem().FieldByName("Maxrss").Int()
	if runtime.GOOS != "darwin" {
		peak <<= 10 // KiB, where darwin counts bytes
	}
	if peak > 150<<20 {
		t.Errorf("150 mentions of a 2 MB entity took %d MB", peak>>20)
	}
}

// The record of an entity named again, its edges included, is the same record.
func TestGetSharesARepeatedRecord(t *testing.T) {
	one, other := &entity.EntityView{Edges: []entity.Edge{{Predicate: "uses"}}}, &entity.EntityView{}
	records := getRecords("", []*entity.EntityView{one, other, one})
	if records[0] != records[2] || records[0] == records[1] {
		t.Error("a repeated entity has a record of its own")
	}
}

// A list that would pass the limit leaves the schema's field names out.
func TestMcpListFitsAnAnswer(t *testing.T) {
	size := func(resolved *schema.ResolvedSchema) (int, bool) {
		n, named := 0, false
		for _, tool := range mcpDescribe(mcpTools(newRoot()), resolved) {
			for _, part := range []*omap.Map{tool.Input, tool.Output} {
				text, err := canon.EncodeCLI(part)
				if err != nil {
					t.Fatal(err)
				}
				n, named = n+len(text), named || strings.Contains(text, "propertyNames")
			}
		}
		return n, named
	}
	resolved := presetSchema(t, "build-hub")
	if n, named := size(resolved); n > mcpMaxAnswer || !named {
		t.Errorf("a preset's list takes %d bytes, with field names: %v", n, named)
	}
	component, _ := resolved.Types.Get("component")
	kind, _ := component.Attributes.Get("kind")
	for i := range 40_000 {
		component.Attributes.Set("a_field_with_a_long_name_"+strconv.Itoa(i), kind)
	}
	if n, named := size(resolved); n > mcpMaxAnswer || named {
		t.Errorf("a large schema's list takes %d bytes, with field names: %v", n, named)
	}
}

// The arguments a refusal suggests are ones the tool takes.
func TestMcpNarrowsWithItsOwnArguments(t *testing.T) {
	for _, tool := range mcpTools(newRoot()) {
		for _, name := range slices.Concat(tool.spec.narrows, tool.spec.widens) {
			if !slices.Contains(tool.argNames(), name) {
				t.Errorf("%s suggests %q, which it does not take", tool.name, name)
			}
		}
	}
}

// What cannot be put on a command line refuses by code, before or as khub starts.
func TestMcpRefusesWhatNoCommandLineHolds(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", "build-hub", ".", "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	calls := map[string][2]string{
		"NUL in a field name": {"khub_query", `{"fields":{"a\u0000b":"c"}}`},
		"NUL in a value":      {"khub_query", `{"fields":{"a":"b\u0000"}}`},
		"3 MB of text":        {"khub_search", `{"text":"` + strings.Repeat("word ", 600_000) + `"}`},
	}
	for name, c := range calls {
		got := callTool(t, self, ws, c[0], c[1])
		if !got.IsError || !strings.Contains(got.Content[0].Text, `"invalid_argument"`) {
			t.Errorf("%s: %.300s", name, got.Content)
		}
	}
}

// A refusal repeats the name it refuses, but not a long one whole. A control
// character takes six bytes in the envelope.
func TestMcpRefusalIsShort(t *testing.T) {
	name := strings.Repeat("\x7f", 100_000)
	for _, args := range []string{
		`{"` + name + `":1}`,
		`{"` + name + `":1,"` + name + `":1}`,
		`{"fields":{"` + name + `":[]}}`,
	} {
		for _, tool := range mcpTools(newRoot()) {
			parsed, refused := tool.arguments([]byte(args))
			if refused == nil {
				_, refused = tool.argv(parsed)
			}
			if refused == nil {
				t.Fatalf("%s took an unknown argument", tool.name)
			}
			if text := mcpRefusal(refused).JSON; len(text) > 8000 {
				t.Errorf("%s refuses with %d bytes", tool.name, len(text))
			}
		}
	}
}

// A call that only refuses waits for a slot too, since reading its arguments
// takes memory.
func TestMcpRefusalTakesASlot(t *testing.T) {
	calls := mcpCalls{slots: make(chan struct{}, 1)}
	calls.slots <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := calls.run(ctx, mcpTools(newRoot())[0], []byte(`{"nothing":1}`)); !strings.Contains(strings.Join(got.Notes, ""), "cancelled") {
		t.Errorf("a call without a slot is answered with %+v", got)
	}
}

// A path is judged only beside changed, and the tool says so.
func TestMcpSaysThatAPathNeedsChanged(t *testing.T) {
	for _, tool := range mcpTools(newRoot()) {
		if tool.name != "khub_review" && tool.name != "khub_check" {
			continue
		}
		i := slices.IndexFunc(tool.args, func(a mcpArg) bool { return a.name == "path" })
		if i < 0 || !tool.args[i].list || !strings.Contains(tool.args[i].usage, "needs changed") {
			t.Errorf("%s does not say that path needs changed: %+v", tool.name, tool.args)
		}
	}
}

// A usage error reaches the model as its message, without the box around it.
func TestUnboxRich(t *testing.T) {
	for _, message := range []string{
		"Missing option '--by'.",
		"Got unexpected extra argument(s) (a b c); pass paths after --changed, one after another, as many as there are.",
		"No such option: --" + strings.Repeat("x", 200) + " and more",
	} {
		if got := unboxRich("Usage: khub x\nTry 'khub x --help' for help.\n" + richBox("Error", message) + "\n"); got != message {
			t.Errorf("unboxRich = %q, want %q", got, message)
		}
	}
	if got := unboxRich("plain\n"); got != "plain" {
		t.Errorf("unboxRich without a box = %q", got)
	}
}

// Cancelling a call stops what khub started too. The inner process holds the
// output pipe open, so runGroup returns early only once it is gone.
func TestRunGroupStopsTheWholeGroup(t *testing.T) {
	argv := []string{"sh", "-c", "echo up; sleep 60; echo down"}
	if runtime.GOOS == "windows" {
		argv = []string{"cmd", "/c", "ping -n 60 127.0.0.1 & echo down"}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := cappedBuffer{max: 1, full: cancel} // cancels at the first output
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout = &started
	begin := time.Now()
	if err := runGroup(cmd); err == nil {
		t.Error("the cancelled command succeeded")
	}
	if took := time.Since(begin); took > 20*time.Second {
		t.Errorf("a process outlived its cancelled call by %v", took)
	}
}

// A tool that lists no required argument answers a call that sends none, or
// refuses for a reason its description or the workspace gives.
func TestMcpNamesItsRequiredArguments(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", "build-hub", ".", "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	for _, tool := range mcpTools(newRoot()) {
		if slices.ContainsFunc(tool.args, func(a mcpArg) bool { return a.required }) {
			continue
		}
		got := callTool(t, self, ws, tool.name, `{}`)
		if !got.IsError {
			continue
		}
		if text := got.Content[0].Text; !strings.Contains(text, `"no_seed"`) && !strings.Contains(text, `"no_schema_snapshot"`) {
			t.Errorf("%s lists no required argument and refuses a call without one: %s", tool.name, text)
		}
	}
}

// Arguments that are no object, or that give one key twice, refuse in the
// envelope every other bad argument gets.
func TestMcpRefusesArgumentsThatAreNoObject(t *testing.T) {
	tool := mcpTools(newRoot())[0]
	for raw, want := range map[string]string{
		"": "", "null": "", "{}": "",
		"[1]":           "Argument 'arguments' of " + tool.name + " takes an object",
		`{"a":1,"a":2}`: "Argument 'arguments' of " + tool.name + " does not parse: duplicate key 'a'",
	} {
		_, refused := tool.arguments([]byte(raw))
		got := ""
		if refused != nil {
			got = refused.Message
			if refused.Code != "invalid_argument" {
				t.Errorf("%s refuses as %s", raw, refused.Code)
			}
		}
		if got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

// khub_retrieve's description says that it takes either text or id.
func TestMcpRetrieveTakesTextOrID(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	for _, args := range [][]string{
		{"init", "build-hub", ".", "--no-wire"},
		{"add", "component", "--title", "Gate", "--kind", "service"},
	} {
		if r := runCLI(t, self, ws, false, args...); r.code != 0 {
			t.Fatal(r)
		}
	}
	for args, refused := range map[string]bool{
		`{"text":"gate"}`:                   false,
		`{"id":["cmp-gate"]}`:               false,
		`{"text":"gate","id":["cmp-gate"]}`: true,
		`{}`:                                true,
	} {
		if got := callTool(t, self, ws, "khub_retrieve", args); got.IsError != refused {
			t.Errorf("khub_retrieve %s: refused %v, want %v: %+v", args, got.IsError, refused, got.Content)
		}
	}
}

type toolAnswer struct {
	Content           []struct{ Text string }
	StructuredContent json.RawMessage
	IsError           bool
}

const mcpMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28",` +
	`"io.modelcontextprotocol/clientInfo":{"name":"test","version":"0"},"io.modelcontextprotocol/clientCapabilities":{}}`

func callTool(t *testing.T, self, ws, tool, args string) toolAnswer {
	t.Helper()
	cmd := exec.Command(self, "mcp")
	cmd.Dir, cmd.Env = ws, cliEnv(false)
	cmd.Stdin = strings.NewReader(fmt.Sprintf(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":%s,%s}}`+"\n", tool, args, mcpMeta))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	var answer struct{ Result toolAnswer }
	if err := json.Unmarshal(out, &answer); err != nil {
		t.Fatalf("%s: %v\n%s", tool, err, out)
	}
	return answer.Result
}

// The server speaks over its two pipes alone. Linux names an open socket in
// /proc, so this looks at a server that has just answered.
func TestMcpOpensNoSocket(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads /proc")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if r := runCLI(t, self, ws, false, "init", "build-hub", ".", "--no-wire"); r.code != 0 {
		t.Fatal(r)
	}
	cmd := exec.Command(self, "mcp")
	cmd.Dir, cmd.Env = ws, cliEnv(false)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	fmt.Fprintf(stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{%s}}`+"\n", mcpMeta)
	if _, err := stdout.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	dir := fmt.Sprintf("/proc/%d/fd", cmd.Process.Pid)
	open, err := os.ReadDir(dir)
	if err != nil || len(open) < 3 {
		t.Fatalf("could not list the server's descriptors: %v", err)
	}
	for _, fd := range open {
		if target, _ := os.Readlink(filepath.Join(dir, fd.Name())); strings.HasPrefix(target, "socket:") {
			t.Errorf("the server holds a socket: fd %s", fd.Name())
		}
	}
}
