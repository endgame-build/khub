// mcp_shapes.go declares which commands `khub mcp` exposes and the shape of the
// JSON each one prints. A shape belongs to a command, never to an entity type:
// the one part a workspace decides is the field names of a frontmatter record,
// which the caller passes in from the resolved schema.
//
// The key order and the values are the command's own. These shapes only
// describe them, and a test holds every parity fixture to its shape.

package cli

import (
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/trust"
)

// mcpSpec is one exposed command.
type mcpSpec struct {
	// output is the JSON Schema of the command's stdout. fields are the field
	// names the workspace's types declare.
	output func(fields []string) *omap.Map

	// describe replaces the command's own help line where that line would not
	// lead a model to the right tool.
	describe string

	// required are the positionals the command refuses to go without although
	// its usage line brackets them.
	required []string

	// narrows are the arguments that make an answer smaller. A refusal of one
	// that is too large names them.
	narrows []string

	// widens are the options that add to an answer. The same refusal says to leave
	// out the ones the call gave.
	widens []string

	// writes are the options that write. The tool does not offer them.
	writes []string
}

var mcpSpecs = map[string]mcpSpec{
	"status": {output: fixedShape(jsObject(
		"counts", jsMapOf(jsType("integer")),
		"total", jsType("integer"), "draft", jsType("integer"), "active", jsType("integer"),
		"orphan", jsType("integer"), "stale", jsType("integer"), "expired", jsType("integer"),
		"trust", jsMapOf(jsType("integer")),
		"okf_conformant", jsType("boolean"), "okf_nonconformant", jsStrings(),
		"stray", jsType("integer"), "malformed", jsType("integer"),
	))},
	"get": {required: []string{"id"}, narrows: []string{"id"}, output: func(fields []string) *omap.Map {
		// One id answers with the record, several with a list of them.
		s := jsObject("id", jsType("string"), "type", jsType("string"), "slug", jsType("string"),
			"path", jsType("string"), "frontmatter", jsFrontmatter(fields), "body", jsType("string"),
			"locator", jsType("string"), "edges", jsEdges(), "revision", jsType("string"), "trust", jsTier())
		s.Set("type", []any{"object", "array"})
		s.Set("items", jsRef("#"))
		return s
	}},
	"review": {
		describe: "List the review lenses that apply to entities and the state of each.",
		narrows:  []string{"path"},
		writes:   []string{"record", "by", "dry-run"},
		output: fixedShape(jsObject(
			"entities", jsList(jsNode("path", jsType("string"), "rev", jsType("string"),
				"lenses", jsList(jsLens("q", jsType("string"), "state", jsType("string"))))),
			"skipped", jsStrings(),
		)),
	},
	"query": {
		describe: "List entities by type, field, tag, edge, edge count or review tier.",
		narrows:  []string{"limit", "type", "fields"},
		writes:   []string{"save-as", "replace"},
		output:   fixedShape(jsQueryRows()),
	},
	"run": {output: fixedShape(jsQueryRows())},
	"search": {describe: "Search titles, bodies and fields for words, best match first.", narrows: []string{"limit", "type"}, output: fixedShape(jsRowsOrReceipt(
		jsNode(append(jsFlags(),
			"score", jsType("number"), "fused", jsType("number"), "groups", jsType("integer"),
			"match", jsType("number"), "title_match", jsType("number"),
			"snippet", jsType("string"), "section", jsStrings(), "path", jsType("string"),
			"locator", jsType("string"),
			"edges", jsObject("out", jsMapOf(jsType("integer")), "in", jsMapOf(jsType("integer"))),
			"trust", jsTier())...),
		jsObject("text", jsType("string"), "also", jsStrings(), "match", jsStrings(),
			"plain", jsType("boolean"), "type", jsType("string", "null"), "limit", jsType("integer")),
	))},
	"retrieve": {describe: "Gather the entities around a topic in one call: search hits and what they link to. Takes either text or id.", narrows: []string{"max_bytes", "limit"}, output: func(fields []string) *omap.Map {
		return jsObject(
			"count", jsType("integer"),
			"entities", jsList(jsNode(append(jsFlags(),
				"reason", jsObject("kind", jsType("string"), "depth", jsType("integer"),
					"score", jsType("number"), "snippet", jsType("string"), "predicate", jsType("string"),
					"direction", jsType("string"), "from", jsType("string")),
				"path", jsType("string"), "frontmatter", jsFrontmatter(fields), "body", jsType("string"),
				"locator", jsType("string"), "edges", jsEdges(), "revision", jsType("string"), "trust", jsTier())...)),
			"omitted", jsObject("limit", jsType("integer"), "max_entities", jsType("integer"),
				"max_bytes", jsType("integer"), "ids", jsStrings(),
				"truncated", jsType("boolean"), "insufficient", jsType("boolean")),
		)
	}},
	"neighbors": {narrows: []string{"predicate", "depth"}, output: fixedShape(jsList(jsNode("predicate", jsType("string"),
		"direction", jsType("string"), "derived", jsType("boolean"), "depth", jsType("integer"), "trust", jsTier())))},
	"impact": {
		describe: "Follow one relation from an entity, at any depth. That is depends_on unless predicate names another, and reverse follows it backwards, to what depends on the entity. khub_neighbors lists every relation.",
		output:   fixedShape(jsList(jsNode("depth", jsType("integer")))),
	},
	"history": {
		describe: "List the records an entity replaced, newest first.",
		narrows:  []string{"limit"},
		output:   fixedShape(jsList(jsNode("superseded_by", jsType("string", "null")))),
	},
	"validate": {narrows: []string{"target"}, output: fixedShape(jsObject(
		"count", jsType("integer"),
		"errors", jsList(jsNode("field", jsType("string"), "reason", jsType("string"))),
		"gaps", jsList(jsNode("field", jsType("string"), "reason", jsType("string"))),
		"body", jsNullable(jsObject("words", jsType("integer"),
			"sections", jsList(jsObject("heading", jsType("string"), "words", jsType("integer"))))),
		"lenses", jsList(jsLens()),
	))},
	"check": {widens: []string{"mentions"}, output: fixedShape(jsCheck())},
	"stale": {narrows: []string{"days"}, output: fixedShape(jsList(jsNode("effective_date", jsType("string", "null"),
		"age", jsType("integer", "null"), "source", jsType("string"), "reason", jsType("string"))))},
	"recent": {narrows: []string{"limit", "days"}, output: fixedShape(jsList(jsNode("title", jsType("string"), "draft", jsType("boolean"),
		"effective_date", jsType("string"), "age", jsType("integer"), "source", jsType("string"))))},
	"layout": {output: fixedShape(jsList(jsObject("type", jsType("string"), "layout", jsType("string"),
		"format", jsType("string"), "path", jsType("string"))))},
	"schema": {output: fixedShape(jsWithDefs(jsObject(
		"provenance", jsType("object"),
		"types", jsList(jsTypeView()),
		"unevaluated", jsList(jsObject("concept", jsType("string", "null"),
			"relationship", jsType("string", "null"), "rule", jsType("string"), "reason", jsType("string"))),
	), jsRenames...))},
	"schema types": {output: fixedShape(jsStrings())},
	"schema show":  {output: fixedShape(jsWithDefs(jsTypeView(), jsRenames...))},
	"schema edges": {output: fixedShape(jsList(jsRelation("from", jsStrings())))},
	"schema base": {output: fixedShape(jsWithDefs(jsObject(
		"fields", jsList(jsRef("#/$defs/field")), "relations", jsList(jsRelation()))))},
	"schema diff": {output: fixedShape(jsObject(
		"pending", jsType("boolean"),
		"changes", jsList(jsObject("op", jsType("string"), "path", jsType("string"),
			"from", omap.New(), "to", omap.New(), "rating", jsType("string"), "entities", jsType("integer"),
			"unreadable", jsStrings())),
		"against", jsObject("ref", jsType("string"), "commit", jsType("string")),
	))},
}

