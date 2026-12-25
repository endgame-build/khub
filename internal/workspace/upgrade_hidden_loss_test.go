package workspace

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// presetWorkspace scaffolds a preset of these entities and storage, releases
// another version of it, and returns the workspace.
func presetWorkspace(t *testing.T, entities, storage, nextEntities, nextStorage string) string {
	t.Helper()
	src := filepath.Join(t.TempDir(), "presets")
	text := func(version, entities string) string {
		return "version: '" + version + "'\nontology: {entities: {" + entities + "}}\n"
	}
	releasePreset(t, src, text("1.0.0", entities), "storage: {"+storage+"}\n")
	root := filepath.Join(t.TempDir(), "ws")
	mustInit(t, "note", root, InitOptions{PresetSource: src})
	releasePreset(t, src, text("2.0.0", nextEntities), "storage: {"+nextStorage+"}\n")
	return root
}

const memoStorage = "memo: {layout: file, path: memos}"

// What khub cannot read in a removed type's storage is lost with the type. The
// refusal names it by its place in the workspace, and the type's name accepts it.
func TestUpgradeCountsWhatItCannotReadInARemovedType(t *testing.T) {
	const bad = "---\ntype: note\ntitle: a: b\n---\n"
	const good = "---\ntype: note\n---\n"
	link := func(target, name string) func(*testing.T, string) {
		return func(t *testing.T, root string) {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(filepath.FromSlash(target), path); err != nil {
				t.Skip(err)
			}
		}
	}
	for _, c := range []struct {
		name, storage string
		files         map[string]string
		link          func(*testing.T, string)
		entities      int
		unreadable    []string
	}{
		{"a bad row hides a collection", "{layout: collection, format: yaml, path: notes.yaml}",
			map[string]string{"notes.yaml": "a:\n  created: 2026-01-01\nb: oops\n"}, nil, 0, []string{"notes.yaml"}},
		{"a file beside good ones", "{layout: file, path: notes}",
			map[string]string{"notes/a.md": good, "notes/b.md": bad}, nil, 1, []string{"notes/b.md"}},
		{"a folder", "{layout: folder, path: notes}",
			map[string]string{"notes/a/_index.md": bad}, nil, 0, []string{"notes/a/_index.md"}},
		{"a singleton", "{layout: singleton, path: note.md}",
			map[string]string{"note.md": bad}, nil, 0, []string{"note.md"}},
		{"a path template", "{layout: file, path: 'notes/{slug}.md'}",
			map[string]string{"notes/a.md": bad}, nil, 0, []string{"notes/a.md"}},
		{"a linked file", "{layout: file, path: notes}",
			map[string]string{"README.md": "x\n", "notes/a.md": good}, link("../README.md", "notes/README.md"), 1, []string{"notes/README.md"}},
		{"a linked file a path template matches", "{layout: file, path: 'notes/{slug}.md'}",
			map[string]string{"far.md": "x\n", "notes/a.md": good}, link("../far.md", "notes/far.md"), 1, []string{"notes/far.md"}},
		{"a linked folder", "{layout: folder, path: notes}",
			map[string]string{"far/_index.md": good}, link("../far", "notes/far"), 0, []string{"notes/far"}},
		{"a linked folder a path template runs through", "{layout: file, path: 'here/notes/{slug}.md'}",
			map[string]string{"far/a.md": good}, link("../far", "here/notes"), 0, []string{"here/notes"}},
		{"a linked folder a path template matches", "{layout: file, path: 'notes/{author}/{slug}.md'}",
			map[string]string{"far/a.md": good}, link("../far", "notes/far"), 0, []string{"notes/far"}},
		{"a linked storage folder", "{layout: file, path: here/notes}",
			map[string]string{"far/a.md": good}, link("../far", "here/notes"), 0, []string{"here/notes"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := presetWorkspace(t, "note: {}, memo: {}", "note: "+c.storage+", "+memoStorage, "memo: {}", memoStorage)
			if err := os.RemoveAll(filepath.Join(root, "here")); err != nil {
				t.Fatal(err)
			}
			for name, text := range c.files {
				writeFile(t, filepath.Join(root, filepath.FromSlash(name)), text)
			}
			if c.link != nil {
				c.link(t, root)
			}
			want := []errs.Loss{{Kind: "type", Type: "note", Entities: c.entities, Unreadable: c.unreadable}}
			for _, opt := range []UpgradeOptions{{DryRun: true}, {}} {
				if got := refusedLoss(t, root, opt); !reflect.DeepEqual(got, want) {
					t.Fatalf("losses = %+v", got)
				}
			}
			_, err := Upgrade(root, UpgradeOptions{})
			if l := located(t, err); !strings.Contains(l.Message, c.unreadable[0]) || strings.Contains(l.Message, "khub-candidate") {
				t.Errorf("message = %s", l.Message)
			}
			if got := mustUpgrade(t, root, UpgradeOptions{AcceptLoss: []string{"note"}}); !reflect.DeepEqual(got.Losses, want) {
				t.Fatalf("accepted losses = %+v", got.Losses)
			}
		})
	}
}

