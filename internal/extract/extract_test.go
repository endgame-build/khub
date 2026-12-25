package extract

// Scaffold and Conform over the shipped presets: firm-ops for the attribute
// kinds, enums, patterns, union and many relations; build-hub for templates
// and id schemes. Shapes are asserted field by field; the CLI bytes are the
// parity fixtures' job (parity/cases/ingest).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/introspect/introspecttest"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/workspace"
)

func wsFor(t *testing.T, preset string) string {
	t.Helper()
	root := t.TempDir()
	if _, err := workspace.Init(preset, root, workspace.InitOptions{}); err != nil {
		t.Fatalf("init %s: %v", preset, err)
	}
	return root
}

func create(t *testing.T, root, typeName string, pairs ...string) {
	t.Helper()
	f := omap.New()
	for i := 0; i+1 < len(pairs); i += 2 {
		f.Set(pairs[i], pairs[i+1])
	}
	if _, err := entity.Create(root, typeName, entity.CreateOpts{Fields: f, UseTemplate: true}); err != nil {
		t.Fatalf("create %s: %v", typeName, err)
	}
}

func scaffold(t *testing.T, root string, only ...string) *omap.Map {
	t.Helper()
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		t.Fatal(err)
	}
	prov, err := workspace.Provenance(root)
	if err != nil {
		t.Fatal(err)
	}
	view, err := Scaffold(root, resolved, prov, only, addOptions)
	if err != nil {
		t.Fatal(err)
	}
	return view
}

func typeNamed(t *testing.T, view *omap.Map, name string) *omap.Map {
	t.Helper()
	types, _ := view.Get("types")
	for _, tv := range types.([]any) {
		m := tv.(*omap.Map)
		if n, _ := m.Get("name"); n == name {
			return m
		}
	}
	t.Fatalf("no type %s in the scaffold", name)
	return nil
}

func rowNamed(t *testing.T, tv *omap.Map, list, name string) *omap.Map {
	t.Helper()
	rows, _ := tv.Get(list)
	for _, r := range rows.([]any) {
		m := r.(*omap.Map)
		if n, _ := m.Get("name"); n == name {
			return m
		}
	}
	t.Fatalf("no %s named %s", list, name)
	return nil
}

func value(m *omap.Map, key string) any {
	v, _ := m.Get(key)
	return v
}

func strs(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		out = append(out, it.(string))
	}
	return out
}

