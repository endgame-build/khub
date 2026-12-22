package canon

import "strings"

// Reread is one frontmatter scalar that YAML 1.1 and YAML 1.2 type
// differently. Field is its path, spelled as validate spells one
// (`verified[0].by`). Key says the scalar is a mapping key, and From and To
// are then the two key names.
type Reread struct {
	Field    string
	Key      bool
	From, To any
}

// Rereads lists, in document order, the frontmatter scalars of a md document
// whose value moved when khub went from YAML 1.1 rules to YAML 1.2: From is
// the 1.1 value, To the one khub reads. A value under an anchor is listed
// where it is written, not at its aliases. Only md was read by 1.1 rules. A
// document that does not load has none; validate reports it.
func Rereads(text string) []Reread {
	yamlText, _, hasFence := ParseFrontmatter(text)
	if !hasFence {
		return nil
	}
	found := &rereader{}
	if _, err := (&resolver{sizes: map[string]int{}, rereads: found}).load(yamlText); err != nil {
		return nil
	}
	return found.out
}

// rereader follows the resolver through a document. A nil one, which every
// ordinary load has, does nothing.
type rereader struct {
	path []string
	key  bool
	out  []Reread
}

func (rr *rereader) push(step string) {
	if rr != nil {
		rr.path = append(rr.path, step)
	}
}

func (rr *rereader) pop() {
	if rr != nil {
		rr.path = rr.path[:len(rr.path)-1]
	}
}

func (rr *rereader) inKey(on bool) {
	if rr != nil {
		rr.key = on
	}
}

func (rr *rereader) scalar(s string) {
	if rr == nil {
		return
	}
	from, to := resolve11(s), ResolvePlainScalar(s)
	if equalValue(from, to) {
		return
	}
	if rr.key {
		was, _ := scalarKeyString(from)
		now, ok := scalarKeyString(to)
		if !ok {
			now = s // a float key keeps its spelling
		}
		if was == now {
			return
		}
		from, to = was, now
		rr.push(was)
		defer rr.pop()
	}
	rr.out = append(rr.out, Reread{Field: fieldPath(rr.path), Key: rr.key, From: from, To: to})
}

// fieldPath joins path as `a.b[0].c`.
func fieldPath(path []string) string {
	var b strings.Builder
	for i, step := range path {
		if i > 0 && !strings.HasPrefix(step, "[") {
			b.WriteByte('.')
		}
		b.WriteString(step)
	}
	return b.String()
}