// A file another type of the new schema still scans stays in check's report.
func TestUpgradeCountsNoFileAnotherTypeStillScans(t *testing.T) {
	const shared = "{layout: file, path: 'docs/{slug}.md'}"
	root := presetWorkspace(t, "note: {}, memo: {}", "note: "+shared+", memo: "+shared, "memo: {}", "memo: "+shared)
	writeFile(t, filepath.Join(root, "docs", "a.md"), "---\ntitle: a: b\n---\n")
	mustUpgrade(t, root, UpgradeOptions{})
}

// A kept type's link refuses as every read does, by its real path.
func TestUpgradeNamesTheRealPathOfARefusedLink(t *testing.T) {
	root := presetWorkspace(t, "note: {}", "note: {layout: file, path: notes}", "note: {}", "note: {layout: file, path: notes}")
	writeFile(t, filepath.Join(root, "README.md"), "x\n")
	if err := os.Symlink(filepath.FromSlash("../README.md"), filepath.Join(root, "notes", "a.md")); err != nil {
		t.Skip(err)
	}
	_, err := Upgrade(root, UpgradeOptions{})
	l := located(t, err)
	if l.Code != "unsafe_path" || strings.Contains(l.Message, "khub-candidate") || !strings.Contains(filepath.ToSlash(l.Message), filepath.ToSlash(root)+"/notes/a.md") {
		t.Fatalf("%s: %s", l.Code, l.Message)
	}
}

// A policy that does not resolve says nothing about where entities are, so it
// does not turn a location conflict into a dropped location.
func TestUpgradeRefusesALocationConflictBesideAnInvalidPolicy(t *testing.T) {
	for name, policy := range map[string]string{
		"a typo":                "policy: {note: {orphan: maybe}}\n",
		"text that is no yaml":  "policy: [broken\n",
		"a key khub never knew": "policy: {note: {retired_flag: true}}\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := presetWorkspace(t, "note: {}", "note: {layout: file, path: docs}",
				"note: {}, memo: {}", "note: {layout: file, path: notes}, memo: {layout: file, path: docs}")
			writeFile(t, filepath.Join(root, "docs", "a.md"), "---\ntype: note\n---\n")
			writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), policy)
			for _, opt := range []UpgradeOptions{{DryRun: true}, {}, {AcceptLoss: []string{errs.UnreadableSchema}}} {
				if _, err := Upgrade(root, opt); located(t, err).Code != "location_conflict" {
					t.Fatalf("%+v: %v", opt, err)
				}
			}
		})
	}
}

// Without a storage block a type is stored in the directory of its name.
func TestUpgradeRefusesALocationConflictInADefaultPlace(t *testing.T) {
	root := presetWorkspace(t, "note: {}", "", "note: {}, memo: {}", "note: {layout: file, path: notes}, memo: {layout: file, path: note}")
	writeFile(t, filepath.Join(root, "note", "a.md"), "---\ntype: note\n---\n")
	writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: {note: {orphan: maybe}}\n")
	for _, opt := range []UpgradeOptions{{}, {AcceptLoss: []string{errs.UnreadableSchema}}} {
		if _, err := Upgrade(root, opt); located(t, err).Code != "location_conflict" {
			t.Fatalf("%+v: %v", opt, err)
		}
	}
}

