package integrity

import (
	"testing"

	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/template"
	"github.com/endgame-build/khub/internal/trust"
)

func lensEvent(code, verdict, rev, q string) *omap.Map {
	e := omap.New()
	e.Set("by", "human:ana")
	e.Set("at", "2026-11-30T09:00:00Z")
	e.Set("lens", code)
	e.Set("verdict", verdict)
	e.Set("rev", rev)
	e.Set("q", q)
	return e
}

// Of the events whose rev and q match now, the last decides. A lens with
// events but none matching is stale. An event whose verdict is neither pass
// nor fail, or whose by or at is malformed, is no verdict. A verdict left in
// `verified` by a workspace not yet upgraded counts for nothing.
func TestLensStates(t *testing.T) {
	lenses := []template.LensView{
		{Code: "a", Instruction: "Ask a."}, {Code: "b", Instruction: "Ask b."},
		{Code: "c", Instruction: "Ask c."}, {Code: "d", Instruction: "Ask d."},
		{Code: "e", Instruction: "Ask e."}, {Code: "f", Instruction: "Ask f."},
		{Code: "g", Instruction: "Ask g."},
	}
	qa, qb, qc, qe, qf, qg := LensQ("Ask a."), LensQ("Ask b."), LensQ("Ask c."), LensQ("Ask e."),
		LensQ("Ask f."), LensQ("Ask g.")
	badBy := lensEvent("g", "pass", "r1", qg)
	badBy.Set("by", "Ana Ruiz")
	noAt := lensEvent("g", "pass", "r1", qg)
	noAt.Delete("at")
	meta := omap.New()
	meta.Set("verified", []any{lensEvent("d", "pass", "r1", LensQ("Ask d."))})
	meta.Set(trust.LensKey, []any{
		lensEvent("a", "fail", "r1", qa), lensEvent("a", "pass", "r1", qa), // the last wins
		lensEvent("b", "fail", "r1", qb),
		lensEvent("c", "pass", "r0", qc),                                                // an earlier body
		lensEvent("e", "pass", "r1", "000000000000"), lensEvent("e", "maybe", "r1", qe), // an earlier question
		lensEvent("f", "pass", "r1", qf), lensEvent("f", "fail", "r2", qf), // content reverted to r1
		badBy, noAt,
	})
	got := lensStates(lenses, meta, "r1")
	want := []string{LensPass, LensFail, LensStale, LensUnreviewed, LensStale, LensPass, LensUnreviewed}
	for i, l := range got {
		if l.State != want[i] {
			t.Errorf("lens %s = %s, want %s", l.Code, l.State, want[i])
		}
	}
	if len(qa) != 12 || qa == qb {
		t.Errorf("LensQ = %q, %q", qa, qb)
	}
}
