package entity

import (
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/workspace"
)

const renamedOntology = `
version: "0.1.0"
ontology:
  entities:
    system: {}
    component:
      attributes:
        team: { type: text, renamed_from: [owner, lead] }
        kind: { enum: [service, library], renamed_values: { lib: library } }
        langs: { type: list, items: { enum: [go, rust], renamed_values: { golang: go } } }
      relations:
        platform: { to: system, renamed_from: [system] }
        uses: { to: system, many: true, renamed_from: [needs] }
    part:
      attributes:
        team: { type: text, renamed_from: [owner] }
      relations:
        uses: { to: system, many: true, renamed_from: [needs] }
`

// renamedWS holds two systems and a component and a row written under the
// former names.
func renamedWS(t *testing.T) string {
	t.Helper()
	src, root := t.TempDir(), t.TempDir()
	mkdirAll(t, filepath.Join(src, "p"))
	writeFile(t, filepath.Join(src, filepath.FromSlash("p/ontology.yaml")), renamedOntology)
	writeFile(t, filepath.Join(src, filepath.FromSlash("p/storage.yaml")), "storage:\n  system: { layout: file, path: systems }\n"+
		"  component: { layout: file, path: components }\n  part: { layout: collection, format: yaml, path: parts.yaml }\n")
	if _, err := workspace.Init("p", root, workspace.InitOptions{PresetSource: src}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"core", "edge"} {
		writeFile(t, filepath.Join(root, filepath.FromSlash("systems/"+name+".md")), "---\ntype: system\ntitle: "+name+"\n---\n")
	}
	writeFile(t, filepath.Join(root, filepath.FromSlash("components/web.md")), "---\ntype: component\ntitle: Web\nowner: ana\nsystem: core\nneeds: [core]\n---\n")
	writeFile(t, filepath.Join(root, filepath.FromSlash("parts.yaml")), "bolt:\n  title: Bolt\n  owner: ana\n  needs: [core]\n")
	return root
}

func refusedWith(t *testing.T, err error, code, message, suggestion string) {
	t.Helper()
	e := requireCode(t, err, code)
	if e.Message != message || e.Suggestion != suggestion {
		t.Errorf("%q, suggestion %q\nwant %q, %q", e.Message, e.Suggestion, message, suggestion)
	}
}

func TestWritesRefuseAFormerName(t *testing.T) {
	root := renamedWS(t)
	before := treeSnapshot(t, root)
	const owner = "'owner' is now 'team' on type 'component'"
	_, err := Create(root, "component", CreateOpts{ID: "api", Fields: fields("title", "Api", "owner", "ana")})
	refusedWith(t, err, "field_renamed", owner, "team")
	_, err = Create(root, "component", CreateOpts{ID: "api", Strict: true, Fields: fields("title", "Api", "lead", "ana")})
	refusedWith(t, err, "field_renamed", "'lead' is now 'team' on type 'component'", "team")
	_, err = Update(root, "component/web", UpdateOpts{Fields: fields("owner", "bo")})
	refusedWith(t, err, "field_renamed", owner, "team")
	_, err = Update(root, "component/web", UpdateOpts{Fields: fields("owner", "")})
	refusedWith(t, err, "field_renamed", owner, "team")
	_, err = Update(root, "component/web", UpdateOpts{Fields: fields("system", "edge")})
	refusedWith(t, err, "field_renamed", "'system' is now 'platform' on type 'component'", "platform")
	_, err = Link(root, "component/web", "needs", "edge", "", false, nil)
	refusedWith(t, err, "field_renamed", "'needs' is now 'uses' on type 'component'", "uses")
	_, err = Unlink(root, "component/web", "needs", "core", "", false, nil)
	refusedWith(t, err, "field_renamed", "'needs' is now 'uses' on type 'component'", "uses")
	_, err = Update(root, "component/web", UpdateOpts{Fields: fields("kind", "lib")})
	refusedWith(t, err, "enum_violation", "'lib' is not a valid kind (service, library); it is now 'library'", "library")
	requireSameTree(t, before, treeSnapshot(t, root))
}

// Writing the current name settles a former one the entity still holds, so an
// edit cannot leave two values for one field.
func TestEditSettlesAFormerName(t *testing.T) {
	root := renamedWS(t)
	writeFile(t, filepath.Join(root, filepath.FromSlash("components/web.md")), "---\ntype: component\ntitle: Web\nowner: ana\nlead: cy\nsystem: core\nneeds: [core]\n---\n")
	_, err := Update(root, "component/web", UpdateOpts{Fields: fields("team", "bo", "platform", "edge", "uses", "edge")})
	requireNoError(t, err)
	web := filepath.Join(root, "components", "web.md")
	for _, old := range []string{"owner", "lead", "system", "needs"} {
		if hasKey(t, web, old) {
			t.Errorf("'%s' survived", old)
		}
	}
	if got := metaValue(t, web, "team"); got != "bo" {
		t.Errorf("team = %v", got)
	}
	_, err = Update(root, "part/bolt", UpdateOpts{Fields: fields("team", "")})
	requireNoError(t, err)
	view, err := Get(root, "part/bolt", false)
	requireNoError(t, err)
	if _, has := view.Meta.Get("owner"); has {
		t.Error("clearing the field left its former name")
	}
}