// Every attribute kind, enum, pattern, default and required flag, every
// stored relation with its targets and cardinality, in declaration order;
// the supplied base fields left out; no derived inverse.
func TestScaffoldWalksTheResolvedSchema(t *testing.T) {
	root := wsFor(t, "firm-ops")
	view := scaffold(t, root)
	prov := value(view, "provenance").(*omap.Map)
	if p, _ := prov.Get("preset"); p != "firm-ops" {
		t.Errorf("provenance preset = %v", p)
	}
	env := value(view, "envelope").(*omap.Map)
	wantSupplied := strings.Join(append(entity.WriteSupplied(), "status", "author"), ",")
	if got := strs(value(env, "supplied")); strings.Join(got, ",") != wantSupplied {
		t.Errorf("supplied = %v", got)
	}
	if rules := strs(value(env, "rules")); len(rules) != len(Rules) {
		t.Errorf("rules = %d, want %d", len(rules), len(Rules))
	}
	if keys := view.Keys(); strings.Join(keys, ",") != "provenance,envelope,types" {
		t.Errorf("top-level order = %v", keys)
	}

	project := typeNamed(t, view, "project")
	if w := value(project, "when"); w == nil || !strings.Contains(w.(string), "work is agreed") {
		t.Errorf("when = %v", w)
	}
	if s := value(project, "id_shape"); s != "slug" {
		t.Errorf("id_shape = %v", s)
	}
	for _, name := range entity.WriteSupplied() {
		rows, _ := project.Get("fields")
		for _, r := range rows.([]any) {
			if n, _ := r.(*omap.Map).Get("name"); n == name {
				t.Errorf("supplied field %s listed as a field to fill", name)
			}
		}
	}
	title := rowNamed(t, project, "fields", "title")
	if value(title, "kind") != "text" || value(title, "required") != true || value(title, "enum") != nil {
		t.Errorf("title row = %v", title.Keys())
	}
	if keys := title.Keys(); strings.Join(keys, ",") != "name,kind,required,enum,pattern,default,items" {
		t.Errorf("field key order = %v", keys)
	}
	active := rowNamed(t, project, "fields", "active")
	if value(active, "kind") != "bool" || value(active, "default") != true {
		t.Errorf("bool with default: kind=%v default=%v", value(active, "kind"), value(active, "default"))
	}
	source := rowNamed(t, project, "fields", "source")
	if got := strs(value(source, "enum")); len(got) != 6 || got[0] != "referral" {
		t.Errorf("enum = %v", got)
	}
	repo := rowNamed(t, project, "fields", "external_repo")
	if value(repo, "pattern") != "^[a-z0-9-]+/[a-z0-9-]+$" {
		t.Errorf("pattern = %v", value(repo, "pattern"))
	}
	team := rowNamed(t, project, "relations", "team")
	if value(team, "many") != true || value(team, "required") != false || strs(value(team, "to"))[0] != "person" {
		t.Errorf("team relation = %v", team)
	}
	client := rowNamed(t, project, "relations", "client")
	if value(client, "many") != false || value(client, "required") != true {
		t.Errorf("client relation = %v", client)
	}
	related := rowNamed(t, project, "relations", "related")
	if got := strs(value(related, "to")); len(got) != 1 || got[0] != "any" {
		t.Errorf("any relation to = %v", got)
	}
	if keys := related.Keys(); strings.Join(keys, ",") != "name,to,many,required,path_refs" || value(related, "path_refs") != false {
		t.Errorf("relation row = %v path_refs=%v", keys, value(related, "path_refs"))
	}
	if value(project, "body") != nil {
		t.Errorf("firm-ops declares no template; body = %v", value(project, "body"))
	}

	meeting := typeNamed(t, view, "meeting")
	engagement := rowNamed(t, meeting, "relations", "engagement")
	if got := strs(value(engagement, "to")); strings.Join(got, ",") != "opportunity,project,partnership" {
		t.Errorf("union relation to = %v", got)
	}
	if k := value(rowNamed(t, meeting, "fields", "date"), "kind"); k != "datetime" {
		t.Errorf("datetime kind = %v", k)
	}
	if k := value(rowNamed(t, meeting, "fields", "attendees"), "kind"); k != "list" {
		t.Errorf("list kind = %v", k)
	}
	if k := value(rowNamed(t, typeNamed(t, view, "fragment"), "fields", "confidence"), "kind"); k != "number" {
		t.Errorf("number kind = %v", k)
	}
	for _, tv := range value(view, "types").([]any) {
		for _, r := range value(tv.(*omap.Map), "relations").([]any) {
			if _, has := r.(*omap.Map).Get("derived"); has {
				t.Errorf("a derived inverse leaked into the contract")
			}
		}
	}
}

// custom is a workspace over a schema in khub's own vocabulary.
func custom(t *testing.T, text string) string {
	t.Helper()
	root := wsFor(t, "firm-ops")
	for _, layer := range []string{"ontology.yaml", "policy.yaml", "storage.yaml"} {
		if err := os.Remove(filepath.Join(root, ".khub", layer)); err != nil {
			t.Fatal(err)
		}
	}
	introspecttest.WriteSchema(t, filepath.Join(root, ".khub"), text)
	return root
}