// An object field that took any key and now declares some leaves the others
// unread, as dropping a declared key does.
func TestUpgradeCountsTheKeysAnObjectStopsTaking(t *testing.T) {
	const at = "note: {layout: file, path: notes}"
	const street = "{type: object, fields: {street: {type: text}}}"
	for _, c := range []struct {
		name, old, next, value string
		lost                   []string
	}{
		{"an open object", "{type: object}", street, "{street: Main, zip: '1', city: null, x-k: 1}", []string{"note.addr.zip"}},
		{"an object with no keys to declare", "{type: object, fields: {}}", street, "{zip: '1'}", []string{"note.addr.zip"}},
		{"an object that stops declaring its keys", street, "{type: object, fields: {}}", "{street: Main, zip: '1'}", nil},
		{"a text field", "{type: text}", street, "{zip: '1'}", []string{"note.addr.zip"}},
		{"the items of a list", "{type: list, items: {type: object}}", "{type: list, items: " + street + "}", "[{street: a}, {zip: 1, floor: 2}]", []string{"note.addr.zip", "note.addr.floor"}},
		{"an object inside an object", "{type: object, fields: {geo: {type: object}}}", "{type: object, fields: {geo: {type: object, fields: {lat: {type: number}}}}}", "{geo: {lat: 1, lon: 2}, never: 1}", []string{"note.addr.geo.lon"}},
		{"only declared keys", "{type: object}", street, "{street: Main}", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := presetWorkspace(t, "note: {attributes: {addr: "+c.old+"}}", at, "note: {attributes: {addr: "+c.next+"}}", at)
			writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\naddr: "+c.value+"\n---\n")
			if c.lost != nil {
				var got []string
				for _, l := range refusedLoss(t, root, UpgradeOptions{}) {
					got = append(got, l.ID())
					if l.Kind != "field" || l.Entities != 1 {
						t.Errorf("loss = %+v", l)
					}
				}
				if !reflect.DeepEqual(got, c.lost) {
					t.Fatalf("lost %v, want %v", got, c.lost)
				}
			}
			mustUpgrade(t, root, UpgradeOptions{AcceptLoss: c.lost})
		})
	}
}

// Two paths can read as one dotted name. An entity that holds both counts once.
func TestUpgradeCountsAnEntityOncePerName(t *testing.T) {
	const at = "note: {layout: file, path: notes}"
	root := presetWorkspace(t, "note: {attributes: {addr: {type: object}}}", at,
		"note: {attributes: {addr: {type: object, fields: {a: {type: object, fields: {c: {type: text}}}}}}}", at)
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\naddr: {a.b: one, a: {b: two}}\n---\n")
	want := []errs.Loss{{Kind: "field", Type: "note", Name: "addr.a.b", Entities: 1}}
	if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("losses = %+v", got)
	}
}

// storage.yaml is optional, also where a type declares its own `status`.
func TestUpgradeKeepsASchemaWithOwnStatusAndNoStorage(t *testing.T) {
	root := presetWorkspace(t, "note: {}", "", "note: {}", "")
	writeFile(t, filepath.Join(root, ".khub", "ontology.yaml"), "ontology: {entities: {note: {attributes: {status: {enum: [todo, doing]}}}}}\n")
	if err := os.Remove(filepath.Join(root, ".khub", "storage.yaml")); err != nil {
		t.Fatal(err)
	}
	mustUpgrade(t, root, UpgradeOptions{NoSchema: true})
}

// The entity migration moves a type's own `status` values to a field whose enum
// holds them, or onto the lifecycle. A value with no such place is a loss.
func TestUpgradeCountsStatusValuesWithNoPlace(t *testing.T) {
	const at = "note: {layout: file, path: notes}"
	for _, c := range []struct {
		name, next string
		lost       int
	}{
		{"no field takes them", "note: {}", 1}, // `proposed` becomes a draft
		{"state takes them", "note: {attributes: {state: {enum: [todo, doing]}}}", 0},
		{"state takes some", "note: {attributes: {state: {enum: [todo]}}}", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := presetWorkspace(t, "note: {}", at, c.next, at)
			writeFile(t, filepath.Join(root, ".khub", "ontology.yaml"), "ontology: {entities: {note: {attributes: {status: {enum: [todo, doing, proposed]}}}}}\n")
			writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\nstatus: doing\n---\n")
			writeFile(t, filepath.Join(root, "notes", "b.md"), "---\ntype: note\nstatus: proposed\n---\n")
			writeFile(t, filepath.Join(root, "notes", "c.md"), "---\ntype: note\nstatus: typo\n---\n") // never valid
			writeFile(t, filepath.Join(root, "notes", "d.md"), "---\ntype: note\nstatus: stable\n---\n")
			if c.lost > 0 {
				if got := refusedLoss(t, root, UpgradeOptions{}); !reflect.DeepEqual(got, []errs.Loss{{Kind: "field", Type: "note", Name: "status", Entities: c.lost}}) {
					t.Fatalf("losses = %+v", got)
				}
				mustUpgrade(t, root, UpgradeOptions{AcceptLoss: []string{"note.status"}})
				return
			}
			mustUpgrade(t, root, UpgradeOptions{})
		})
	}
}

func TestUpgradeCountsNoEmptyValue(t *testing.T) {
	const at = "note: {layout: file, path: notes}"
	root := presetWorkspace(t, "note: {attributes: {addr: {type: object}, marks: {type: list, items: {type: text}}, steps: {type: list, items: {type: object}}}}", at, "note: {}", at)
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\naddr: {}\nmarks: ['', null]\nsteps: [{}, {do: null}]\n---\n")
	mustUpgrade(t, root, UpgradeOptions{DryRun: true})
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\nmarks: ['', 0]\nsteps: [{}, {do: false}]\n---\n")
	if got := refusedLoss(t, root, UpgradeOptions{}); len(got) != 2 {
		t.Fatalf("losses = %+v", got)
	}
}

