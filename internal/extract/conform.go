package extract

// Conform: the extractor's envelope against the resolved schema and the live
// workspace, without a write. Per entity it answers exactly what `add` then
// `validate` would — the same field validator (integrity.FieldFindings), the
// same relation resolution (entity.ResolveWriteValue: exact slug, then alias,
// never a guess), the same body-shape finding — and, split from those the way
// `check` splits them from validate, which required fields the record would
// leave empty. A gap never fails the gate: capture is never blocked, and an
// incomplete record lands as active-but-incomplete, or as a draft.

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/integrity"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
	"github.com/endgame-build/khub/internal/values"
	"github.com/endgame-build/khub/internal/workspace"
)

// Unresolved is one relation target the workspace holds no entity for, with
// the refusal `add` would raise for it.
type Unresolved struct {
	Predicate string
	Value     string
	Reason    string
}

// EntityReport is the verdict on one envelope entry. OK is false when Errors
// or Unresolved is non-empty — the two things the write path refuses. Gaps
// are the required fields and relations the record would leave empty, and
// Undeclared the keys of fields the type does not declare, which add stores as
// written: both reported, never gating. ID is the qualified id add would write the entry under, ""
// when it cannot be minted (then Errors says why, under field `id`).
// Confidence echoes the entry's own number, nil when it gave none.
type EntityReport struct {
	Index      int
	Type       string
	ID         string
	OK         bool
	Errors     []integrity.FieldError
	Gaps       []string
	Undeclared []string
	Unresolved []Unresolved
	Confidence any
}

// Report is the conformance report: every entity, how many conform, and the
// score — conformant over entities, to three decimals; 1 for an empty
// envelope, which has nothing to reject.
type Report struct {
	Entities   []EntityReport
	Conformant int
	Score      float64
}

// OK reports whether every entity conforms.
func (r *Report) OK() bool { return r.Conformant == len(r.Entities) }

// ScoreText renders the score the way the text report prints it.
func (r *Report) ScoreText() string { return strconv.FormatFloat(r.Score, 'f', 3, 64) }

// Conform judges env against the workspace at root. An entity naming a type
// the schema does not declare is that entity's error under field `type`, with
// the unknown_type message, and the rest are judged: the record is refused,
// not the envelope. addOptions names the options of `khub add`, spelled as on
// the command line, which only the command tree knows: a field of that name
// never reaches the entity. Nothing is written and no lock is taken.
func Conform(root string, env *Envelope, addOptions []string) (*Report, error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	prov, err := workspace.Provenance(root)
	if err != nil {
		return nil, err
	}
	idx, err := index.Build(root, resolved)
	if err != nil {
		return nil, err
	}
	idx = index.Filter(idx, index.StrayNodes(idx))

	templates := newTemplateCache(root)
	options := optionSet(addOptions)
	// A later entry may mint a slug an earlier one names bare. add takes both,
	// and the earlier edge then names two entities, which validate fails. That
	// entry no longer conforms, so an entry pointing at it does not either:
	// judge the envelope again until no more turn up.
	late := map[int][]integrity.FieldError{}
	for {
		c := &conformer{
			workspace: idx,
			added:     index.Copy(idx),
			minted:    index.Copy(idx),
			entry:     map[index.Node]int{},
			file:      map[string]int{},
			templates: templates,
			supplied:  suppliedSet(),
			options:   options,
			late:      late,
			models:    entity.NewModelPlan(root),
		}
		report := &Report{Entities: make([]EntityReport, 0, len(env.Entities))}
		metas := make([]*omap.Map, len(env.Entities))
		for i, ent := range env.Entities {
			rtype, ok := resolved.Types.Get(ent.Type)
			if !ok {
				report.Entities = append(report.Entities, undeclaredEntity(i, ent, unknownType(ent.Type, prov, resolved)))
				continue
			}
			var er EntityReport
			er, metas[i] = c.conformEntity(i, ent, rtype)
			report.Entities = append(report.Entities, er)
		}
		found := len(late)
		for i, er := range report.Entities {
			if !er.OK {
				continue
			}
			report.Conformant++
			rtype, _ := resolved.Types.Get(er.Type)
			if findings := integrity.FieldFindings(rtype, metas[i], c.added, false); len(findings) > 0 {
				late[i] = findings
			}
		}
		if len(late) == found {
			report.Score = score(report.Conformant, len(report.Entities))
			return report, nil
		}
	}
}

