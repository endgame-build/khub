package canon

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

// YAML merge keys load as ruamel loads them: an explicit key wins wherever it
// sits, and explicit keys come first. The expected values were read from
// ruamel.yaml 0.19.1 (typ='rt').
func TestMergeKeys(t *testing.T) {
	cases := []struct {
		name, doc string
		want      string // keys=values of x, in order
	}{
		{"block", "base: &b\n  owner: noor\n  tier: gold\nx:\n  <<: *b\n  name: x\n",
			"name=x owner=noor tier=gold"},
		{"flow", "base: &b {owner: noor, tier: gold}\nx: {<<: *b, name: x}\n",
			"name=x owner=noor tier=gold"},
		{"list", "a: &a {k: 1, p: a}\nb: &b {k: 2, q: b}\nx:\n  <<: [*a, *b]\n  z: 3\n",
			"z=3 k=1 p=a q=b"},
		{"explicit before", "base: &b {owner: noor, tier: gold}\nx:\n  tier: silver\n  <<: *b\n",
			"tier=silver owner=noor"},
		{"explicit after", "base: &b {owner: noor, tier: gold}\nx:\n  <<: *b\n  tier: silver\n",
			"tier=silver owner=noor"},
	}
	render := func(m *omap.Map) string {
		var parts []string
		for _, k := range m.Keys() {
			v, _ := m.Get(k)
			parts = append(parts, k+"="+fmt.Sprint(v))
		}
		return strings.Join(parts, " ")
	}
	for _, c := range cases {
		doc, _, err := LoadDocMap(c.doc)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		x, _ := doc.Get("x")
		if got := render(x.(*omap.Map)); got != c.want {
			t.Errorf("%s: x = %s, want %s", c.name, got, c.want)
		}
	}
	// A quoted "<<" is an ordinary key, and a merge of a scalar is an error.
	doc, _, err := LoadDocMap("x: {\"<<\": 1}\n")
	if err != nil {
		t.Fatal(err)
	}
	if x, _ := doc.Get("x"); render(x.(*omap.Map)) != "<<=1" {
		t.Errorf("a quoted << merged: %v", x)
	}
	if _, err := LoadDoc("x: {<<: 1}\n"); err == nil {
		t.Error("a merge of a scalar loaded")
	}
	// One `<<` per mapping: goccy refuses a second, so a list is the only way
	// to merge several.
	if _, err := LoadDoc("a: &a {k: 1}\nx:\n  <<: *a\n  <<: *a\n"); err == nil {
		t.Error("a second << loaded")
	}
}

// A merge of an alias counts toward the alias budget like any alias.
func TestMergeCountsTowardTheAliasBudget(t *testing.T) {
	var b strings.Builder
	b.WriteString("a: &a\n")
	for i := range MaxAliasNodes / 2 {
		b.WriteString("  k" + strconv.Itoa(i) + ": 1\n")
	}
	doc := b.String() + "x: {<<: *a}\ny: {<<: *a}\nz: {<<: *a}\n"
	if _, err := LoadDoc(doc); err == nil || !strings.Contains(err.Error(), "aliases expand past") {
		t.Fatalf("merges past the budget: %v", err)
	}
}
