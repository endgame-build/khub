package trust

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

func noteType(t *testing.T) *schema.ResolvedType {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ontology.yaml")
	doc := "ontology:\n  entities:\n    note:\n      attributes:\n        title: {}\n        tags: { type: list }\n" +
		"        verified: { type: list, items: { type: object, fields: { by: {}, at: {}, rev: {} } } }\n" +
		"        generated: { type: object }\n"
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := schema.ResolveWith(nil, []string{p})
	if err != nil {
		t.Fatal(err)
	}
	rt, _ := s.Types.Get("note")
	return rt
}

func event(by, at, rev string) *omap.Map {
	m := omap.New()
	m.Set("by", by)
	m.Set("at", canon.DateTime{ISO: at})
	if rev != "" {
		m.Set("rev", rev)
	}
	return m
}

func TestTierFromLiveEvents(t *testing.T) {
	rt := noteType(t)
	meta := omap.New()
	meta.Set("title", "N")
	rev := Rev(rt, meta, "Body.\n")
	if Tier(rt, meta, "Body.") != Unverified {
		t.Fatal("no events must read unverified")
	}

	meta.Set("verified", []any{event("process:ci", "2026-01-01T00:00:00Z", rev)})
	if got := Tier(rt, meta, "Body."); got != Machine {
		t.Errorf("a live process event = %s, want machine", got)
	}
	// A bare mapping is one event; a human: prefix wins.
	meta.Set("verified", event("human:ilya", "2026-01-01T00:00:00Z", rev))
	if got := Tier(rt, meta, "Body."); got != Human {
		t.Errorf("a live human event = %s, want human", got)
	}
	// Bookkeeping moves nothing; content supersedes.
	meta.Set("tags", []any{"x"})
	if got := Tier(rt, meta, "Body."); got != Human {
		t.Errorf("a tag edit superseded the review: %s", got)
	}
	if got := Tier(rt, meta, "Changed."); got != Unverified {
		t.Errorf("a body edit left the review live: %s", got)
	}
	if got := Superseded(rt, meta, "Changed."); len(got) != 1 || got[0] != (Supersession{0, ReasonRev}) {
		t.Errorf("Superseded = %v", got)
	}
}

func generatedAtMeta(at any) *omap.Map {
	meta := omap.New()
	meta.Set("title", "N")
	g := omap.New()
	g.Set("by", "khub")
	if at != nil {
		g.Set("at", at)
	}
	meta.Set("generated", g)
	return meta
}

// OKF §5.3: only an event at or after generated.at is current. One without
// a rev (another tool's) is judged by the timestamps alone; one with a rev
// must match it as well.
func TestOnlyCurrentEventsCount(t *testing.T) {
	rt := noteType(t)
	dt := func(s string) canon.DateTime { return canon.DateTime{ISO: s} }

	meta := generatedAtMeta(dt("2026-01-03T00:00:00Z"))
	meta.Set("verified", []any{event("human:ext", "2026-01-02T00:00:00Z", "")})
	if got := Tier(rt, meta, "B."); got != Unverified {
		t.Errorf("a rev-less event older than generated.at = %s, want unverified", got)
	}
	if got := Superseded(rt, meta, "B."); len(got) != 1 || got[0] != (Supersession{0, ReasonGenerated}) {
		t.Errorf("Superseded = %v, want [{0 generated}]", got)
	}

	// The same instant counts: the parity clock stamps both at once.
	meta.Set("verified", []any{event("human:ext", "2026-01-03T00:00:00Z", "")})
	if got := Tier(rt, meta, "B."); got != Human {
		t.Errorf("an event at generated.at = %s, want human", got)
	}
	// Instants compare, not strings: 01:00+01:00 is midnight UTC.
	meta.Set("verified", []any{event("human:ext", "2026-01-03T01:00:00+01:00", "")})
	if got := Tier(rt, meta, "B."); got != Human {
		t.Errorf("an event at generated.at in another offset = %s, want human", got)
	}

	// A matching rev does not rescue an event older than generated.at.
	rev := Rev(rt, meta, "B.")
	meta.Set("verified", []any{event("process:ci", "2026-01-01T00:00:00Z", rev)})
	if got := Tier(rt, meta, "B."); got != Unverified {
		t.Errorf("an old event with a matching rev = %s, want unverified", got)
	}

	// A generated with no at compares nothing: the event is current.
	meta = generatedAtMeta(nil)
	meta.Set("verified", []any{event("process:ci", "2026-01-01T00:00:00Z", "")})
	if got := Tier(rt, meta, "B."); got != Machine {
		t.Errorf("against a generated with no at = %s, want machine", got)
	}
	meta = generatedAtMeta("")
	meta.Set("verified", []any{event("process:ci", "2026-01-01T00:00:00Z", "")})
	if got := Tier(rt, meta, "B."); got != Machine {
		t.Errorf("against an empty generated.at = %s, want machine", got)
	}

	// A generated.at that is no timestamp leaves no event current, and none
	// is reported superseded: validate names the value.
	meta = generatedAtMeta("yesterday")
	meta.Set("verified", []any{event("human:a", "2026-01-01T00:00:00Z", "")})
	if got := Tier(rt, meta, "B."); got != Unverified {
		t.Errorf("against an unparseable generated.at = %s, want unverified", got)
	}
	if got := Superseded(rt, meta, "B."); len(got) != 0 {
		t.Errorf("Superseded against an unparseable generated.at = %v", got)
	}
}

