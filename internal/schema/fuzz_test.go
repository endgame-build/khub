package schema

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/ossie/ossietest"
)

// fuzzSchema builds a khub-vocabulary ontology from fuzz bytes. Every choice
// reads one byte, so the same input gives the same schema, and an exhausted
// input reads zeros.
func fuzzSchema(data []byte) string {
	pos := 0
	next := func(n int) int {
		b := 0
		if pos < len(data) {
			b = int(data[pos])
		}
		pos++
		return b % n
	}
	q := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b)
	}
	pick := func(pool []string) string { return pool[next(len(pool))] }

	typeNames := []string{"alpha", "order", "use-case", "ALPHA", "string"}[:1+next(5)]
	attrNames := []string{"title", "created", "tags", "kind", "date", "x_y", "My Field", "draft", "Title", "updated", "author"}
	relNames := []string{"rel", "related", "from", "parent"}

	// olds numbers the old names, so no two elements claim one.
	olds := 0
	renamedFrom := func() string {
		olds++
		return fmt.Sprintf("renamed_from: [old%d]", olds)
	}

	var attr func(depth int) string
	attr = func(depth int) string {
		var parts []string
		kind := pick([]string{"", "text", "number", "date", "datetime", "bool", "list", "object"})
		if kind != "" {
			parts = append(parts, "type: "+kind)
		}
		if r := pick([]string{"", "true", "false"}); r != "" {
			parts = append(parts, "required: "+r)
		}
		if e := pick([]string{"", `["a", "b"]`, `["it's", ""]`, "", ""}); e != "" {
			parts = append(parts, "enum: "+e)
			if strings.Contains(e, `"a"`) && depth == 0 && next(3) == 1 {
				parts = append(parts, "renamed_values: {was: a}")
			}
		}
		if depth == 0 && next(4) == 1 {
			parts = append(parts, renamedFrom())
		}
		if p := pick([]string{"", `\d+`, `a'b`, "", ""}); p != "" {
			parts = append(parts, "pattern: "+q(p))
		}
		if d := pick([]string{"", "true", "3", `"s"`, "", ""}); d != "" {
			parts = append(parts, "default: "+d)
		}
		if depth < 2 && next(2) == 0 {
			switch kind {
			case "object":
				parts = append(parts, "fields: {f: "+attr(depth+1)+", g: {}}")
			case "list":
				parts = append(parts, "items: "+attr(depth+1))
			}
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}

	var b strings.Builder
	b.WriteString("ontology:\n  entities:\n")
	for _, tn := range typeNames {
		fmt.Fprintf(&b, "    %s:\n", q(tn))
		if next(3) == 0 {
			b.WriteString("      when: a moment worth capturing\n")
		}
		b.WriteString("      attributes:\n        seed: {}\n")
		for i, n := 0, next(5); i < n; i++ {
			fmt.Fprintf(&b, "        %s: %s\n", q(attrNames[(next(len(attrNames))+i)%len(attrNames)]+strings.Repeat("_", i)), attr(0))
		}
		b.WriteString("      relations:\n        seed_rel: {to: any}\n")
		for i, n := 0, next(4); i < n; i++ {
			to := q(pick(typeNames))
			switch next(4) {
			case 0:
				to = "any"
			case 1:
				to = "[" + q(typeNames[0]) + ", " + q(pick(typeNames)) + "]"
			}
			spec := "to: " + to
			for _, flag := range []string{"many", "required", "acyclic"} {
				if next(3) == 0 {
					spec += ", " + flag + ": true"
				}
			}
			if next(3) == 0 {
				spec += ", inverse: inv"
			}
			if next(4) == 1 {
				spec += ", " + renamedFrom()
			}
			fmt.Fprintf(&b, "        %s: {%s}\n", q(relNames[i]), spec)
		}
	}
	return b.String()
}

// FuzzTranslateRoundTrip holds every khub-vocabulary ontology that resolves
// translating to an Ossie document that resolves to the same schema.
func FuzzTranslateRoundTrip(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{3, 0, 4, 1, 1, 1, 1, 1, 2, 2, 2, 2, 2, 3, 3, 3, 3, 3, 0, 0, 7, 0, 0, 0, 0, 0, 3, 1, 0, 0, 0, 0})
	f.Add([]byte{1, 1, 3, 6, 0, 0, 0, 0, 1, 4, 7, 1, 0, 0, 2, 0, 0, 5, 2, 1, 1, 1, 0, 0, 0, 2, 1, 1, 0, 0, 0})
	f.Add([]byte("the quick brown fox jumps over the lazy dog, twice, and then once more for luck"))
	f.Fuzz(func(t *testing.T, data []byte) {
		legacy := fuzzSchema(data)
		base := loadYAMLDoc(t, coreBase)
		before, err := ResolveWith(base, writeSchemaFiles(t, legacy))
		if err != nil {
			t.Skip() // the generator made a schema khub refuses in either form
		}
		doc, err := OssieOntology(base, loadYAMLDoc(t, legacy), "fuzz")
		if err != nil {
			t.Fatalf("a schema that resolves does not translate: %v\n%s", err, legacy)
		}
		text, err := canon.DumpWide(doc)
		if err != nil {
			t.Fatal(err)
		}
		asJSON, err := canon.EncodeCLI(doc)
		if err != nil {
			t.Fatal(err)
		}
		ossietest.Ontology(t, asJSON)
		after, err := ResolveWith(base, writeSchemaFiles(t, text))
		if err != nil {
			t.Fatalf("the translation does not resolve: %v\n--- khub vocabulary\n%s--- Ossie\n%s", err, legacy, text)
		}
		if want, got := describe(before), describe(after); got != want {
			t.Fatalf("the translation resolves differently.\n--- khub vocabulary\n%s%s--- Ossie\n%s%s", legacy, want, text, got)
		}
		if len(after.Unevaluated) > 0 {
			t.Fatalf("the translation holds constructs khub does not evaluate: %+v\n%s", after.Unevaluated, text)
		}
	})
}
