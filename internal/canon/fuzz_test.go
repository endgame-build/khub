package canon

// The four fuzz targets .claude/rules/testing.md asks for. The golden corpus
// proves canon on inputs somebody once wrote down; these prove the properties
// that must hold on inputs nobody did — the shape of every rustfmt/ruff
// idempotency bug on record. `go test` runs the seed corpus; `go test
// -fuzz=FuzzEmitRoundTrip ./internal/canon` explores from it.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml/lexer"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
)

// Fixed order, so a failure always names the same dialect or profile first.
var (
	dialects = []struct {
		name string
		fn   func(any) (string, error)
	}{{"cli", EncodeCLI}, {"disk", EncodeDisk}}
	profiles = []struct {
		name string
		fn   func(any) (string, error)
	}{{"rt", DumpRT}, {"safe", DumpWide}}
)

// seedField adds the named string field of every row in a jsonl corpus.
func seedField(f *testing.F, corpus, field string) {
	f.Helper()
	scanCorpus(f, corpus, func(line []byte) {
		v, err := DecodeOrderedJSON(line)
		if err != nil {
			f.Fatalf("%s: %v", corpus, err)
		}
		if s, ok := v.(*omap.Map); ok {
			if text, has := s.Get(field); has {
				if str, ok := text.(string); ok {
					f.Add(str)
				}
			}
		}
	})
}

// seedFrontmatter adds the YAML frontmatter of every entity file under the
// corpus tree — the hand-authored, comment-bearing documents splice must keep.
func seedFrontmatter(f *testing.F) {
	f.Helper()
	files, err := filepath.Glob("../../parity/corpus/canonical/*/*/*.md")
	if err != nil {
		f.Fatal(err)
	}
	nested, _ := filepath.Glob("../../parity/corpus/canonical/*/*/*/*.md")
	annotated, _ := filepath.Glob("../../parity/corpus/annotated/*.yaml")
	files = append(append(files, nested...), annotated...)
	if len(files) < 20 {
		f.Fatalf("suspiciously small corpus: %d files", len(files))
	}
	for _, path := range files {
		raw, err := os.ReadFile(path)
		if err != nil {
			f.Fatal(err)
		}
		if filepath.Ext(path) == ".md" {
			yamlText, _, hasFence := ParseFrontmatter(string(raw))
			if hasFence {
				f.Add(yamlText)
			}
			continue
		}
		f.Add(string(raw))
	}
}

// seedOps adds documents shaped for the delete and rename splices: block
// values, quoted keys, comments on every side of a pair, CRLF.
func seedOps(f *testing.F) {
	f.Helper()
	for _, s := range []string{
		"# h\ntype: adr\nstatus: accepted  # c\n# above\ndraft: true\ntitle: X\n",
		"\"status\": x\ntags:\n- a\n- b   # last\n# after\nnext: 1\n",
		"text: |\n  one\n\n  two\nmeta: {a: 1}  # c\nb: 2",
		"alpha:\n  type: repo\n  draft: false # d\n  status: active\n# between\nbeta:\n  x: 1\n",
		"# h\r\na: 1\r\ndraft: true\r\nstatus: x  # c\r\n",
		"desc: the quick brown\n  fox jumps\nlist:\n  - x\n  - y\nz: 0\n",
		"generated:\n  by: khub  # writer\n# about rows\nrows:\n  a:\n    type: x\n  # inside\n  b:\n    tags:\n    - t   # last\n",
		"title: Cm  # title note\nverified:\n- {by: human:a, at: 2026-01-01T00:00:00Z, rev: r1}  # first\nsrc: {by: a}  # bare\n",
	} {
		f.Add(s)
	}
}

// FuzzJSONValid: whatever the ordered decoder accepts, both encoders must
// re-emit as JSON encoding/json agrees is valid — the CLI dialect with its
// ASCII escapes and the on-disk dialect with raw UTF-8.
func FuzzJSONValid(f *testing.F) {
	seedField(f, "../../parity/corpus/json-cases.jsonl", "cli")
	seedField(f, "../../parity/corpus/json-cases.jsonl", "disk")
	f.Fuzz(func(t *testing.T, text string) {
		v, err := DecodeOrderedJSON([]byte(text))
		if err != nil {
			t.Skip()
		}
		for _, d := range dialects {
			name, enc := d.name, d.fn
			out, err := enc(v)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("%s produced invalid JSON for %q: %q", name, text, out)
			}
		}
	})
}

