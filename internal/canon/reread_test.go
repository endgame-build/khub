package canon

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// listed renders what Rereads finds, one line each.
func listed(t *testing.T, doc, fmt_ string) string {
	t.Helper()
	found, err := Rereads(doc, fmt_)
	if err != nil {
		t.Fatalf("%q: %v", doc, err)
	}
	var lines []string
	for _, r := range found {
		kind := map[RereadKind]string{RereadValue: "value", RereadKey: "key", RereadOrder: "order"}[r.Kind]
		lines = append(lines, fmt.Sprintf("%s %s %v → %v", FieldPath(r.Path), kind, r.From, r.To))
	}
	return strings.Join(lines, "\n")
}

// Every place khub 0.38.0 read a document differently is listed with its path
// and both readings; a quoted value and one always read alike are not.
func TestRereads(t *testing.T) {
	md := `industry: no
quoted: 'no'
mode: 0777
start: 1:30
code: 08
size: 1e5
under: _1
power: .5e3
plain: text
year: 2026
when: 2026-01-15
team:
- on
- name: off
on: x
tier: {yes: 1}
12e4: x
`
	for _, c := range []struct{ name, doc, fmt_, want string }{
		{"md", "---\n" + md + "---\nbody: no\n", "md", `industry value false → no
mode value 511 → 777
start value 90 → 1:30
code value 08 → 8
size value 1e5 → 100000
team[0] value true → on
team[1].name value false → off
true key true → on
tier.true key true → yes`},
		{"yaml", md, "yaml", "under value 1 → _1\npower value .5e3 → 500"},
		{"json", `{"a": "no"}`, "json", ""},
		{"no fence", "industry: no\n", "md", ""},
		{"tabs", "---\na: fin\ttech\nb: 1\t2\nc: 'x\ty'\nd\te: 1\nf: a\tb\n  c\ng: a \tb\n  c\n---\n", "md",
			"a value fintech → fin\ttech\nb value 12 → 1\t2\nde key de → d\te\nf value ab c → a\tb c"},
		{"tabs in yaml", "a: fin\ttech\n", "yaml", "a value fintech → fin\ttech"},
		{"merged keys", "---\nbase: &b {k: 1, j: 2}\nl:\n- {<<: *b, id: s1}\n- {id: s2}\n- {<<: *b}\n---\n", "md",
			"l[0] order [k j id] → [id k j]"},
		{"merge list", "---\na: &a {k: 1}\nb: &b {j: 1}\nm: {<<: [*a, *b]}\n---\n", "md", "m order [j k] → [k j]"},
		{"merged keys in yaml", "base: &b {k: 1}\nl: [{<<: *b, id: s1}]\n", "yaml", ""},
		{"top-level merge", "---\n<<: {k: 1}\nid: s1\n---\n", "md", ""},
		{"a key ending in <<", "---\nm:\n  note<<: {k: 1}\n  other<<: x\n---\n", "md", "m.<< key << → note<<"},
		{"a key that lost a tab to spell <<", "---\nm:\n  <\t<: x\nn:\n  <\t<: {k: 1}\n---\n", "md",
			"m.<< key << → <\t<\nn.<< key << → <\t<"},
		{"an anchored value, once", "---\na: &x no\nb: *x\nc: &m {d: yes}\ne: {<<: *m}\n---\n", "md",
			"a value false → no\nc.d value true → yes"},
	} {
		if got := listed(t, c.doc, c.fmt_); got != c.want {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// Two keys that became one name are the reason a document stopped loading;
// any other error is not a collision.
func TestRereadsNamesAKeyCollision(t *testing.T) {
	var c *KeyCollision
	if _, err := Rereads("---\nm: {010: a, 10: b}\n---\n", "md"); !errors.As(err, &c) ||
		c.Error() != "keys 010 and 10 both read as '10'" {
		t.Errorf("got %v", err)
	}
	for _, doc := range []string{"---\na: 1\na: 2\n---\n", "---\na: 1\n'a': 2\n---\n", "---\na: [\n---\n"} {
		if _, err := Rereads(doc, "md"); err == nil || errors.As(err, &c) {
			t.Errorf("%q: got %v", doc, err)
		}
	}
}