// jsCheck is the check report: `passed`, then a list per kind of finding.
func jsCheck() *omap.Map {
	reason := jsNode("reason", jsType("string"))
	waiver := []any{"finding", jsType("string"), "reason", jsType("string")}
	return jsObject(
		"passed", jsType("boolean"),
		"incomplete", jsList(jsNode("missing_fields", jsStrings(), "missing_relations", jsStrings())),
		"orphans", jsStrings(),
		"dangling", jsList(jsNode("predicate", jsType("string"), "target", jsType("string"))),
		"strays", jsStrings(), "stray_templates", jsStrings(), "missing_templates", jsStrings(),
		"template_invalid", jsList(reason), "body_shape", jsList(reason),
		"misplaced", jsList(jsObject("path", jsType("string"), "type", jsType("string"), "expected", jsType("string"))),
		"malformed", jsStrings(),
		"cycles", jsList(jsStrings()),
		"suppressed_dangling", jsType("integer"),
		"missing_singletons", jsStrings(), "draft_singletons", jsStrings(), "draft_required_singletons", jsStrings(),
		"alias_conflicts", jsList(jsObject("alias", jsType("string"), "claimants", jsStrings())),
		"expired", jsStrings(),
		"below_tier", jsList(jsNode("trust", jsTier())),
		"lenses", jsList(jsNode("lens", jsType("string"), "state", jsType("string"))),
		"flag_shadowed", jsList(jsObject("id", jsType("string"), "type", jsType("string"),
			"field", jsType("string"), "flag", jsType("string"), "commands", jsStrings())),
		"stale_waivers", jsList(jsNode(append(waiver, "cause", jsType("string"))...)),
		"strict", jsType("boolean"),
		"thin", jsList(reason),
		"superseded_verifications", jsList(jsNode("event", jsType("integer"), "by", jsType("string"),
			"rev", jsType("string", "null"), "reason", jsType("string"))),
		"retention", jsList(jsNode("date", jsType("string"), "age_days", jsType("integer"))),
		"shared_names", jsList(jsObject("type", jsType("string"), "name", jsType("string"), "entities", jsStrings())),
		"waived", jsList(jsNode(append(waiver, "record", omap.New())...)),
		"undeclared_keys", jsList(jsObject("type", jsType("string"), "key", jsType("string"),
			"entities", jsType("integer"), "ids", jsStrings())),
		"unknown_types", jsList(jsObject("type", jsType("string"), "files", jsType("integer"), "paths", jsStrings())),
		"mentions", jsList(jsNode("target", jsType("string"), "text", jsType("string"), "predicates", jsStrings())),
	)
}