// A list's row says what each item must be, a type that takes file paths says
// so, and a name no add call can set is left out: an option of add, a name
// declared with a '-', and a list of lists.
func TestScaffoldAsksForWhatAddCanSet(t *testing.T) {
	root := custom(t, `version: "1.0.0"
ontology:
  entities:
    note:
      attributes:
        name: { type: text, required: true }
        sizes: { type: list, items: { enum: [s, m] } }
        codes: { type: list, items: { pattern: "^[a-z]+$" } }
        counts: { type: list, items: { type: number } }
        labels: { type: list }
        grid: { type: list, items: { type: list } }
        format: { type: text, required: true }
        ext-id: { type: text, required: true }
      relations:
        cites: { to: any, many: true }
        by: { to: note }
        part-of: { to: note }
    memo:
      attributes:
        name: { type: text }
      relations:
        cites: { to: any, many: true }
policy:
  note: { path_refs: true }
storage:
  note: { layout: file, path: notes }
  memo: { layout: file, path: memos }
`)
	view := scaffold(t, root)
	note := typeNamed(t, view, "note")
	for name, want := range map[string]string{
		"sizes": "text|s,m|<nil>", "codes": "text||^[a-z]+$", "counts": "number||<nil>",
	} {
		items, ok := value(rowNamed(t, note, "fields", name), "items").(*omap.Map)
		if !ok {
			t.Errorf("%s: no item rules", name)
			continue
		}
		got := fmt.Sprintf("%v|%s|%v", value(items, "kind"), strings.Join(strs(value(items, "enum")), ","), value(items, "pattern"))
		if got != want {
			t.Errorf("%s items = %s, want %s", name, got, want)
		}
	}
	for _, name := range []string{"labels", "name"} {
		if items := value(rowNamed(t, note, "fields", name), "items"); items != nil {
			t.Errorf("%s declares no item rules, items = %v", name, items)
		}
	}
	names := func(list string) string {
		var out []string
		for _, r := range value(note, list).([]any) {
			out = append(out, value(r.(*omap.Map), "name").(string))
		}
		return "," + strings.Join(out, ",") + ","
	}
	for _, name := range []string{"format", "ext-id", "grid"} {
		if strings.Contains(names("fields"), ","+name+",") {
			t.Errorf("the scaffold asks for %s, which no add call can set", name)
		}
	}
	for _, name := range []string{"by", "part-of"} {
		if strings.Contains(names("relations"), ","+name+",") {
			t.Errorf("the scaffold asks for relation %s, which no add call can set", name)
		}
	}
	if value(rowNamed(t, note, "relations", "cites"), "path_refs") != true ||
		value(rowNamed(t, typeNamed(t, view, "memo"), "relations", "cites"), "path_refs") != false {
		t.Error("path_refs does not follow the type's policy")
	}

	// conform refuses each of them, under the key as the entry spells it.
	report := conform(t, root, `{"entities": [
	  {"type": "note", "fields": {"name": "A", "format": "x"}},
	  {"type": "note", "fields": {"name": "B", "ext-id": "42"}},
	  {"type": "note", "fields": {"name": "C"}, "relations": {"by": ["a"]}},
	  {"type": "note", "fields": {"name": "D"}, "relations": {"part-of": ["a"]}}
	]}`)
	for i, want := range []struct{ field, reason string }{
		{"format", "'format' is an option of `khub add`"},
		{"ext-id", "`khub add` reads 'ext-id' as 'ext_id'"},
		{"by", "'by' is an option of `khub add`"},
		{"part-of", "`khub add` reads 'part-of' as 'part_of'"},
	} {
		er := report.Entities[i]
		if er.OK || len(er.Errors) != 1 || !strings.HasPrefix(errorOn(er, want.field), want.reason) {
			t.Errorf("#%d = %+v, want %s: %s", i, er, want.field, want.reason)
		}
	}
}

// --type narrows and orders; an unknown name refuses with the declared types.
func TestScaffoldTypeFilter(t *testing.T) {
	root := wsFor(t, "firm-ops")
	view := scaffold(t, root, "person", "client", "person")
	types := value(view, "types").([]any)
	if len(types) != 2 || value(types[0].(*omap.Map), "name") != "person" || value(types[1].(*omap.Map), "name") != "client" {
		t.Errorf("filtered types = %v", types)
	}
	resolved, _ := introspect.LoadSchema(root)
	prov, _ := workspace.Provenance(root)
	_, err := Scaffold(root, resolved, prov, []string{"widget"}, addOptions)
	var located *errs.Located
	if !errors.As(err, &located) || located.Code != "unknown_type" {
		t.Fatalf("want unknown_type, got %v", err)
	}
	if !strings.Contains(located.Message, "firm-ops schema. Known types: case-study, client") {
		t.Errorf("message = %s", located.Message)
	}
}

