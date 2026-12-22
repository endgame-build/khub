package canon

import (
	"fmt"
	"slices"
	"strings"

	"github.com/goccy/go-yaml/token"

	"github.com/endgame-build/khub/internal/omap"
)

// RereadKind says what a Reread's From and To hold.
type RereadKind int

const (
	RereadValue RereadKind = iota // two values
	RereadKey                     // two names of one key
	RereadOrder                   // two orders of one mapping's keys, as lists
)

// Reread is one place where khub reads a document differently than khub
// 0.38.0 did. Path leads to it by key and by `[n]`. A renamed key's path ends
// in its old name.
type Reread struct {
	Path     []string
	Kind     RereadKind
	From, To any
}

// Rereads lists, in document order, what khub 0.38.0 read differently in a md
// or yaml document. There, md frontmatter followed YAML 1.1 rules and put a
// mapping's merged keys before its own; and in both formats a tab inside an
// unquoted scalar was dropped, a key ending in `<<` was a merge key, `_1` was
// a number and `.5e3` text. A value under an anchor is listed where it is
// written, not at its aliases. The order of a document's top-level keys is no
// part of a value or of a review, so it is not listed.
//
// A document khub does not read has none. The error is a *KeyCollision when
// the new reading is why.
func Rereads(text, fmt_ string) ([]Reread, error) {
	rr := &rereader{typed: resolveRuamel, names: map[*omap.Map]map[string]keyName{}}
	switch fmt_ {
	case "md":
		yamlText, _, hasFence := ParseFrontmatter(text)
		if !hasFence {
			return nil, nil
		}
		text, rr.typed, rr.mergedFirst = yamlText, resolve11, true
	case "yaml":
	default:
		return nil, nil
	}
	if _, err := (&resolver{sizes: map[string]int{}, rereads: rr}).load(text); err != nil {
		return nil, err
	}
	return rr.out, nil
}

// KeyCollision is two keys of one mapping that read as one name and once read
// as two.
type KeyCollision struct{ Key, First, Second string }

func (e *KeyCollision) Error() string {
	return fmt.Sprintf("keys %s and %s both read as '%s'", e.First, e.Second, e.Key)
}

// rereader follows the resolver through a document. A nil one, which every
// ordinary load has, does nothing.
type rereader struct {
	was         map[*token.Token]string // what goccy read a repaired token as
	typed       func(string) any        // how a plain scalar was typed
	mergedFirst bool                    // merged keys came before a mapping's own

	path    []string
	key     bool
	plain   bool   // the key being read is unquoted
	oldName string // and this is the name it had
	names   map[*omap.Map]map[string]keyName
	out     []Reread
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
		if on {
			rr.plain = false
		}
	}
}

func (rr *rereader) add(kind RereadKind, from, to any, step ...string) {
	rr.out = append(rr.out, Reread{Path: slices.Concat(rr.path, step), Kind: kind, From: from, To: to})
}

// scalar compares the readings of one plain scalar; s is its text now.
func (rr *rereader) scalar(tok *token.Token, s string) {
	if rr == nil {
		return
	}
	old, repaired := rr.was[tok]
	if !repaired {
		old = tok.Value
	}
	// A wrapped scalar was folded from its source only where goccy had lost
	// no tab of it.
	if folded, ok := foldPlain(tok.Origin, old); ok {
		if want, got := strings.Fields(folded), strings.Fields(old); len(want) <= len(got) && slices.Equal(want, got[:len(want)]) {
			old = folded
		}
	}
	from, to := rr.typed(old), ResolvePlainScalar(s)
	if !rr.key {
		if !equalValue(from, to) {
			rr.add(RereadValue, from, to)
		}
		return
	}
	was, ok := scalarKeyString(from)
	if !ok {
		was = old // a float key had no name; it was refused
	}
	now, ok := scalarKeyString(to)
	if !ok {
		now = s
	}
	rr.plain, rr.oldName = true, was
	if was != now && !wasMerge(was, now) {
		rr.add(RereadKey, was, now, was)
	}
}

// wasMerge reports a key goccy took for a merge key. A key whose tab stands
// between two `<` was read as `<<` too, but as an ordinary key.
func wasMerge(was, now string) bool {
	return was == "<<" && now != "<<" && strings.HasSuffix(now, "<<")
}

// keyName is a key of a mapping: its text as written and the name it once had.
type keyName struct{ written, old string }

// named records the key just read into m, before its value is.
func (rr *rereader) named(m *omap.Map, key, written string) {
	if rr == nil {
		return
	}
	if rr.names[m] == nil {
		rr.names[m] = map[string]keyName{}
	}
	rr.names[m][key] = keyName{written, rr.nameWas(key)}
}

// nameWas is the old name of the key just read. A quoted one never changed.
func (rr *rereader) nameWas(key string) string {
	if rr.plain {
		return rr.oldName
	}
	return key
}

// collision is the error for a second key of m that reads as key, nil when
// the two always read alike.
func (rr *rereader) collision(m *omap.Map, key, written string) error {
	if rr == nil || rr.names[m][key].old == rr.nameWas(key) {
		return nil
	}
	return &KeyCollision{Key: key, First: rr.names[m][key].written, Second: written}
}

// unmerged lists a key of m ending in `<<` whose value was merged into m.
// Under any other value the document did not load.
func (rr *rereader) unmerged(m *omap.Map, key string, val any) {
	if rr == nil || !wasMerge(rr.names[m][key].old, key) {
		return
	}
	if _, err := mergeSources(val); err == nil {
		rr.add(RereadKey, "<<", key, "<<")
	}
}

// merge lists a mapping whose merged keys moved behind its own.
func (rr *rereader) merge(explicit *omap.Map, merged []*omap.Map) {
	if rr == nil || !rr.mergedFirst || len(merged) == 0 || len(rr.path) == 0 {
		return
	}
	order := func(maps ...*omap.Map) []any {
		var keys []any
		seen := map[string]bool{}
		for _, m := range maps {
			for _, k := range m.Keys() {
				if !seen[k] {
					seen[k] = true
					keys = append(keys, k)
				}
			}
		}
		return keys
	}
	backwards := slices.Clone(merged)
	slices.Reverse(backwards)
	from, to := order(append(backwards, explicit)...), order(append([]*omap.Map{explicit}, merged...)...)
	if !slices.Equal(from, to) {
		rr.add(RereadOrder, from, to)
	}
}

// FieldPath joins path as validate spells one: `a.b[0].c`.
func FieldPath(path []string) string {
	var b strings.Builder
	for i, step := range path {
		if i > 0 && !strings.HasPrefix(step, "[") {
			b.WriteByte('.')
		}
		b.WriteString(step)
	}
	return b.String()
}