// jsQueryRows is what query and run print.
func jsQueryRows() *omap.Map {
	return jsRowsOrReceipt(
		jsNode(append(jsFlags(), "revision", jsType("string"), "trust", jsTier())...), // revision under receipt
		jsObject("type", jsType("string", "null"), "fields", jsMapOf(jsType("string")),
			"tag", jsType("string", "null"), "has", jsType("string", "null"), "missing", jsType("string", "null"),
			"under", jsType("string", "null"), "via", jsType("string", "null"),
			"count", jsStrings(), "in_count", jsStrings(), "out_count", jsStrings(),
			"orphan", jsType("boolean"), "stale", jsType("boolean"), "draft", jsType("boolean"),
			"active", jsType("boolean"), "trust", jsType("string", "null"), "limit", jsType("integer", "null")),
	)
}

// jsRowsOrReceipt is a list of rows, or with `receipt` an object around it.
func jsRowsOrReceipt(row, applied *omap.Map) *omap.Map {
	s := jsObject(
		"receipt", jsObject("query", applied, "matched", jsType("integer"),
			"returned", jsType("integer"), "truncated", jsType("boolean")),
		"results", jsList(jsRef("#/items")),
	)
	s.Set("type", []any{"array", "object"})
	s.Set("items", row)
	return s
}

// jsTypeView is one entity type as the schema commands print it.
func jsTypeView() *omap.Map {
	return jsObject(
		"name", jsType("string"), "layout", jsType("string"), "format", jsType("string"),
		"path", jsType("string", "null"), "paths", jsStrings(),
		"id_ordinal", jsType("boolean"), "path_refs", jsType("boolean"),
		"id_prefix", omap.New(), "id_date", jsType("boolean"), "id_shape", jsType("string", "null"),
		"required", jsType("boolean"), "orphan", jsType("boolean"),
		"retention", jsObject("days", jsType("integer"), "no_outbound", jsType("boolean")),
		"when", jsType("string", "null"),
		"fields", jsList(jsRef("#/$defs/field")),
		"relations", jsList(jsRelation(jsRenames[:2]...)),
	)
}