// A templated type lists its sections with the optional flag and hint; an
// empty contract lists none; a template that does not parse reports null
// sections; a prefixed, dated type renders its id shape.
func TestScaffoldBodyAndIDShape(t *testing.T) {
	root := wsFor(t, "build-hub")
	view := scaffold(t, root, "adr", "requirement")
	adr := typeNamed(t, view, "adr")
	if s := value(adr, "id_shape"); s != "ad-YYYY-MM-DD-slug" {
		t.Errorf("id_shape = %v", s)
	}
	body := value(adr, "body").(*omap.Map)
	if value(body, "template") != "adr" {
		t.Errorf("template = %v", value(body, "template"))
	}
	sections := value(body, "sections").([]any)
	if len(sections) != 5 {
		t.Fatalf("sections = %d", len(sections))
	}
	ctx := sections[0].(*omap.Map)
	if value(ctx, "heading") != "Context" || value(ctx, "optional") != false || value(ctx, "hint") == nil {
		t.Errorf("first section = %v", ctx)
	}
	if wc := value(value(ctx, "rules").(*omap.Map), "word_count").(*omap.Map); value(wc, "min") != int64(25) || value(wc, "max") != nil {
		t.Errorf("word_count rule = %v", wc)
	}
	alt := sections[1].(*omap.Map)
	if value(alt, "heading") != "Alternatives" || value(alt, "optional") != true || value(alt, "rules") != nil {
		t.Errorf("optional section without rules = %v", alt)
	}
	decision := value(sections[2].(*omap.Map), "rules").(*omap.Map)
	if got := strs(value(decision, "forbidden_text")); len(got) != 1 || !strings.HasPrefix(got[0], "/\\b(tbd") {
		t.Errorf("forbidden_text rule = %v", got)
	}
	if _, has := decision.Get("required_text"); has {
		t.Errorf("a rule the section does not declare should be absent: %v", decision.Keys())
	}
	req := typeNamed(t, view, "requirement")
	reqBody := value(req, "body").(*omap.Map)
	if got := value(reqBody, "sections").([]any); len(got) != 0 {
		t.Errorf("an empty contract lists sections = %v", got)
	}

	if err := os.WriteFile(filepath.Join(root, ".khub", "templates", "adr.yaml"), []byte("sections: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := value(typeNamed(t, scaffold(t, root, "adr"), "adr"), "body").(*omap.Map)
	if value(broken, "sections") != nil {
		t.Errorf("a broken template should report null sections, got %v", value(broken, "sections"))
	}
}

// addOptions stands in for the options of `khub add`, which the command tree
// names.
var addOptions = []string{"id", "by", "body", "body-file", "draft", "dry-run", "format"}

func conform(t *testing.T, root, doc string) *Report {
	t.Helper()
	env, err := ParseEnvelope([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	report, err := Conform(root, env, addOptions)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func seeded(t *testing.T) string {
	t.Helper()
	root := wsFor(t, "firm-ops")
	create(t, root, "client", "name", "Initech", "aliases", "INTC")
	create(t, root, "client", "name", "Globex")
	create(t, root, "person", "name", "Noor", "role", "partner")
	return root
}

// One entity per verdict the report carries, and the score over them.
func TestConformReportsEachVerdict(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "project", "fields": {"title": "PoV", "active": true, "owner": "noor"}, "relations": {"client": "INTC"}, "confidence": 0.8},
	  {"type": "project", "fields": {"title": "Bad", "source": "pigeon"}, "relations": {"client": "initech", "owner": "noor"}},
	  {"type": "project", "fields": {"title": "Thin"}},
	  {"type": "project", "fields": {"title": "Lost"}, "relations": {"client": "nowhere", "owner": "noor"}},
	  {"type": "project", "fields": {"title": "Two", "external_repo": "not a repo", "active": "banana"}, "relations": {"client": ["initech", "globex"], "owner": "noor", "sponsor": "noor"}},
	  {"type": "project", "fields": {"title": "Typed", "type": "project", "created": "1999-01-01"}, "relations": {"client": "initech", "owner": "noor"}, "confidence": 0.5}
	]}`)
	if len(report.Entities) != 6 || report.Conformant != 2 || report.Score != 0.333 {
		t.Fatalf("summary = %d entities, %d conformant, score %v", len(report.Entities), report.Conformant, report.Score)
	}
	if report.ScoreText() != "0.333" {
		t.Errorf("score text = %s", report.ScoreText())
	}
	e := report.Entities
	if !e[0].OK || len(e[0].Gaps) != 0 || e[0].Index != 0 || e[0].Type != "project" || e[0].ID != "project/pov" || e[0].Confidence != 0.8 {
		t.Errorf("alias-resolved entity should conform: %+v", e[0])
	}
	if e[1].OK || len(e[1].Errors) != 1 || e[1].Errors[0].Field != "source" ||
		!strings.Contains(e[1].Errors[0].Reason, "'pigeon' is not a valid source (referral") {
		t.Errorf("enum violation: %+v", e[1])
	}
	if !e[2].OK || strings.Join(e[2].Gaps, ",") != "client,owner" {
		t.Errorf("missing required is a gap, never a failure: %+v", e[2])
	}
	if e[3].OK || len(e[3].Unresolved) != 1 || e[3].Unresolved[0].Predicate != "client" ||
		e[3].Unresolved[0].Value != "nowhere" ||
		e[3].Unresolved[0].Reason != "No client 'nowhere' to satisfy relation 'client'" ||
		strings.Join(e[3].Gaps, ",") != "client" {
		t.Errorf("unresolved target: %+v", e[3])
	}
	fields := map[string]string{}
	for _, fe := range e[4].Errors {
		fields[fe.Field] = fe.Reason
	}
	if len(fields) != 4 {
		t.Errorf("want pattern, bool, cardinality and predicate errors, got %v", fields)
	}
	if !strings.Contains(fields["external_repo"], "does not match the pattern") {
		t.Errorf("pattern: %q", fields["external_repo"])
	}
	if fields["active"] != "'banana' is not a valid bool for active" {
		t.Errorf("bool kind: %q", fields["active"])
	}
	if fields["client"] != "single-valued relation has multiple values" {
		t.Errorf("cardinality: %q", fields["client"])
	}
	if fields["sponsor"] != "Predicate 'sponsor' is not legal for type 'project'" {
		t.Errorf("undeclared predicate: %q", fields["sponsor"])
	}
	if e[5].OK || len(e[5].Errors) != 2 || e[5].Errors[0].Field != "type" ||
		e[5].Errors[0].Reason != "'type' is supplied by khub on write; leave it out of fields" ||
		e[5].Errors[1].Field != "created" || e[5].Confidence != 0.5 || e[5].ID != "project/typed" {
		t.Errorf("supplied keys in fields: %+v", e[5])
	}
}

// The id add would write under is minted by the write path's own code, with
// every refusal add raises before writing reported under `id`: no slug
// source (the one required field that does block capture), an over-long
// slug, a reserved device name, a slug the workspace holds, and — across the
// envelope — a second entry minting an id an earlier one claimed. A blank
// declared attribute reads as null, so a required one is a gap.
func TestConformMintsTheID(t *testing.T) {
	root := seeded(t)
	long := strings.Repeat("x", 300)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"industry": "x"}},
	  {"type": "client", "fields": {"name": "`+long+`"}},
	  {"type": "client", "fields": {"name": "con"}},
	  {"type": "client", "fields": {"name": "Initech"}},
	  {"type": "client", "fields": {"name": "Dup Two"}},
	  {"type": "client", "fields": {"name": "dup-two"}},
	  {"type": "client", "fields": {"name": "  "}},
	  {"type": "client", "fields": {"name": "INTC"}}
	]}`)
	e := report.Entities
	wants := []struct {
		id, reason string
		gaps       string
	}{
		{"", "Type 'client' has no name or title to mint an id from; give the entry a name or a title", "name"},
		{"", "Slug '" + strings.Repeat("x", 40) + "…' exceeds 100 characters", ""},
		{"", "Slug 'con' in client is a reserved device name on Windows; give the entry another name or title", ""},
		{"", "Slug 'initech' already exists in client; give the entry another name or title", ""},
		{"client/dup-two", "", ""},
		{"client/dup-two", "envelope entry #4 mints client/dup-two as well; name one of them differently", ""},
		{"", "Type 'client' has no name or title to mint an id from; give the entry a name or a title", "name"},
		{"", "'intc' is an alias of client/initech; give the entry another name or title", ""},
	}
	for i, w := range wants {
		if e[i].ID != w.id || strings.Join(e[i].Gaps, ",") != w.gaps {
			t.Errorf("#%d id=%q gaps=%v, want %q %q", i, e[i].ID, e[i].Gaps, w.id, w.gaps)
		}
		if w.reason == "" {
			if !e[i].OK {
				t.Errorf("#%d should conform: %+v", i, e[i])
			}
			continue
		}
		if e[i].OK || len(e[i].Errors) != 1 || e[i].Errors[0].Field != "id" || e[i].Errors[0].Reason != w.reason {
			t.Errorf("#%d = %+v, want id error %q", i, e[i], w.reason)
		}
	}
	if report.Conformant != 1 {
		t.Errorf("conformant = %d", report.Conformant)
	}

	single := wsFor(t, "build-hub")
	prd := conform(t, single, `{"entities": [{"type": "prd", "fields": {"title": "PRD"}}, {"type": "arc42", "fields": {"title": "A"}}, {"type": "arc42", "fields": {"title": "B"}}]}`)
	if prd.Entities[0].OK || prd.Entities[0].Errors[0].Reason != "Singleton 'prd' already exists at knowledge/prd.md; edit it instead of adding another" {
		t.Errorf("existing singleton: %+v", prd.Entities[0])
	}
	if prd.Entities[1].OK {
		t.Errorf("build-hub scaffolds arc42 too: %+v", prd.Entities[1])
	}
}

// A target that names an earlier entry's would-be id resolves to it when that
// entry conforms, since add in envelope order writes it first. By bare slug or
// qualified id, case-folded; a wrong-typed one does not. An earlier entry
// that fails leaves the target unresolved, naming it. A later entry is never
// a target: it does not exist yet when this one is added. An earlier entry's
// target counts toward a single-valued relation's cardinality.
func TestConformResolvesEarlierEntries(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Globex Corp"}},
	  {"type": "project", "fields": {"title": "T"}, "relations": {"client": "GLOBEX-CORP", "owner": "noor"}},
	  {"type": "project", "fields": {"title": "U"}, "relations": {"client": "client/globex-corp", "owner": "globex-corp"}},
	  {"type": "client", "fields": {"name": "Broken"}, "relations": {"bogus": "x"}},
	  {"type": "project", "fields": {"title": "V"}, "relations": {"client": "broken", "owner": "noor"}},
	  {"type": "project", "fields": {"title": "W"}, "relations": {"client": "later", "owner": "noor"}},
	  {"type": "client", "fields": {"name": "Later"}},
	  {"type": "project", "fields": {"title": "X"}, "relations": {"client": ["globex-corp", "initech"], "owner": "noor"}}
	]}`)
	e := report.Entities
	if !e[1].OK || len(e[1].Gaps) != 0 {
		t.Errorf("bare slug, case-folded: %+v", e[1])
	}
	if e[2].OK || len(e[2].Unresolved) != 1 || e[2].Unresolved[0].Predicate != "owner" ||
		strings.Contains(e[2].Unresolved[0].Reason, "envelope entry") {
		t.Errorf("qualified id resolves; a wrong-typed one does not: %+v", e[2])
	}
	if e[3].OK || e[4].OK || len(e[4].Unresolved) != 1 ||
		!strings.HasSuffix(e[4].Unresolved[0].Reason, "; envelope entry #3 mints client/broken, which does not conform") {
		t.Errorf("failing earlier entry: %+v / %+v", e[3], e[4])
	}
	if e[5].OK || len(e[5].Unresolved) != 1 || strings.Contains(e[5].Unresolved[0].Reason, "envelope entry") {
		t.Errorf("later entry: %+v", e[5])
	}
	if e[7].OK || len(e[7].Errors) != 1 || e[7].Errors[0].Reason != "single-valued relation has multiple values" {
		t.Errorf("an envelope target counts toward cardinality: %+v", e[7])
	}
}

// An unknown type is that entry's error and the rest are judged; an empty
// envelope conforms with score 1; the score rounds through three decimals.
func TestConformEdges(t *testing.T) {
	root := seeded(t)
	mixed := conform(t, root, `{"entities": [{"type": "widget", "fields": {"name": "W"}}, {"type": "client", "fields": {"name": "A"}}]}`)
	widget := mixed.Entities[0]
	if widget.OK || widget.ID != "" || len(widget.Errors) != 1 || widget.Errors[0].Field != "type" ||
		!strings.HasPrefix(widget.Errors[0].Reason, "No type 'widget' in the firm-ops schema. Known types:") {
		t.Errorf("unknown type: %+v", widget)
	}
	if !mixed.Entities[1].OK || mixed.Conformant != 1 || mixed.Score != 0.5 {
		t.Errorf("the rest is judged: %+v, %d conformant, score %v", mixed.Entities[1], mixed.Conformant, mixed.Score)
	}
	empty := conform(t, root, `{"entities": []}`)
	if !empty.OK() || empty.Score != 1 || empty.ScoreText() != "1.000" {
		t.Errorf("empty envelope: ok=%v score=%v", empty.OK(), empty.Score)
	}
	two := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "A"}}, {"type": "client", "fields": {"name": "B"}},
	  {"type": "client", "fields": {"name": ""}}]}`)
	if two.Score != 0.667 || two.OK() {
		t.Errorf("score = %v ok=%v", two.Score, two.OK())
	}
	// A blank declared attribute is null, as partition stores it: here it is
	// the slug source, so the id cannot be minted and that is the error.
	if last := two.Entities[2]; last.Errors[0].Field != "id" || strings.Join(last.Gaps, ",") != "name" {
		t.Errorf("blank name: %+v", last)
	}
}