// undeclaredEntity is the verdict on an entry whose type the schema does not
// declare: one error under `type`, nothing else judged, no id.
func undeclaredEntity(i int, ent Extracted, refusal *errs.Located) EntityReport {
	return EntityReport{
		Index: i, Type: ent.Type,
		Errors:     []integrity.FieldError{{Type: ent.Type, Field: "type", Reason: refusal.Message}},
		Gaps:       []string{},
		Undeclared: []string{},
		Unresolved: []Unresolved{},
		Confidence: ent.Confidence,
	}
}

// score is conformant/entities rounded half up to three decimals, 1 when
// there are no entities. The JSON number and ScoreText print the same digits.
func score(conformant, total int) float64 {
	if total == 0 {
		return 1
	}
	return math.Round(1000*float64(conformant)/float64(total)) / 1000
}

// conformer judges the entries of one envelope in order, each as add would
// find the workspace once the conformant entries before it are added.
type conformer struct {
	workspace *index.Index
	added     *index.Index // workspace plus every conformant entry so far
	minted    *index.Index // workspace plus every entry with an id so far, conformant or not
	entry     map[index.Node]int
	file      map[string]int // the entry that takes each path
	templates *templateCache
	supplied  map[string]bool
	options   map[string]bool                // the options of `khub add`, as spelled
	late      map[int][]integrity.FieldError // what a later entry makes wrong with an earlier one
	models    *entity.ModelPlan              // the semantic models with every conformant entry so far
}