func jsRelation(extra ...any) *omap.Map {
	return jsObject(append([]any{
		"predicate", jsType("string"), "to", jsStrings(), "kind", jsType("string"),
		"many", jsType("boolean"), "required", jsType("boolean"), "inverse", jsType("string", "null"),
		"acyclic", jsType("boolean"), "derived", jsType("boolean"),
	}, extra...)...)
}

// jsRenames are the keys of a field that declares former names or values. Only a
// workspace's own type can.
var jsRenames = []any{"renamed_from", jsStrings(), "renamed_values", jsMapOf(jsType("string"))}

// jsWithDefs adds the field declaration, which nests in itself.
func jsWithDefs(s *omap.Map, extra ...any) *omap.Map {
	field := jsRef("#/$defs/field")
	defs := omap.New()
	defs.Set("field", jsObject(append([]any{"name", jsType("string"), "type", jsType("string"),
		"required", jsType("boolean"), "enum", jsNullable(jsList(omap.New())),
		"pattern", jsType("string", "null"), "default", omap.New(),
		"fields", jsList(field), "items", field}, extra...)...))
	s.Set("$defs", defs)
	return s
}

func jsLens(extra ...any) *omap.Map {
	return jsObject(append([]any{"code", jsType("string"), "name", jsType("string"),
		"section", jsType("string", "null"), "instruction", jsType("string")}, extra...)...)
}

func jsEdges() *omap.Map {
	return jsList(jsObject("predicate", jsType("string"), "target", jsType("string"), "derived", jsType("boolean")))
}

func jsTier() *omap.Map {
	s := omap.New()
	s.Set("enum", strList(trust.Tiers))
	return s
}

// jsFrontmatter names the fields a record may hold and leaves their values
// open: khub returns a value the schema refuses, for validate to report.
func jsFrontmatter(fields []string) *omap.Map {
	s := jsType("object")
	if len(fields) > 0 {
		properties := omap.New()
		for _, name := range fields {
			properties.Set(name, omap.New())
		}
		s.Set("properties", properties)
	}
	return s
}

// jsNode is a record that starts with an entity's id, type and slug.
func jsNode(rest ...any) *omap.Map {
	return jsObject(append([]any{
		"id", jsType("string"), "type", jsType("string"), "slug", jsType("string")}, rest...)...)
}

func jsFlags() []any {
	return []any{"title", jsType("string"), "draft", jsType("boolean"),
		"orphan", jsType("boolean"), "stale", jsType("boolean")}
}

// jsObject builds an object schema from name, schema pairs.
func jsObject(pairs ...any) *omap.Map {
	properties := omap.New()
	for i := 0; i < len(pairs); i += 2 {
		properties.Set(pairs[i].(string), pairs[i+1])
	}
	s := jsType("object")
	s.Set("properties", properties)
	return s
}

func jsType(names ...string) *omap.Map {
	s := omap.New()
	if len(names) == 1 {
		s.Set("type", names[0])
	} else {
		s.Set("type", strList(names))
	}
	return s
}

func jsNullable(s *omap.Map) *omap.Map {
	s.Set("type", []any{s.Value("type"), "null"})
	return s
}

func jsList(item *omap.Map) *omap.Map {
	s := jsType("array")
	s.Set("items", item)
	return s
}

func jsStrings() *omap.Map { return jsList(jsType("string")) }

func jsMapOf(value *omap.Map) *omap.Map {
	s := jsType("object")
	s.Set("additionalProperties", value)
	return s
}

func jsRef(target string) *omap.Map {
	s := omap.New()
	s.Set("$ref", target)
	return s
}

func fixedShape(s *omap.Map) func([]string) *omap.Map {
	return func([]string) *omap.Map { return s }
}