// A body is judged against the type's template exactly as validate judges
// the file; no body passes (add seeds the scaffold); a template that does not
// parse is a template error on every entity of the type that carries a body.
func TestConformBodyShape(t *testing.T) {
	root := wsFor(t, "build-hub")
	report := conform(t, root, `{"entities": [
	  {"type": "adr", "fields": {"title": "Use Postgres", "decision": "accepted"}, "body": "## Context\n\nx\n\n## Consequences\n\ny\n"},
	  {"type": "adr", "fields": {"title": "No body", "decision": "accepted"}},
	  {"type": "adr", "fields": {"title": "Full", "decision": "accepted"}, "body": "## Context\n\nx\n\n## Decision\n\ny\n\n## Consequences\n\nz\n"},
	  {"type": "adr", "fields": {"title": "Blank", "decision": "accepted"}, "body": "  \n"}
	]}`)
	e := report.Entities
	if !e[3].OK || e[3].ID != "adr/ad-"+time.Now().UTC().Format("2006-01-02")+"-blank" {
		t.Errorf("a blank body is no body, and a dated type dates today: %+v", e[3])
	}
	if e[0].OK || len(e[0].Errors) != 1 || e[0].Errors[0].Field != "body" ||
		e[0].Errors[0].Reason != "missing or out-of-order section '## Decision' (template adr.yaml requires its headings in order)" {
		t.Errorf("body shape: %+v", e[0])
	}
	if !e[1].OK || !e[2].OK {
		t.Errorf("no body and a full body both conform: %+v %+v", e[1], e[2])
	}
	if err := os.WriteFile(filepath.Join(root, ".khub", "templates", "adr.yaml"), []byte("sections: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	broken := conform(t, root, `{"entities": [{"type": "adr", "fields": {"title": "X"}, "body": "hi"}, {"type": "adr", "fields": {"title": "Y"}}]}`)
	if broken.Entities[0].OK || broken.Entities[0].Errors[0].Field != "template" {
		t.Errorf("broken template: %+v", broken.Entities[0])
	}
	if !broken.Entities[1].OK {
		t.Errorf("no body is never judged against a template: %+v", broken.Entities[1])
	}
}

// Conform writes nothing and takes no lock.
func TestConformNeverWrites(t *testing.T) {
	root := seeded(t)
	before := treeOf(t, root)
	conform(t, root, `{"entities": [{"type": "client", "fields": {"name": "Fresh"}, "body": "x"}]}`)
	if after := treeOf(t, root); after != before {
		t.Errorf("tree changed:\n%s\n--\n%s", before, after)
	}
}

func treeOf(t *testing.T, root string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		b.WriteString(rel + "\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// The OKF 0.2 base fields through conform, each as add treats it: the
// retired `draft` key is add's draft_retired; an object-valued attribute (a
// review event list, the `generated` stamp) is a supplied key or add's
// value_shape, since no command-line value spells a mapping; `status` and
// `author` are ingestion's to set on capture; and a slug whose file would be
// an OKF navigation name is add's invalid_slug. The scaffold asks for none of
// the object-valued families, nor for status or author.
func TestConformMirrorsOKFBaseFields(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "draft": true}},
	  {"type": "client", "fields": {"name": "Umbrella", "verified": [{"by": "human:x", "at": "2026-01-15T00:00:00Z"}]}},
	  {"type": "client", "fields": {"name": "Soylent", "status": "draft", "generated": {"by": "x"}}},
	  {"type": "client", "fields": {"name": "Index"}}
	]}`)
	e := report.Entities
	if len(e[0].Errors) != 1 || e[0].Errors[0].Field != "draft" || e[0].Errors[0].Reason != errs.DraftRetired().Message {
		t.Errorf("draft key: %+v", e[0])
	}
	if len(e[1].Errors) != 1 || e[1].Errors[0].Field != "verified" ||
		e[1].Errors[0].Reason != errs.ValueShape("", "verified", true).Message {
		t.Errorf("object-valued attribute: %+v", e[1])
	}
	if len(e[2].Errors) != 2 || e[2].Errors[0].Field != "status" ||
		!strings.Contains(e[2].Errors[0].Reason, "add it with --draft and --author") ||
		e[2].Errors[1].Field != "generated" || !strings.Contains(e[2].Errors[1].Reason, "supplied by khub") ||
		e[2].ID != "client/soylent" {
		t.Errorf("status and a generated stamp: %+v", e[2])
	}
	if e[3].ID != "" || len(e[3].Errors) != 1 || e[3].Errors[0].Field != "id" ||
		e[3].Errors[0].Reason != errs.NavigationSlug("index", "client", "index.md", errs.Extracted).Message {
		t.Errorf("navigation slug: %+v", e[3])
	}
	tv := typeNamed(t, scaffold(t, root, "client"), "client")
	fields, _ := tv.Get("fields")
	for _, f := range fields.([]any) {
		name := value(f.(*omap.Map), "name")
		for _, obj := range []string{"generated", "verified", "sources", "usage_window", "status", "author"} {
			if name == obj {
				t.Errorf("%s listed as a field to fill", obj)
			}
		}
	}
}

// The score rounds half up: 1 of 16 is 0.0625, printed as 0.063.
func TestScoreRoundsHalfUp(t *testing.T) {
	for _, c := range []struct {
		conformant, total int
		want              string
	}{{1, 16, "0.063"}, {1, 3, "0.333"}, {2, 3, "0.667"}, {0, 5, "0.000"}, {0, 0, "1.000"}} {
		r := &Report{Score: score(c.conformant, c.total)}
		if got := r.ScoreText(); got != c.want {
			t.Errorf("score(%d, %d) = %s, want %s", c.conformant, c.total, got, c.want)
		}
	}
}

// An entry whose file .khub/ignore excludes is refused as add refuses it.
func TestConformRefusesAnIgnoredPath(t *testing.T) {
	root := seeded(t)
	if err := os.WriteFile(filepath.Join(root, ".khub", "ignore"), []byte("clients/secret.md\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	report := conform(t, root, `{"entities": [{"type": "client", "fields": {"name": "Secret"}}, {"type": "client", "fields": {"name": "Open"}}]}`)
	e := report.Entities
	if e[0].OK || e[0].ID != "" || len(e[0].Errors) != 1 || e[0].Errors[0].Field != "id" ||
		e[0].Errors[0].Reason != errs.PathIgnored("client", "clients/secret.md").Message {
		t.Errorf("ignored path: %+v", e[0])
	}
	if !e[1].OK {
		t.Errorf("a path outside the pattern: %+v", e[1])
	}
}

// An earlier conformant entry's aliases count as add, run in envelope order,
// would see them: a later target resolves through one, and a later entry
// minting a slug one of them holds is refused as alias_taken.
func TestConformReadsEarlierEntriesAliases(t *testing.T) {
	root := seeded(t)
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Hooli", "aliases": ["crm:42", "Pied"]}},
	  {"type": "project", "fields": {"title": "Box"}, "relations": {"client": "CRM:42", "owner": "noor"}},
	  {"type": "client", "fields": {"name": "Pied"}}
	]}`)
	e := report.Entities
	if !e[0].OK || !e[1].OK {
		t.Errorf("a target through an earlier entry's alias: %+v / %+v", e[0], e[1])
	}
	want := errs.AliasTaken("pied", "client/hooli", errs.Extracted).Message + " (envelope entry #0)"
	if e[2].OK || len(e[2].Errors) != 1 || e[2].Errors[0].Field != "id" || e[2].Errors[0].Reason != want {
		t.Errorf("a slug an earlier entry holds as an alias: %+v", e[2])
	}
}

