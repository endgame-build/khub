package canon

import (
	"fmt"
	"strings"
	"testing"
)

// Every scalar whose value differs between YAML 1.1 and 1.2 is listed with its
// path and both values; a quoted one and one both read alike are not.
func TestRereads(t *testing.T) {
	doc := `---
industry: no
quoted: 'no'
mode: 0777
start: 1:30
code: 08
size: 1e5
plain: text
year: 2026
when: 2026-01-15
team:
- on
- name: off
on: x
tier: {yes: 1}
12e4: x
---
body: no
`
	want := `industry value false → no
mode value 511 → 777
start value 90 → 1:30
code value 08 → 8
size value 1e5 → 100000
team[0] value true → on
team[1].name value false → off
true key true → on
tier.true key true → yes`
	var got []string
	for _, r := range Rereads(doc) {
		kind := "value"
		if r.Key {
			kind = "key"
		}
		got = append(got, fmt.Sprintf("%s %s %v → %v", r.Field, kind, r.From, r.To))
	}
	if out := strings.Join(got, "\n"); out != want {
		t.Errorf("got:\n%s\nwant:\n%s", out, want)
	}
	for _, none := range []string{"no frontmatter: no\n", "---\na: [\n---\n", "---\na: x\n---\n"} {
		if r := Rereads(none); r != nil {
			t.Errorf("%q: %v", none, r)
		}
	}
}

// A value under an anchor is listed once, where it is written.
func TestRereadsListAnAnchoredValueOnce(t *testing.T) {
	r := Rereads("---\na: &x no\nb: *x\nc: &m {d: yes}\ne: {<<: *m}\n---\n")
	if len(r) != 2 || r[0].Field != "a" || r[1].Field != "c.d" {
		t.Errorf("got %+v", r)
	}
}