// conformEntity is the verdict on entry i and the record add would write.
func (c *conformer) conformEntity(i int, ent Extracted, rtype *schema.ResolvedType) (EntityReport, *omap.Map) {
	er := EntityReport{
		Index: i, Type: ent.Type,
		Errors: []integrity.FieldError{}, Gaps: []string{}, Undeclared: []string{}, Unresolved: []Unresolved{},
		Confidence: ent.Confidence,
	}
	fail := func(field, reason string) {
		er.Errors = append(er.Errors, integrity.FieldError{Type: ent.Type, Field: field, Reason: reason})
	}

	// The record as add would assemble it: the supplied head, then the
	// attributes as given, then every relation with its resolved targets.
	meta := omap.New()
	meta.Set("type", ent.Type)
	relations := omap.New()        // predicate -> []string, fields first, then relations
	spelled := map[string]string{} // field -> the key that set it
	for _, key := range ent.Fields.Keys() {
		value, _ := ent.Fields.Get(key)
		name, reason := c.optionName(rtype, key, spelled)
		switch {
		case key == "body":
			// add reads --body as the prose, never as a field.
			reason = "'body' is the entity's prose; put it in the entry's body, not in fields"
		case name == "draft" && !rtype.Declares(name):
			// The retired publish flag: add refuses it (draft_retired). An
			// ingested entry is added with --draft.
			reason = errs.DraftRetired().Message
		case slices.Contains(ingestionOwned, name):
			reason = fmt.Sprintf("'%s' is set when the entry is captured "+
				"(add it with --draft and --author naming the source); leave it out of fields", key)
		case c.supplied[name]:
			// The contract lists these as khub's own; on add `created` would
			// date the id and `generated` is stamped over, so an extractor
			// setting one is a contract fault, not a value to judge.
			reason = fmt.Sprintf("'%s' is supplied by khub on write; leave it out of fields", key)
		case reason == "" && holdsNUL(value):
			reason = nulReason
		}
		if reason != "" {
			fail(key, reason)
			continue
		}
		if _, isRel := rtype.Relations.Get(name); isRel {
			// A declared predicate among the fields is the same statement
			// `--<predicate>` makes on add: a relation.
			targets, ok := targetList(value)
			if !ok {
				fail(key, "relation value must be a string or a list of strings")
				continue
			}
			relations.Set(name, targets)
			continue
		}
		if attr, isAttr := rtype.Attributes.Get(name); isAttr {
			value, reason = carried(attr, value)
		} else {
			er.Undeclared = append(er.Undeclared, name)
			reason = undeclaredReason(key, value)
		}
		if reason != "" {
			fail(key, reason)
			continue
		}
		meta.Set(name, value)
	}
	spelled = map[string]string{}
	for _, key := range ent.Relations.Keys() {
		name, reason := c.optionName(rtype, key, spelled)
		if reason != "" {
			fail(key, reason)
			continue
		}
		raw, _ := ent.Relations.Get(key)
		relations.Set(name, append(listOf(relations, name), raw.([]string)...))
	}
	for _, predicate := range relations.Keys() {
		rel, ok := rtype.Relations.Get(predicate)
		if !ok {
			fail(predicate, errs.IllegalPredicate(predicate, ent.Type, rtype.Relations.Keys()).Message)
			continue
		}
		resolved := []string{}
		for _, target := range listOf(relations, predicate) {
			value, reason := c.resolve(rel, predicate, target)
			if reason != "" {
				er.Unresolved = append(er.Unresolved, Unresolved{predicate, target, reason})
				continue
			}
			resolved = append(resolved, value)
		}
		resolved = entity.UniqueTargets(c.added, rel, resolved)
		switch {
		case len(resolved) == 0:
			// Nothing resolved: the record would carry no edge here, which the
			// gap sweep below reports when the relation is required.
		case !rel.Many && len(resolved) == 1:
			meta.Set(predicate, resolved[0])
		default:
			meta.Set(predicate, toAnyList(resolved)) // FieldFindings reports a surplus on a single-valued relation
		}
	}

	er.Errors = append(er.Errors, integrity.FieldFindings(rtype, meta, c.added, false)...)
	er.Errors = append(er.Errors, c.late[i]...)

	// The id add would write under, with every refusal it raises before the
	// write — the one place a missing required field does block capture (a
	// type's slug source), so it is an error here, not a gap. A refusal an
	// earlier entry causes names that entry.
	slug, path, err := entity.PlanSlug(rtype, meta, c.workspace)
	node := index.Node{Type: ent.Type, Slug: slug}
	mints := false
	if err != nil {
		fail("id", reasonOf(err))
	} else {
		er.ID = node.ID()
		if j, dup := c.entry[node]; dup {
			fail("id", fmt.Sprintf("envelope entry #%d mints %s as well; name one of them differently", j, node.ID()))
		} else if owners := c.added.AliasOwners(slug); len(owners) > 0 {
			fail("id", fmt.Sprintf("%s (envelope entry #%d)",
				errs.AliasTaken(slug, owners[0].ID(), errs.Extracted).Message, c.entry[owners[0]]))
		} else if j, taken := c.file[path]; taken && path != "" {
			fail("id", fmt.Sprintf("envelope entry #%d takes %s, the file %s would be written to; "+
				"name one of them differently", j, path, node.ID()))
		} else {
			mints = true
		}
	}

	// The body against the type's template, as validate judges the written
	// file. No body means add seeds the scaffold, which passes by construction.
	if ent.Body != nil && rtype.ReadsTemplate() && rtype.TemplateName() != "" {
		stem := rtype.TemplateName()
		tpl, err := c.templates.load(stem, rtype)
		switch {
		case err != nil:
			fail("template", reasonOf(err))
		case tpl != nil && len(tpl.Sections) > 0:
			if reason, found := integrity.BodyShapeReason(tpl, stem, *ent.Body); found {
				fail("body", reason)
			}
		}
	}

	// Required-completeness, as check would report the written record: a
	// required attribute add does not supply, or a required relation, empty.
	for _, name := range rtype.Attributes.Keys() {
		attr, _ := rtype.Attributes.Get(name)
		if attr.Required && !c.supplied[name] && !values.Present(metaGet(meta, name)) {
			er.Gaps = append(er.Gaps, name)
		}
	}
	for _, predicate := range rtype.Relations.Keys() {
		rel, _ := rtype.Relations.Get(predicate)
		if rel.Required && !values.Present(metaGet(meta, predicate)) {
			er.Gaps = append(er.Gaps, predicate)
		}
	}
	er.OK = len(er.Errors) == 0 && len(er.Unresolved) == 0
	if er.OK {
		body := ""
		if ent.Body != nil {
			body = *ent.Body
		}
		// A model has rules its items meet together, such as holding a dataset.
		if err := c.models.Add(rtype, slug, meta, body); err != nil {
			fail("id", reasonOf(err))
			er.OK = false
		}
	}
	if mints {
		c.entry[node] = i
		c.file[path] = i
		c.minted.Add(node, meta, path)
		if er.OK {
			c.added.Add(node, meta, path)
		}
	}
	return er, meta
}

