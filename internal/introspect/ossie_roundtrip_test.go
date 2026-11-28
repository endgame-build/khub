package introspect

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie/ossietest"
	"github.com/endgame-build/khub/internal/schema"
)

// schemaJSON resolves the layer files and renders what `khub schema --format
// json` prints. A schema that does not resolve answers its error text.
func schemaJSON(t *testing.T, files []string) string {
	t.Helper()
	base, err := embeddedBase()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := schema.ResolveWith(base, files)
	if err != nil {
		return "error: " + err.Error()
	}
	provenance := omap.New()
	provenance.Set("preset", "p")
	provenance.Set("version", "1")
	text, err := canon.EncodeCLI(SchemaView(resolved, provenance))
	if err != nil {
		t.Fatal(err)
	}
	return text
}

// TestOssieTranslationKeepsEverySchema holds every schema khub ships or tests
// with printing the same `khub schema` JSON once its ontology is translated
// to Ossie, and the translation passing the upstream Ossie schema. It is the
// proof the workspace conversion rests on.
func TestOssieTranslationKeepsEverySchema(t *testing.T) {
	var dirs []string
	for _, pattern := range []string{
		"../../presets/*",
		"../../parity/corpus/preset-*",
		"../../parity/corpus/canonical/*/.khub",
	} {
		found, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, found...)
	}
	base, err := embeddedBase()
	if err != nil {
		t.Fatal(err)
	}
	translated := 0
	for _, dir := range dirs {
		ontology := filepath.Join(dir, "ontology.yaml")
		raw, err := os.ReadFile(ontology)
		if err != nil {
			continue
		}
		doc, err := schema.ParseDoc(ontology, string(raw))
		if err != nil {
			t.Fatal(err)
		}
		om, _ := doc.Get("ontology")
		m, ok := om.(*omap.Map)
		if !ok {
			continue
		}
		// The base block and a document with no types have no Ossie form.
		if entities, _ := m.Get("entities"); entities == nil {
			continue
		} else if em, ok := entities.(*omap.Map); !ok || em.Len() == 0 {
			continue
		}
		t.Run(dir, func(t *testing.T) {
			var rest []string
			for _, name := range []string{"policy.yaml", "storage.yaml"} {
				if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
					rest = append(rest, filepath.Join(dir, name))
				}
			}
			want := schemaJSON(t, append([]string{ontology}, rest...))

			out, err := schema.OssieOntology(base, doc, "p")
			if err != nil {
				t.Fatalf("translation failed: %v", err)
			}
			text, err := canon.DumpWide(out)
			if err != nil {
				t.Fatal(err)
			}
			asJSON, err := canon.EncodeCLI(out)
			if err != nil {
				t.Fatal(err)
			}
			ossietest.Ontology(t, asJSON)
			converted := filepath.Join(t.TempDir(), "ontology.yaml")
			if err := os.WriteFile(converted, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := schemaJSON(t, append([]string{converted}, rest...)); got != want {
				t.Errorf("the Ossie form prints a different schema.\n--- khub vocabulary\n%s\n--- Ossie\n%s", want, got)
			}
		})
		translated++
	}
	if translated < 10 {
		t.Fatalf("translated %d schemas, want the 2 presets, the corpus presets and the canonical workspaces", translated)
	}
}

// TestOssieTranslationKeepsBaseOverrides overrides every attribute of the
// embedded base with one facet at a time, and holds each schema that resolves
// printing the same JSON once translated.
func TestOssieTranslationKeepsBaseOverrides(t *testing.T) {
	base, err := embeddedBase()
	if err != nil {
		t.Fatal(err)
	}
	om, _ := base.Get("ontology")
	bm, _ := om.(*omap.Map).Get("base")
	attrs, _ := bm.(*omap.Map).Get("attributes")
	facets := []string{
		"{required: true}", "{required: false}", "{enum: [a, b]}", "{pattern: 'x+'}", "{default: z}",
		"{type: text}", "{type: number}", "{type: list}", "{type: object}",
		"{type: object, fields: {k: {required: true}}}", "{type: list, items: {type: number}}",
		"{fields: {k: {}}}", "{items: {enum: [p]}}", "{required: true, default: z, enum: [z, y]}",
	}
	checked := 0
	for _, name := range attrs.(*omap.Map).Keys() {
		if name == "type" {
			continue // the discriminator is not a type's to redeclare
		}
		for _, facet := range facets {
			legacy := "ontology:\n  entities:\n    note:\n      attributes:\n        " + name + ": " + facet + "\n"
			dir := t.TempDir()
			before := filepath.Join(dir, "before.yaml")
			if err := os.WriteFile(before, []byte(legacy), 0o644); err != nil {
				t.Fatal(err)
			}
			want := schemaJSON(t, []string{before})
			if len(want) > 6 && want[:6] == "error:" {
				continue
			}
			doc, err := schema.ParseDoc(before, legacy)
			if err != nil {
				t.Fatal(err)
			}
			out, err := schema.OssieOntology(base, doc, "p")
			if err != nil {
				t.Errorf("%s: %s resolves and does not translate: %v", name, facet, err)
				continue
			}
			text, err := canon.DumpWide(out)
			if err != nil {
				t.Fatal(err)
			}
			asJSON, err := canon.EncodeCLI(out)
			if err != nil {
				t.Fatal(err)
			}
			ossietest.Ontology(t, asJSON)
			after := filepath.Join(dir, "after.yaml")
			if err := os.WriteFile(after, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := schemaJSON(t, []string{after}); got != want {
				t.Errorf("%s: %s prints a different schema once translated.\n--- Ossie document\n%s", name, facet, text)
			}
			checked++
		}
	}
	if checked < 100 {
		t.Fatalf("checked %d overrides, want most of the %d combinations to resolve", checked, len(facets)*attrs.(*omap.Map).Len())
	}
}
