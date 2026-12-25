package entity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/errs"
)

// refusedNaming fails unless err is `name_taken` and names owner.
func refusedNaming(t *testing.T, err error, owner string) {
	t.Helper()
	var located *errs.Located
	if !errors.As(err, &located) || located.Code != "name_taken" {
		t.Fatalf("want name_taken, got %v", err)
	}
	if !strings.Contains(located.Message, owner) || !strings.Contains(located.Message, "--id") {
		t.Fatalf("the refusal names neither %s nor the way out: %s", owner, located.Message)
	}
}

func mustCreate(t *testing.T, ws, typeName string, opts CreateOpts) *CreateResult {
	t.Helper()
	res, err := Create(ws, typeName, opts)
	requireNoError(t, err)
	return res
}

// add refuses a name or title that names another entity of the type, however
// that entity holds it, and writes nothing.
func TestAddRefusesAKnownName(t *testing.T) {
	for _, c := range []struct {
		what    string
		typ     string
		held    []string // the entity `held`
		added   []string
		refused bool
	}{
		{"an alias with a space", "client", []string{"name", "Globex", "aliases", "Globex Corporation"}, []string{"name", "Globex Corporation"}, true},
		{"a name under another slug", "client", []string{"name", "Globex"}, []string{"name", "Globex"}, true},
		{"a title under another slug", "project", []string{"title", "Data audit"}, []string{"title", "Data audit"}, true},
		{"a title that is a name", "client", []string{"name", "Globex"}, []string{"name", "Other", "title", "Globex"}, true},
		{"a name that is a title", "client", []string{"name", "Other", "title", "Globex"}, []string{"name", "Globex"}, true},
		{"another case", "client", []string{"name", "Globex Corp"}, []string{"name", "GLOBEX corp"}, true},
		{"other spaces", "client", []string{"name", "Globex Corp"}, []string{"name", "  Globex \t Corp "}, true},
		{"a no-break space", "client", []string{"name", "Globex Corp"}, []string{"name", "Globex\u00a0Corp"}, true},
		{"another Unicode form", "client", []string{"name", "Café Noir"}, []string{"name", "Cafe\u0301 Noir"}, true},
		{"a full case fold", "client", []string{"name", "Große Haus"}, []string{"name", "GROSSE HAUS"}, true},
		{"a similar name", "client", []string{"name", "Globex Corp"}, []string{"name", "Globex Corp."}, false},
		{"an accent apart", "client", []string{"name", "Café Noir"}, []string{"name", "Cafe Noir"}, false},
		{"its own aliases", "client", []string{"name", "Globex Corp"}, []string{"name", "Other", "aliases", "Globex Corp"}, false},
	} {
		t.Run(c.what, func(t *testing.T) {
			ws := newWS(t, "firm-ops")
			mustCreate(t, ws, c.typ, CreateOpts{ID: "held", Fields: fields(c.held...)})
			for _, opts := range []CreateOpts{{DryRun: true}, {Draft: true, DryRun: true}, {}} {
				opts.Fields = fields(c.added...)
				res, err := Create(ws, c.typ, opts)
				if !c.refused {
					requireNoError(t, err)
					continue
				}
				refusedNaming(t, err, c.typ+"/held")
				if res != nil {
					t.Fatalf("refused, and returned %+v", res)
				}
			}
			if c.refused {
				entries, err := os.ReadDir(filepath.Join(ws, map[string]string{"client": "clients", "project": "projects"}[c.typ]))
				requireNoError(t, err)
				if len(entries) != 1 {
					t.Fatalf("a refused add wrote a file: %v", entries)
				}
			}
		})
	}
}

// A draft holds its name as any entity does.
func TestAddRefusesADraftsName(t *testing.T) {
	ws := newWS(t, "firm-ops")
	mustCreate(t, ws, "client", CreateOpts{ID: "held", Draft: true, Fields: fields("name", "Globex")})
	_, err := Create(ws, "client", CreateOpts{Fields: fields("name", "Globex")})
	refusedNaming(t, err, "client/held")
}