// resolve is the value add would store for target, or the reason it refuses
// it. A target only an entry that does not conform answers to names that
// entry, since fixing it resolves the target.
func (c *conformer) resolve(rel *schema.ResolvedRelation, predicate, target string) (value, reason string) {
	if holdsNUL(target) {
		return "", nulReason
	}
	if strings.Contains(target, ",") {
		return "", "`khub add` splits a relation value on commas; name the target by its id"
	}
	value, err := entity.ResolveWriteValue(c.added, rel, predicate, target)
	if err == nil {
		return value, ""
	}
	reason = reasonOf(err)
	if named, merr := entity.ResolveWriteValue(c.minted, rel, predicate, target); merr == nil {
		for node := range c.minted.ResolveTarget(rel, named) { // one node: two are ambiguous
			reason = fmt.Sprintf("%s; envelope entry #%d mints %s, which does not conform", reason, c.entry[node], node.ID())
		}
	}
	return "", reason
}

// templateCache loads each type's template once per conform run, keeping the
// load error so every entity of a broken type reports it.
type templateCache struct {
	root   string
	loaded map[string]*template.BodyTemplate
	failed map[string]error
}

func newTemplateCache(root string) *templateCache {
	return &templateCache{root: root, loaded: map[string]*template.BodyTemplate{}, failed: map[string]error{}}
}

func (c *templateCache) load(stem string, rtype *schema.ResolvedType) (*template.BodyTemplate, error) {
	if err, failed := c.failed[rtype.Name]; failed {
		return nil, err
	}
	if tpl, ok := c.loaded[rtype.Name]; ok {
		return tpl, nil
	}
	tpl, err := template.LoadTemplate(c.root, stem, rtype.FieldNames())
	if err != nil {
		c.failed[rtype.Name] = err
		return nil, err
	}
	c.loaded[rtype.Name] = tpl
	return tpl, nil
}

// reasonOf is the located message, else the error's text.
func reasonOf(err error) string {
	var located *errs.Located
	if errors.As(err, &located) && located.Message != "" {
		return located.Message
	}
	return err.Error()
}

// unknownType is the unknown_type refusal both verbs raise: the declared
// types, sorted, and the workspace's preset, "the" when the config records
// none — what `schema show` prints.
func unknownType(name string, prov *omap.Map, resolved *schema.ResolvedSchema) *errs.Located {
	preset := "the"
	if p, ok := prov.Get("preset"); ok {
		if s, isStr := p.(string); isStr && strings.TrimSpace(s) != "" {
			preset = s
		}
	}
	known := append([]string{}, resolved.Types.Keys()...)
	sort.Strings(known)
	return errs.UnknownType(name, preset, known)
}

// ingestionOwned names the base attributes ingestion sets on a created record
// (docs/ingestion-conflicts.md, "Fields ingestion owns"): `status`, since an
// ingested entity is a draft, and `author`, the source. The add that captures
// an entry sets them with --draft and --author.
var ingestionOwned = []string{"status", "author"}

// supplied is every field an extractor never fills: what create writes
// itself, then what ingestion sets.
func supplied() []string { return append(entity.WriteSupplied(), ingestionOwned...) }

// suppliedSet is supplied as a lookup.
func suppliedSet() map[string]bool {
	set := map[string]bool{}
	for _, name := range supplied() {
		set[name] = true
	}
	return set
}

func listOf(m *omap.Map, key string) []string {
	v, ok := m.Get(key)
	if !ok {
		return nil
	}
	return v.([]string)
}

func metaGet(meta *omap.Map, key string) any {
	v, _ := meta.Get(key)
	return v
}

func toAnyList(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}