// FuzzReconcatIdentity: a splice that changes nothing must reproduce the
// source byte for byte — the T1c property, through the public API. Renaming
// the first key away and back is a change that cancels out, so it must too,
// whenever the source spells that key the way the emitter would.
func FuzzReconcatIdentity(f *testing.F) {
	seedFrontmatter(f)
	seedOps(f)
	f.Fuzz(func(t *testing.T, text string) {
		m, _, err := LoadDocMap(text, Mode12)
		if err != nil || m == nil {
			t.Skip()
		}
		out, err := SpliceMapping([]byte(text), m, Mode12)
		if refused(err) {
			t.Skip()
		}
		if err != nil {
			t.Fatalf("splice: %v", err)
		}
		if string(out) != text {
			t.Fatalf("no-change splice moved bytes:\n--- src\n%s\n--- out\n%s", text, out)
		}
		if m.Len() == 0 {
			return
		}
		key := m.Keys()[0]
		fresh := freshKey(m)
		there, err := SpliceMapping([]byte(text), renamedKey(m, key, fresh), Mode12, Rename{Path: []string{key}, To: fresh})
		if refused(err) {
			return
		}
		if err != nil {
			t.Fatalf("rename: %v", err)
		}
		back, err := SpliceMapping(there, m, Mode12, Rename{Path: []string{fresh}, To: key})
		if refused(err) {
			// The key may render in a shape the lexer cannot reconcat: goccy
			// drops the space in `'0' :`, so T1c refuses the renamed text.
			return
		}
		if err != nil {
			t.Fatalf("rename back: %v\n%s", err, there)
		}
		if spelled, ok := renderKey(key); ok && spelled == keySpelling(t, text, key) && string(back) != text {
			t.Fatalf("rename and back moved bytes:\n--- src\n%s\n--- out\n%s", text, back)
		}
	})
}

// FuzzSpliceIdempotent: changing a value, deleting a key, renaming a key,
// growing a list, appending a key to the first nested mapping and turning a
// block into a scalar each splice to a document that reads back as asked, and
// splicing the same want again changes nothing.
func FuzzSpliceIdempotent(f *testing.F) {
	seedFrontmatter(f)
	seedOps(f)
	f.Fuzz(func(t *testing.T, text string) {
		m, _, err := LoadDocMap(text, Mode12)
		if err != nil || m == nil || m.Len() == 0 {
			t.Skip()
		}
		keys := m.Keys()
		first := keys[0]
		switch v, _ := m.Get(first); v.(type) {
		case *omap.Map, []any:
			// only a scalar value is spliced in place
		default:
			edited := renamedKey(m, first, first)
			edited.Set(first, "fuzzed")
			spliceTwice(t, text, edited)
		}
		spliceTwice(t, text, withoutKey(m, keys[len(keys)/2]))
		fresh := freshKey(m)
		spliceTwice(t, text, renamedKey(m, first, fresh), Rename{Path: []string{first}, To: fresh})
		for _, k := range keys {
			v, _ := m.Get(k)
			switch x := v.(type) {
			case []any:
				// The first list grows by one item; the first block becomes a scalar.
				if len(x) > 0 {
					grown := renamedKey(m, "", "")
					grown.Set(k, append(slices.Clone(x), "fuzzed"))
					spliceTwice(t, text, grown)
				}
				flat := renamedKey(m, "", "")
				flat.Set(k, "fuzzed")
				spliceTwice(t, text, flat)
			}
			if block, ok := mapValue(m, k); ok && block.Len() > 0 {
				grown := renamedKey(block, "", "")
				grown.Set(freshKey(block), "fuzzed")
				outer := renamedKey(m, "", "")
				outer.Set(k, grown)
				spliceTwice(t, text, outer)
				flat := renamedKey(m, "", "")
				flat.Set(k, "fuzzed")
				spliceTwice(t, text, flat)
				break
			}
		}
	})
}

// mapValue is m's value at k when that value is a mapping.
func mapValue(m *omap.Map, k string) (*omap.Map, bool) {
	v, _ := m.Get(k)
	block, ok := v.(*omap.Map)
	return block, ok
}

// spliceTwice splices want into text, requires the result to read back as
// want, and requires a second splice of the same want to change nothing.
// ErrNoSplice at either step is the fallback policy, not a failure: the write
// path then re-emits the whole document.
func spliceTwice(t *testing.T, text string, want *omap.Map, renames ...Rename) {
	t.Helper()
	first, err := SpliceMapping([]byte(text), want, Mode12, renames...)
	if refused(err) {
		return
	}
	if err != nil {
		t.Fatalf("first splice: %v", err)
	}
	back, _, err := LoadDocMap(string(first), Mode12)
	if err != nil || back == nil {
		t.Fatalf("spliced document does not parse: %v\n%s", err, first)
	}
	if !equalValue(back, want) {
		t.Fatalf("spliced document does not read back as asked:\n%s", first)
	}
	second, err := SpliceMapping(first, want, Mode12)
	if refused(err) {
		return
	}
	if err != nil {
		t.Fatalf("second splice: %v", err)
	}
	if string(second) != string(first) {
		t.Fatalf("splice is not idempotent:\n--- first\n%s\n--- second\n%s", first, second)
	}
}

