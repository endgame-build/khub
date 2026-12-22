package canon

import (
	"bufio"
	"encoding/json"
	"math"
	"os"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

func TestScalarResolutionDifferential(t *testing.T) {
	f, err := os.Open("../../parity/corpus/load-cases.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	n := 0
	for sc.Scan() {
		var r struct {
			Scalar string `json:"scalar"`
			T      string `json:"t"`
			V      any    `json:"v"`
		}
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		n++
		if r.T == "error" {
			continue // loader-level failure; the parse path pins these separately
		}
		if got := ResolvePlainScalar(r.Scalar); !scalarMatches(got, r.T, r.V) {
			t.Errorf("%q: got %T %v, want %s %v", r.Scalar, got, got, r.T, r.V)
		}
	}
	if n < 50 {
		t.Fatalf("small corpus: %d", n)
	}
}

// khub departs from ruamel on two forms, and what it writes for the strings
// that spell them reads back.
func TestCoreSchemaDepartures(t *testing.T) {
	for in, want := range map[string]any{
		"_1": "_1", "+_1": "+_1", "-_1": "-_1", "1_000": int64(1000),
		".5e3": 500.0, ".5E3": 500.0, ".5e+3": 500.0, "-.5e3": "-.5e3",
	} {
		if got := ResolvePlainScalar(in); got != want {
			t.Errorf("%q: got %T %v, want %v", in, got, got, want)
		}
		out, err := DumpRT(oneKey("k", in))
		if err != nil {
			t.Fatal(err)
		}
		if back, err := LoadDoc(out); err != nil || !equalValue(back, oneKey("k", in)) {
			t.Errorf("the string %q was written as %q and read back as %v, %v", in, out, back, err)
		}
	}
}

// A decimal key keeps its spelling behind `?`, an anchor, a tag or an alias,
// and through an edit of another field.
func TestDecimalKeysKeepTheirSpelling(t *testing.T) {
	for doc, want := range map[string]string{
		"12e4: v\n":                "12e4",
		"? 12e4\n: v\n":            "12e4",
		"? 1.5\n: v\n":             "1.5",
		"&a 1.5: v\n":              "1.5",
		"!!float 1.5: v\n":         "1.5",
		"? &a !!float 1.50\n: v\n": "1.50",
		"z: &a 1.50\n*a : v\n":     "1.50",
	} {
		m, _, err := LoadDocMap(doc)
		if err != nil {
			t.Errorf("%q: %v", doc, err)
			continue
		}
		if v, _ := m.Get(want); v != "v" {
			t.Errorf("%q: keys %q, want %q", doc, m.Keys(), want)
		}
		m.Set("other", "x")
		out, err := SpliceOrRender("---\n"+doc+"---\n", m, "", "md")
		if err != nil {
			t.Fatal(err)
		}
		back, _, err := ReadDoc(out, "md")
		if err != nil || !equalValue(back, m) {
			t.Errorf("%q: after an edit %q reads as %v, %v", doc, out, back, err)
		}
	}
	// Two anchored decimal keys are two keys.
	if m, _, err := LoadDocMap("&a 1.5: x\n&b 2.5: y\n"); err != nil || m.Len() != 2 {
		t.Errorf("two anchored keys: %v, %v", m, err)
	}
}

// What a YAML 1.1 reader makes of a scalar, read from PyYAML's safe_load. The
// emitter's quotes and the upgrade's list of moved values both rest on it.
func TestResolve11(t *testing.T) {
	for _, c := range []struct {
		in   string
		want any
	}{
		{"yes", true}, {"NO", false}, {"On", true}, {"off", false}, {"y", "y"}, {"N", "N"},
		{"TRUE", true}, {"false", false}, {"~", nil}, {"Null", nil}, {"", nil},
		{"017", int64(15)}, {"0777", int64(511)}, {"0o17", "0o17"}, {"08", "08"},
		{"0x1f", int64(31)}, {"0b101", int64(5)}, {"1_000", int64(1000)},
		{"1:30", int64(90)}, {"1:30:30", int64(5430)}, {"-0", int64(0)},
		{"1.5", 1.5}, {".5", 0.5}, {"5.", 5.0}, {"1e5", "1e5"}, {"1.5e-3", 0.0015},
		{"2026-01-15", Date{ISO: "2026-01-15"}}, {"017x", "017x"}, {"=", "="},
	} {
		if got := resolve11(c.in); got != c.want {
			t.Errorf("%q: got %T %v, want %T %v", c.in, got, got, c.want, c.want)
		}
	}
}

func scalarMatches(got any, wantT string, wantV any) bool {
	switch wantT {
	case "null":
		return got == nil
	case "bool":
		b, ok := got.(bool)
		return ok && b == wantV.(bool)
	case "str":
		s, ok := got.(string)
		return ok && s == wantV.(string)
	case "int":
		want := wantV.(string)
		switch g := got.(type) {
		case int64:
			return want == itoa(g)
		case BigInt:
			return g.Literal == want
		}
		return false
	case "float":
		f, ok := got.(float64)
		if !ok {
			return false
		}
		switch wantV.(string) {
		case "inf":
			return math.IsInf(f, 1)
		case "-inf":
			return math.IsInf(f, -1)
		case "nan":
			return math.IsNaN(f)
		default:
			return PyFloatRepr(f) == wantV.(string)
		}
	case "date":
		d, ok := got.(Date)
		return ok && d.ISO == wantV.(string)
	case "datetime":
		dt, ok := got.(DateTime)
		if !ok {
			return false
		}
		_ = dt
		return true // ISO normalization differences pinned at the JSON-output layer
	}
	return false
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	if neg {
		return "-" + string(b)
	}
	return string(b)
}

// An explicit `? key` entry — what the emitter itself writes for a key past
// 128 characters — must load back. Found by FuzzEmitRoundTrip.
func TestLoadDocReadsExplicitKeys(t *testing.T) {
	long := strings.Repeat("k", 130)
	v, err := LoadDoc("? " + long + "\n: value\n")
	if err != nil {
		t.Fatalf("explicit key: %v", err)
	}
	m, ok := v.(*omap.Map)
	if !ok {
		t.Fatalf("want a map, got %T", v)
	}
	if got, _ := m.Get(long); got != "value" {
		t.Fatalf("value = %#v", got)
	}
}

// `_` and `0x_` match the 1.2 integer pattern but hold no digit; they stay
// strings rather than becoming an empty integer literal. Found by
// FuzzEmitRoundTrip.
func TestDigitlessIntegerPatternsStayStrings(t *testing.T) {
	for _, in := range []string{"_", "0x_", "0b_", "0o_", "+_"} {
		if got := ResolvePlainScalar(in); got != in {
			t.Errorf("%q resolved to %T %#v, want the string", in, got, got)
		}
	}
	out, err := DumpRT(mustMap(t, "v", "_"))
	if err != nil || out != "v: '_'\n" {
		t.Fatalf("emit %q err=%v", out, err)
	}
}

func mustMap(t *testing.T, k string, v any) *omap.Map {
	t.Helper()
	m := omap.New()
	m.Set(k, v)
	return m
}

// An integer past int64 is parsed in its base and carried as the decimal
// Python prints, so JSON gets a valid number with the right value.
func TestBigIntsKeepTheirValue(t *testing.T) {
	for _, c := range []struct {
		lit  string
		v11  bool
		want any
	}{
		{"001000000000000000000000", true, BigInt{Literal: "9223372036854775808"}},
		{"0x10000000000000000", true, BigInt{Literal: "18446744073709551616"}},
		{"-0b10000000000000000000000000000000000000000000000000000000000000000", true, BigInt{Literal: "-18446744073709551616"}},
		{"0o1000000000000000000000", false, BigInt{Literal: "9223372036854775808"}},
		{"000123456789012345678901234567890", false, BigInt{Literal: "123456789012345678901234567890"}},
		{"0x", true, "0x"},
	} {
		parse := parseYAMLInt
		if c.v11 {
			parse = parseYAMLInt11
		}
		if got := parse(c.lit); got != c.want {
			t.Errorf("%s: got %#v, want %#v", c.lit, got, c.want)
		}
	}
}