// An accepted name that matches no loss is reported, never refused.
func TestUpgradeReportsAnAcceptedNameThatMatchesNothing(t *testing.T) {
	root := presetWorkspace(t, "note: {}, memo: {}", "note: {layout: file, path: notes}, "+memoStorage, "memo: {}", memoStorage)
	writeFile(t, filepath.Join(root, "notes", "a.md"), "---\ntype: note\n---\n")
	accept := []string{"note", "nota", "nota", errs.UnreadableSchema}
	if got := mustUpgrade(t, root, UpgradeOptions{AcceptLoss: accept}); !reflect.DeepEqual(got.Unmatched, []string{"nota", errs.UnreadableSchema}) {
		t.Fatalf("unmatched = %v", got.Unmatched)
	}
	if got := mustUpgrade(t, root, UpgradeOptions{AcceptLoss: accept}); !reflect.DeepEqual(got.Unmatched, []string{"note", "nota", errs.UnreadableSchema}) {
		t.Fatalf("unmatched on the second run = %v", got.Unmatched)
	}
}

// The commands a refusal names need a schema that resolves, so beside a policy
// that does not, the refusal says to repair it first and gives its error.
func TestUpgradeSaysToRepairAnInvalidPolicyFirst(t *testing.T) {
	const docs = "note: {layout: file, path: docs}"
	for _, c := range []struct{ name, next, storage, code, commands string }{
		{"location_conflict", "note: {}, memo: {}", "note: {layout: file, path: notes}, memo: {layout: file, path: docs}",
			"location_conflict", "`khub layout migrate` and `khub upgrade --no-schema` run"},
		{"upgrade_data_loss", "memo: {}", "memo: {layout: file, path: memos}", "upgrade_data_loss", "`khub upgrade --no-schema` runs"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := presetWorkspace(t, "note: {}", docs, c.next, c.storage)
			writeFile(t, filepath.Join(root, "docs", "a.md"), "---\ntype: note\n---\n")
			_, err := Upgrade(root, UpgradeOptions{})
			if l := located(t, err); l.Code != c.code || strings.Contains(l.Message, "Repair") {
				t.Fatalf("with a policy that resolves: %s: %s", l.Code, l.Message)
			}
			writeFile(t, filepath.Join(root, ".khub", "policy.yaml"), "policy: {note: {orphan: maybe}}\n")
			_, err = Upgrade(root, UpgradeOptions{NoSchema: true})
			cause := located(t, err).Message
			_, err = Upgrade(root, UpgradeOptions{})
			want := "Repair this workspace's policy first, because " + c.commands + " only once it resolves: " + cause
			if l := located(t, err); l.Code != c.code || !strings.HasSuffix(l.Message, want) {
				t.Fatalf("%s: %s\nwant the end %q", l.Code, l.Message, want)
			}
		})
	}
}

// An upgrade that stopped between two layer files leaves a schema that does not
// resolve. The rerun names that run, its journal and the way out, as doctor does.
func TestUpgradeNamesAnInterruptedUpgrade(t *testing.T) {
	root := presetWorkspace(t, "note: {}, memo: {}", "note: {layout: file, path: docs}, memo: {layout: file, path: memos}",
		"note: {}", "note: {layout: file, path: docs}")
	storage := readFile(t, filepath.Join(root, ".khub", "storage.yaml"))
	mustUpgrade(t, root, UpgradeOptions{})
	writeFile(t, filepath.Join(root, ".khub", "storage.yaml"), storage)

	_, err := Upgrade(root, UpgradeOptions{})
	if l := located(t, err); l.Code != "upgrade_loss_unknown" || strings.Contains(l.Message, "journal") {
		t.Fatalf("without a journal: %s: %s", l.Code, l.Message)
	}
	writeFile(t, filepath.Join(root, ".khub", "generated", "upgrade-X", "manifest.yaml"), "files: []\n")
	for _, opt := range []UpgradeOptions{{DryRun: true}, {}} {
		_, err = Upgrade(root, opt)
		l := located(t, err)
		if l.Code != "upgrade_loss_unknown" || !strings.Contains(l.Message, Leftovers(root)[0].Report()+", then rerun") ||
			!strings.Contains(l.Message, ".khub/generated/upgrade-X") {
			t.Fatalf("%s: %s", l.Code, l.Message)
		}
	}
}