// renamedKey copies m with key from renamed to to, in place.
func renamedKey(m *omap.Map, from, to string) *omap.Map {
	out := omap.New()
	for _, k := range m.Keys() {
		v, _ := m.Get(k)
		if k == from {
			k = to
		}
		out.Set(k, v)
	}
	return out
}

// withoutKey copies m without key.
func withoutKey(m *omap.Map, key string) *omap.Map {
	out := renamedKey(m, key, key)
	out.Delete(key)
	return out
}

// freshKey is a top-level key name m does not hold.
func freshKey(m *omap.Map) string {
	k := "renamed_key"
	for {
		if _, taken := m.Get(k); !taken {
			return k
		}
		k += "_"
	}
}

// keySpelling is the source text of a top-level key's token.
func keySpelling(t *testing.T, text, key string) string {
	t.Helper()
	locs, err := keyLocs(text)
	if err != nil {
		return ""
	}
	loc, ok := locs[pathKey([]string{key})]
	if !ok {
		return ""
	}
	toks := lexer.Tokenize(text)
	i, ok := tokenIndex(toks)[loc.offset]
	if !ok {
		return ""
	}
	origin := toks[i].Origin
	return strings.TrimRight(origin[leadLen(origin):], spaceChars)
}

// FuzzEmitRoundTrip: what the emitter writes, the loader reads back, and
// emitting that again changes nothing — in both profiles. This is gofmt's
// own loop applied to the ruamel-shaped emitter.
func FuzzEmitRoundTrip(f *testing.F) {
	seedField(f, "../../parity/corpus/emit-cases.jsonl", "rt")
	seedField(f, "../../parity/corpus/emit-cases.jsonl", "safe")
	f.Fuzz(func(t *testing.T, text string) {
		// Known loader gap, found by this target: goccy treats U+2028, U+2029
		// and U+0085 inside a quoted scalar as YAML 1.1 line breaks and folds
		// them with extra spaces on every load, so the loop never converges
		// (`0: ' '` → `'   '` → `"\L    "`). ruamel in 1.2 mode reads
		// them as plain characters. A parser fidelity issue, not the emitter's;
		// the crasher stays in testdata/fuzz as the record.
		if strings.ContainsAny(text, "\u2028\u2029\u0085") {
			t.Skip()
		}
		v, err := LoadDoc(text)
		if err != nil {
			t.Skip()
		}
		// The same gap reached through the escape spelling: a double-quoted
		// `\L`, `\P` or `\N` loads to the raw character, which the text
		// check above cannot see. The nightly fuzz found it on its first run.
		if holdsLineSeparator(v) {
			t.Skip()
		}
		// Second known gap: goccy lexes `<<` inside a plain scalar (`0<<: null`) as a
		// merge key on the way back in, though it read the same key fine the first
		// time; ruamel treats it as a plain string. Crasher kept as the record.
		if strings.Contains(text, "<<") {
			t.Skip()
		}
		// Third known gap, and this one is ruamel's own, reproduced byte for
		// byte (checked against ruamel 0.19.1): a plain scalar wider than the
		// profile is folded at a space, and the fold loses what was there. A
		// simple key (one line, at most 128 runes) folds into a continuation
		// line that reads as a new key (`<79 zeros> \n  0:`), which neither
		// emitter can load back; a run of two or more spaces folds to one on
		// reload, so the second emit is shorter. The two seeds in testdata/fuzz
		// are the record. Only a whole-document re-emit can reach either —
		// splice keeps a hand-written scalar's bytes — and no schema declares
		// such a key.
		if hasFoldHazard(v, 0, 80) {
			t.Skip()
		}
		for _, p := range profiles {
			name, dump := p.name, p.fn
			first, err := dump(v)
			if err != nil {
				t.Skip() // not every value is emittable (unsupported types)
			}
			// Fourth known gap, a loader one like the first two: when a fold
			// leaves an indicator alone on its continuation line (`  - `),
			// goccy keeps that line's trailing space while ruamel folds it
			// away, so the value grows a space on each pass. ruamel's own
			// round trip of the same bytes is stable. Seed kept as the record.
			if indicatorLine.MatchString(first) {
				t.Skip()
			}
			// Fifth known gap, a loader one: goccy refuses a plain value folded
			// onto a continuation line under an explicit `? ` key, which PyYAML
			// and ruamel both read back. Only a key holding a line break is
			// written as `? `, and no schema declares one. Seed kept as the record.
			if strings.HasPrefix(first, "? ") || strings.Contains(first, "\n? ") {
				t.Skip()
			}
			again, err := LoadDoc(first)
			if err != nil {
				t.Fatalf("%s: emitter output does not parse: %v\n%s", name, err, first)
			}
			second, err := dump(again)
			if err != nil {
				t.Fatalf("%s: second emit: %v", name, err)
			}
			if second != first {
				t.Fatalf("%s emit is not idempotent for %q:\n--- first\n%q\n--- second\n%q", name, text, first, second)
			}
		}
	})
}