// A name another entity of the type holds is refused as add refuses it, whether
// the holder is in the workspace or is an earlier entry that conforms.
func TestConformRefusesAKnownName(t *testing.T) {
	root := seeded(t)
	create(t, root, "client", "name", "Umbrella", "aliases", "Umbrella Corporation")
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "umbrella corporation"}},
	  {"type": "client", "fields": {"name": "Hooli", "aliases": ["Hooli Group"]}},
	  {"type": "client", "fields": {"name": "Hooli  Group"}},
	  {"type": "person", "fields": {"name": "Hooli Group", "role": "partner"}},
	  {"type": "client", "fields": {"name": "Wonka", "aliases": ["Wonka Group"]}, "relations": {"related": ["ghost"]}},
	  {"type": "client", "fields": {"name": "Wonka Group"}}
	]}`)
	for i, want := range []string{
		errs.NameTaken("umbrella corporation", "client/umbrella", errs.Extracted).Message,
		"",
		errs.NameTaken("Hooli  Group", "client/hooli", errs.Extracted).Message + " (envelope entry #1)",
		"",
		"unresolved",
		"", // the entry before it does not conform, so no add writes its name
	} {
		e := report.Entities[i]
		switch {
		case want == "unresolved":
			if e.OK {
				t.Errorf("#%d conforms", i)
			}
		case want == "":
			if !e.OK {
				t.Errorf("#%d = %+v", i, e)
			}
		case e.OK || len(e.Errors) != 1 || e.Errors[0].Field != "id" || e.Errors[0].Reason != want:
			t.Errorf("#%d = %+v, want %q", i, e, want)
		}
	}
}

// A path template that names a relation places the entity when an earlier
// entry satisfies that relation, as add run in order would.
func TestConformPlacesAPathAnEarlierEntryFills(t *testing.T) {
	root := seeded(t)
	storage := filepath.Join(root, ".khub", "storage.yaml")
	raw, err := os.ReadFile(storage)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.Replace(string(raw), "  case-study:\n    layout: file\n    path: case-studies\n",
		"  case-study:\n    layout: file\n    path: case-studies/{client}/{slug}.md\n", 1)
	if text == string(raw) {
		t.Fatal("storage.yaml line for case-study not found")
	}
	if err := os.WriteFile(storage, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	report := conform(t, root, `{"entities": [
	  {"type": "client", "fields": {"name": "Umbrella"}},
	  {"type": "case-study", "fields": {"title": "Rollout", "published": false}, "relations": {"client": "umbrella"}}
	]}`)
	if cs := report.Entities[1]; cs.ID != "case-study/rollout" || len(cs.Errors) != 0 {
		t.Errorf("templated path through an earlier entry: %+v", cs)
	}
}