// link and unlink act on the edges the entity has, whatever name they are
// stored under.
func TestLinkAndUnlinkMoveFormerEdges(t *testing.T) {
	root := renamedWS(t)
	for _, id := range []string{"component/web", "part/bolt"} {
		res, err := Link(root, id, "uses", "edge", "", false, nil)
		requireNoError(t, err)
		if !res.Changed {
			t.Errorf("%s: link changed nothing", id)
		}
		view, err := Get(root, id, false)
		requireNoError(t, err)
		if _, has := view.Meta.Get("needs"); has || !canon.EqualValues(view.Meta.Value("uses"), []any{"core", "edge"}) {
			t.Errorf("%s: %s", id, view.Raw)
		}
	}
	res, err := Unlink(root, "component/web", "platform", "core", "", false, nil)
	requireNoError(t, err)
	if web := filepath.Join(root, "components", "web.md"); !res.Changed || hasKey(t, web, "system") || hasKey(t, web, "platform") {
		t.Errorf("unlink left the former edge (changed %v)", res.Changed)
	}
}

// The graph does not hold an edge under a former name, so linking the same
// target is a change: it moves the edge to the current one.
func TestLinkOfAFormerEdgeMovesIt(t *testing.T) {
	root := renamedWS(t)
	for _, c := range [][2]string{{"component/web", "platform"}, {"component/web", "uses"}, {"part/bolt", "uses"}} {
		id, predicate := c[0], c[1]
		res, err := Link(root, id, predicate, "core", "", false, nil)
		requireNoError(t, err)
		if !res.Changed {
			t.Errorf("%s %s: the edge stayed under its former name", id, predicate)
		}
		view, err := Get(root, id, true)
		requireNoError(t, err)
		if _, has := view.Meta.Get(predicate); !has {
			t.Errorf("%s: %s", id, view.Raw)
		}
		if res, err = Link(root, id, predicate, "core", "", false, nil); err != nil || res.Changed {
			t.Errorf("%s %s: a second link changed it again (%v)", id, predicate, err)
		}
	}
	root = renamedWS(t)
	before := treeSnapshot(t, root)
	res, err := Unlink(root, "component/web", "uses", "edge", "", false, nil)
	requireNoError(t, err)
	if res.Changed {
		t.Error("unlinking an edge the entity has not changed it")
	}
	requireSameTree(t, before, treeSnapshot(t, root))
}

func TestRemoveCountsAnEdgeUnderAFormerName(t *testing.T) {
	root := renamedWS(t)
	res, err := Delete(root, "system/core", false, false, nil)
	requireNoError(t, err)
	want := []Inbound{
		{SourceType: "component", SourceSlug: "web", Predicate: "system"},
		{SourceType: "component", SourceSlug: "web", Predicate: "needs"},
		{SourceType: "part", SourceSlug: "bolt", Predicate: "needs"},
	}
	if res.Removed || len(res.Inbound) != len(want) {
		t.Fatalf("removed %v, inbound %+v", res.Removed, res.Inbound)
	}
	for i := range want {
		if res.Inbound[i] != want[i] {
			t.Errorf("inbound[%d] = %+v, want %+v", i, res.Inbound[i], want[i])
		}
	}
	if res, err = Delete(root, "system/edge", false, false, nil); err != nil || !res.Removed {
		t.Errorf("an unreferenced system stays: %+v %v", res, err)
	}
}

// An entity merged from an old branch may hold one edge under both names.
// unlink removes it from each, so a later migration cannot bring it back.
func TestUnlinkRemovesTheEdgeUnderEveryName(t *testing.T) {
	root := renamedWS(t)
	web := filepath.Join(root, "components", "web.md")
	writeFile(t, web, "---\ntype: component\ntitle: Web\nsystem: core\nplatform: core\nneeds: [core, edge]\nuses: [core]\n---\n")
	writeFile(t, filepath.Join(root, "parts.yaml"), "bolt:\n  title: Bolt\n  needs: core\n  uses: [core]\n")
	for _, c := range [][2]string{{"component/web", "platform"}, {"component/web", "uses"}, {"part/bolt", "uses"}} {
		res, err := Unlink(root, c[0], c[1], "core", "", false, nil)
		requireNoError(t, err)
		if !res.Changed {
			t.Errorf("%s %s: unlink changed nothing", c[0], c[1])
		}
	}
	for _, name := range []string{"system", "platform", "uses"} {
		if hasKey(t, web, name) {
			t.Errorf("'%s' still holds the edge", name)
		}
	}
	if got := metaValue(t, web, "needs"); !canon.EqualValues(got, []any{"edge"}) {
		t.Errorf("needs = %v", got)
	}
	if res, err := Delete(root, "system/core", false, false, nil); err != nil || !res.Removed {
		t.Errorf("an edge to the system is left: %+v %v", res, err)
	}

	// Where the two names differ, only the edge named goes.
	writeFile(t, web, "---\ntype: component\ntitle: Web\nsystem: core\nplatform: edge\n---\n")
	writeFile(t, filepath.Join(root, "systems", "core.md"), "---\ntype: system\ntitle: core\n---\n")
	res, err := Unlink(root, "component/web", "platform", "core", "", false, nil)
	requireNoError(t, err)
	if !res.Changed || hasKey(t, web, "system") || metaValue(t, web, "platform") != "edge" {
		t.Errorf("changed %v, system stays %v, platform = %v", res.Changed, hasKey(t, web, "system"), metaValue(t, web, "platform"))
	}
}
