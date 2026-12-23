package errs

import (
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
)

// The message is printed verbatim, so its bytes are pinned here.
func TestPortNotPermittedMessage(t *testing.T) {
	e := PortNotPermitted(80)
	want := "Not permitted to bind port 80; it needs privileges, the system reserves it, " +
		"or another program holds it. Pass --port <n> to serve on another port"
	if e.Code != "port_not_permitted" || e.Error() != want {
		t.Fatalf("PortNotPermitted(80) = %q %q, want port_not_permitted %q", e.Code, e.Error(), want)
	}
}

// Nearest is the DTO's did-you-mean. A wrong guess is worse than silence, so
// the far misses below must stay empty.
func TestNearest(t *testing.T) {
	cases := []struct {
		want       string
		candidates []string
		out        string
	}{
		{"functionl", []string{"functional", "non-functional"}, "functional"},
		{"statsu", []string{"status", "stack"}, "status"},
		{"knd", []string{"type", "kind"}, "kind"},
		{"nope", []string{"type", "tags"}, ""},               // two edits in four is a different word
		{"Functional", []string{"functional"}, "functional"}, // case alone always qualifies
		{"ab", []string{"ac"}, ""},                           // under three characters, case only
		{"AB", []string{"ab"}, "ab"},
		{"kind", []string{"kind", "kinds"}, "kinds"}, // an exact match is never suggested back
		{"agent", []string{"claude", "agents", "both"}, "agents"},
		{"cat", []string{"bat", "cab"}, ""},    // two candidates equally near is a tie: silence
		{"cat", []string{"bat", "bat"}, "bat"}, // the same spelling twice is no tie
		{"x", nil, ""},
		{"knid", []string{"kind", "title"}, "kind"}, // a swap of neighbours is one edit
	}
	for _, c := range cases {
		if got := Nearest(c.want, c.candidates); got != c.out {
			t.Errorf("Nearest(%q, %v) = %q, want %q", c.want, c.candidates, got, c.out)
		}
	}
}

// The factories fill the DTO fields from what they already know; the message
// is pinned prose and never mentions the suggestion.
func TestEnumViolationDTO(t *testing.T) {
	e := EnumViolation("acepted", "decision", []string{"proposed", "accepted"})
	if e.Field != "decision" || e.Suggestion != "accepted" || len(e.Expected) != 2 {
		t.Fatalf("EnumViolation DTO = %q %v %q", e.Field, e.Expected, e.Suggestion)
	}
	if e.Error() != "'acepted' is not a valid decision (proposed, accepted)" {
		t.Fatalf("EnumViolation message moved: %q", e.Error())
	}
	if l := LookupError("x").Near("y", nil); l.Suggestion != "y" || l.Expected != nil || l.Error() != "No entity 'x' found" {
		t.Fatalf("Near = %q %v %q", l.Suggestion, l.Expected, l.Error())
	}
	if l := LookupError("x").Near("", []string{"a/x1", "b/x1"}); l.Suggestion != "" || len(l.Expected) != 2 {
		t.Fatalf("Near tie = %q %v", l.Suggestion, l.Expected)
	}
	if e := StrictUnknownField("knid", []string{"title", "kind"}); e.Field != "knid" || e.Suggestion != "kind" {
		t.Fatalf("StrictUnknownField DTO = %q %q", e.Field, e.Suggestion)
	}
}

// NearestAll keeps every candidate at the best distance, in candidate order,
// so a caller matching spellings of different things can see the tie.
func TestNearestAll(t *testing.T) {
	got := NearestAll("cmp-serch", []string{"cmp-search", "cmp-search", "cmp-serch2", "cmp-api"})
	if len(got) != 3 || got[0] != 0 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("NearestAll = %v, want [0 1 2]", got)
	}
	if got := NearestAll("zzzz", []string{"cmp-search"}); got != nil {
		t.Fatalf("NearestAll far miss = %v, want nil", got)
	}
}

// A long name costs no table, whether its candidates are short or as long as it.
func TestNearestOfALongNameIsCheap(t *testing.T) {
	long := strings.Repeat("a", 20_000)
	candidates := []string{long[:19_998] + "b", strings.Repeat("b", 20_000)}
	for i := range 1000 {
		candidates = append(candidates, "component-"+strconv.Itoa(i))
	}
	cost := testing.Benchmark(func(b *testing.B) {
		for range b.N {
			NearestAll(long, candidates)
		}
	})
	if cost.AllocedBytesPerOp() > 100<<20 {
		t.Errorf("%d MB allocated", cost.AllocedBytesPerOp()>>20)
	}
	if got := Nearest(long, candidates); got != candidates[0] {
		t.Errorf("the near name is not found: %.20q", got)
	}
}

// typoDistance agrees with the distance of the full table up to its limit.
func TestTypoDistanceMatchesTheFullTable(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	word := func() string {
		b := make([]byte, r.IntN(9))
		for i := range b {
			b[i] = "abc"[r.IntN(3)]
		}
		return string(b)
	}
	for range 200_000 {
		a, b, limit := word(), word(), r.IntN(3)
		if got, want := typoDistance(a, b, limit), min(fullTable(a, b), limit+1); got != want {
			t.Fatalf("typoDistance(%q, %q, %d) = %d, want %d", a, b, limit, got, want)
		}
	}
}

func fullTable(a, b string) int {
	ar, br := []rune(a), []rune(b)
	d := make([][]int, len(ar)+1)
	for i := range d {
		d[i] = make([]int, len(br)+1)
		d[i][0] = i
	}
	for j := range d[0] {
		d[0][j] = j
	}
	for i := 1; i <= len(ar); i++ {
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			d[i][j] = min(min(d[i-1][j]+1, d[i][j-1]+1), d[i-1][j-1]+cost)
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(ar)][len(br)]
}