// FuzzFrontmatterJSONValid: whatever md frontmatter the scan accepts under
// YAML 1.1, both JSON dialects must re-emit as valid JSON. The three other
// targets fuzz JSON or text the loader already shaped; this one starts where
// an entity starts, so a scalar that resolves to a value JSON has no token
// for (`.inf` became `+.Inf`) fails here instead of in an agent's parser.
// Seeded from the 1.1-vs-1.2 resolution corpus, one `a: <scalar>` per row.
func FuzzFrontmatterJSONValid(f *testing.F) {
	scanCorpus(f, "../../parity/corpus/load-cases.jsonl", func(line []byte) {
		v, err := DecodeOrderedJSON(line)
		if err != nil {
			f.Fatalf("load-cases.jsonl: %v", err)
		}
		if row, ok := v.(*omap.Map); ok {
			if s, has := row.Get("scalar"); has {
				if str, ok := s.(string); ok {
					f.Add("a: " + str)
				}
			}
		}
	})
	f.Fuzz(func(t *testing.T, fm string) {
		meta, _, err := Parse("---\n"+fm+"\n---\nbody\n", "md")
		if err != nil || meta == nil {
			t.Skip()
		}
		for _, d := range dialects {
			name, enc := d.name, d.fn
			out, err := enc(meta)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if !json.Valid([]byte(out)) {
				t.Fatalf("%s produced invalid JSON for %q: %q", name, fm, out)
			}
		}
	})
}

// hasFoldHazard reports whether any scalar under v is wide enough to fold at
// the profile width and would lose bytes doing so: a simple key (one line,
// at most 128 runes; the explicit `? ` form above that folds safely) holding
// a space, or any string holding a run of two or more spaces. col is the
// column the scalar starts at, over-approximated for a value (its key may be
// quoted), which errs on the side of skipping.
func hasFoldHazard(v any, col, width int) bool {
	oneLine := func(s string) bool { return !strings.ContainsAny(s, "\n\r\u0085  ") }
	switch x := v.(type) {
	case string:
		return col+len([]rune(x)) > width && oneLine(x) && strings.Contains(x, "  ")
	case *omap.Map:
		for _, k := range x.Keys() {
			n := len([]rune(k))
			if col+n > width && oneLine(k) &&
				(strings.Contains(k, "  ") || (n <= 128 && strings.Contains(k, " "))) {
				return true
			}
			child, _ := x.Get(k)
			next := col + 2
			if _, ok := child.(string); ok {
				next = col + n + 4 // `key: ` or `'key': `
			}
			if hasFoldHazard(child, next, width) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if hasFoldHazard(item, col+2, width) {
				return true
			}
		}
	}
	return false
}

// indicatorLine matches a folded continuation line holding only a block
// indicator and the space the fold left after it.
var indicatorLine = regexp.MustCompile(`(?m)^ +[-?:] $`)

// holdsLineSeparator reports whether any string under v carries one of the
// three characters goccy reads as a YAML 1.1 line break inside a quoted
// scalar (U+2028, U+2029, U+0085).
func holdsLineSeparator(v any) bool {
	switch x := v.(type) {
	case string:
		return strings.ContainsAny(x, "\u2028\u2029\u0085")
	case *omap.Map:
		for _, k := range x.Keys() {
			child, _ := x.Get(k)
			if strings.ContainsAny(k, "\u2028\u2029\u0085") || holdsLineSeparator(child) {
				return true
			}
		}
	case []any:
		for _, item := range x {
			if holdsLineSeparator(item) {
				return true
			}
		}
	}
	return false
}

// refused is a splice that wrote nothing on purpose: the fallback policy
// (ErrNoSplice), or a file of several documents whose change could only be
// made by re-emitting the first without the rest.
func refused(err error) bool {
	var l *errs.Located
	return errors.Is(err, ErrNoSplice) || (errors.As(err, &l) && l.Message == errs.MultipleDocuments().Message)
}
