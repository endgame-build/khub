// Package ossietest checks documents against the Apache Ossie JSON Schemas,
// vendored under testdata from the commit README.md names. It is a test
// oracle. khub's own reader is the walk in internal/schema, and this package
// tells a test whether upstream agrees with what khub writes.
package ossietest

import (
	"bytes"
	"embed"
	"sync"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

//go:embed testdata/ossie-0.3.0.dev0/*.json
var schemas embed.FS

const (
	dir = "testdata/ossie-0.3.0.dev0/"
	// The ontology schema refers to the core schema by this address.
	coreURL     = "https://raw.githubusercontent.com/apache/ossie/main/core-spec/ossie-schema.json"
	ontologyURL = "https://github.com/apache/ossie/ontology/ontology.json"
)

// compiled holds both schemas: the core one is the semantic model's, and the
// ontology one refers to it.
var compiled = sync.OnceValues(func() (map[string]*jsonschema.Schema, error) {
	c := jsonschema.NewCompiler()
	for url, file := range map[string]string{coreURL: "ossie-schema.json", ontologyURL: "ontology.json"} {
		raw, err := schemas.ReadFile(dir + file)
		if err != nil {
			return nil, err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		if err := c.AddResource(url, doc); err != nil {
			return nil, err
		}
	}
	out := map[string]*jsonschema.Schema{}
	for _, url := range []string{coreURL, ontologyURL} {
		s, err := c.Compile(url)
		if err != nil {
			return nil, err
		}
		out[url] = s
	}
	return out, nil
})

// Ontology fails the test when the JSON text is not a valid Ossie ontology
// document.
func Ontology(t *testing.T, jsonText string) { validate(t, ontologyURL, "ontology", jsonText) }

// Model fails the test when the JSON text is not a valid Ossie semantic model
// document.
func Model(t *testing.T, jsonText string) { validate(t, coreURL, "semantic model", jsonText) }

func validate(t *testing.T, url, what, jsonText string) {
	t.Helper()
	all, err := compiled()
	if err != nil {
		t.Fatalf("the vendored Ossie schemas do not compile: %v", err)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(jsonText)))
	if err != nil {
		t.Fatalf("not JSON: %v", err)
	}
	if err := all[url].Validate(doc); err != nil {
		t.Errorf("not a valid Ossie %s: %v\n%s", what, err, jsonText)
	}
}