// Another type may use the name: a client and a person called Globex are two
// things.
func TestAddTakesANameAnotherTypeHolds(t *testing.T) {
	ws := newWS(t, "firm-ops")
	mustCreate(t, ws, "client", CreateOpts{ID: "held", Fields: fields("name", "Globex", "aliases", "Globex Corporation")})
	mustCreate(t, ws, "person", CreateOpts{Fields: fields("name", "Globex Corporation", "role", "partner")})
}

// A slug or alias refusal comes first, so a call refused before the name gate
// existed keeps its code.
func TestSlugAndAliasRefusalsComeBeforeTheName(t *testing.T) {
	ws := newWS(t, "firm-ops")
	mustCreate(t, ws, "client", CreateOpts{Fields: fields("name", "Globex", "aliases", "gx")})
	for name, code := range map[string]string{"Globex": "slug_taken", "GX": "alias_taken"} {
		_, err := Create(ws, "client", CreateOpts{Fields: fields("name", name)})
		var located *errs.Located
		if !errors.As(err, &located) || located.Code != code {
			t.Errorf("add %s: want %s, got %v", name, code, err)
		}
	}
}

// A type whose ids carry a date records things that recur under one title, so
// its titles never collide.
func TestADatedTypeRepeatsATitle(t *testing.T) {
	ws := newWS(t, "build-hub")
	mustCreate(t, ws, "adr", CreateOpts{UseTemplate: true, Fields: fields("title", "Use Postgres", "created", "2026-01-01")})
	res := mustCreate(t, ws, "adr", CreateOpts{UseTemplate: true, Fields: fields("title", "Use Postgres", "created", "2026-02-01")})
	if res.HeldBy != "" {
		t.Errorf("a dated type reports a shared title: %+v", res)
	}
}

// --id says the entity is a different thing, so add writes it and names the
// entity that holds the name.
func TestAnExplicitIDAcceptsAKnownName(t *testing.T) {
	ws := newWS(t, "firm-ops")
	mustCreate(t, ws, "meeting", CreateOpts{Fields: fields("title", "Weekly sync")})
	for _, dry := range []bool{true, false} {
		res := mustCreate(t, ws, "meeting", CreateOpts{ID: "weekly-sync-2", DryRun: dry, Fields: fields("title", "weekly  sync")})
		if res.HeldBy != "meeting/weekly-sync" || res.HeldName != "weekly  sync" {
			t.Errorf("dry run %v: held name %q by %q", dry, res.HeldName, res.HeldBy)
		}
	}
	if res := mustCreate(t, ws, "meeting", CreateOpts{ID: "retro", Fields: fields("title", "Retro")}); res.HeldBy != "" {
		t.Errorf("a free name is held by %q", res.HeldBy)
	}
}

// Collection rows follow the same rule.
func TestAddRefusesAKnownNameInACollection(t *testing.T) {
	ws := newWS(t, "firm-ops")
	addRepoType(t, ws, "yaml", "repos.yaml")
	mustCreate(t, ws, "repo", CreateOpts{ID: "held", Fields: fields("title", "Billing API", "repo", "globex/billing")})
	before, err := os.ReadFile(filepath.Join(ws, "repos.yaml"))
	requireNoError(t, err)
	_, err = Create(ws, "repo", CreateOpts{Fields: fields("title", "billing api", "repo", "globex/api")})
	refusedNaming(t, err, "repo/held")
	after, err := os.ReadFile(filepath.Join(ws, "repos.yaml"))
	requireNoError(t, err)
	if string(after) != string(before) {
		t.Errorf("a refused add changed the collection:\n%s", after)
	}
	if res := mustCreate(t, ws, "repo", CreateOpts{ID: "other", Fields: fields("title", "Billing API", "repo", "globex/api")}); res.HeldBy != "repo/held" {
		t.Errorf("held by %q", res.HeldBy)
	}
}

// edit may set a name another entity holds; check reports it.
func TestEditTakesAKnownName(t *testing.T) {
	ws := newWS(t, "firm-ops")
	mustCreate(t, ws, "client", CreateOpts{Fields: fields("name", "Globex")})
	mustCreate(t, ws, "client", CreateOpts{Fields: fields("name", "Initech")})
	res, err := Update(ws, "initech", UpdateOpts{Fields: fields("name", "Globex")})
	requireNoError(t, err)
	if !res.Changed {
		t.Error("the edit changed nothing")
	}
}