// OKF §7: any <scheme>:<id> is an actor; only human: makes the tier human.
func TestOtherSchemesAreNonHuman(t *testing.T) {
	rt := noteType(t)
	meta := omap.New()
	meta.Set("title", "N")
	for _, by := range []string{"team:finance-fpa", "process:nightly", "svc+x.y-z:bot", "reference_agent/gemini-2.5-pro", "khub"} {
		if !ValidActor(by) {
			t.Errorf("ValidActor(%q) = false", by)
		}
		meta.Set("verified", event(by, "2026-01-01T00:00:00Z", ""))
		if got := Tier(rt, meta, "B."); got != Machine {
			t.Errorf("%s: tier %s, want machine", by, got)
		}
	}
	for _, by := range []string{"human:", "team:", ":x", "1x:y", "human: ana", "a b", ""} {
		if ValidActor(by) {
			t.Errorf("ValidActor(%q) = true", by)
		}
	}
}

// An event counts only with a conventional actor and an OKF timestamp `at`
// (a T and an explicit offset, either letter in either case, or a date alone).
func TestEventsFailingTheRulesNeverCount(t *testing.T) {
	rt := noteType(t)
	meta := omap.New()
	meta.Set("title", "N")
	cases := []struct {
		name string
		e    *omap.Map
		want string
	}{
		{"offsetless at", event("human:a", "2026-11-01T00:00:00", ""), Unverified},
		{"space for T", event("human:a", "2026-11-01 00:00:00Z", ""), Unverified},
		{"date only", event("human:a", "2026-11-01", ""), Human},
		{"empty human id", event("human:", "2026-11-01T00:00:00Z", ""), Unverified},
		{"lowercase t and z", event("human:a", "2026-11-01t00:00:00z", ""), Human},
		{"offset", event("process:ci", "2026-11-01T00:00:00+01:00", ""), Machine},
	}
	for _, c := range cases {
		meta.Set("verified", c.e)
		if got := Tier(rt, meta, "Body."); got != c.want {
			t.Errorf("%s: tier %s, want %s", c.name, got, c.want)
		}
	}
	noAt := omap.New()
	noAt.Set("by", "human:a")
	meta.Set("verified", noAt)
	if got := Tier(rt, meta, "Body."); got != Unverified {
		t.Errorf("an event without at: tier %s", got)
	}
}

// A lens verdict (an event with a `lens` key) never counts: not toward a
// tier, not as a superseded review, not as the newest review. The indices
// Superseded returns stay indices into the whole list.
func TestLensEventsNeverCount(t *testing.T) {
	rt := noteType(t)
	meta := omap.New()
	meta.Set("title", "N")
	rev := Rev(rt, meta, "Body.")
	lens := func(rev string) *omap.Map {
		e := event("human:ana", "2026-01-01T00:00:00Z", rev)
		e.Set("lens", "single")
		e.Set("verdict", "pass")
		return e
	}
	meta.Set("verified", []any{lens(rev), lens("000000000000")})
	if got := Tier(rt, meta, "Body."); got != Unverified {
		t.Errorf("lens events alone = %s, want unverified", got)
	}
	if got := Superseded(rt, meta, "Body."); len(got) != 0 {
		t.Errorf("a stale lens event read as superseded: %v", got)
	}
	if got := NewestReview(meta); got != -1 {
		t.Errorf("NewestReview = %d, want -1", got)
	}
	meta.Set("verified", []any{lens(rev), event("process:ci", "2026-01-01T00:00:00Z", "000000000000"), lens(rev)})
	if got := Superseded(rt, meta, "Body."); len(got) != 1 || got[0] != (Supersession{1, ReasonRev}) {
		t.Errorf("Superseded = %v, want [{1 rev}]", got)
	}
	if got := NewestReview(meta); got != 1 {
		t.Errorf("NewestReview = %d, want 1", got)
	}
	if got := Tier(rt, meta, "Body."); got != Unverified {
		t.Errorf("a superseded review beside lens events = %s, want unverified", got)
	}
}
