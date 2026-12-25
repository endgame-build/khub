package schema

// ossie_read.go reads an Apache Ossie ontology document into the declarations
// the khub vocabulary walk produces. Everything after validateSchemaFile is
// shared between the two authored forms.
//
// khub reads a profile of Ossie. An entity type is a khub type. A relationship
// with one further role is an attribute when a value type plays the role and a
// relation when an entity type does. Three rule forms are evaluated, which are
// presence, IN and REGEXP_LIKE. Every other construct stays in the file and is
// listed in ResolvedSchema.Unevaluated.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
)

// Unevaluated is one construct of an Ossie document that khub keeps as written
// and does not act on.
type Unevaluated struct {
	Concept      string // "" for a document-level rule
	Relationship string // "" for a concept-level construct
	Rule         string // the expression, or the key or relationship name
	Reason       string
}

const (
	reasonRuleForm    = "khub evaluates presence, IN and REGEXP_LIKE rules"
	reasonRulePlace   = "khub evaluates a rule declared on a concept"
	reasonDerivation  = "khub does not derive values"
	reasonSupertype   = "khub types do not inherit from each other"
	reasonFirstParent = "khub reads a value type's first supertype"
	reasonIdentity    = "khub identifies an entity by its id"
	reasonArity       = "khub reads a relationship between two concepts"
	reasonOnValue     = "khub reads relationships on entity types"
	reasonUnread      = "the rule names a relationship khub does not read"
)

// The keys of `annotations.khub`, which carries what Ossie has no word for.
const (
	khubVersion   = "version"   // document: a preset's own version
	khubWhen      = "when"      // concept: the capture cue
	khubOptional  = "optional"  // concept: base attributes made optional
	khubAttribute = "attribute" // relationship: an attribute's declaration
	khubDefault   = "default"   // relationship: an attribute's default
	khubTo        = "to"        // relationship: the types an Any role accepts
	khubInverse   = "inverse"   // relationship
	khubAcyclic   = "acyclic"   // relationship

	khubRenamedFrom   = keyRenamedFrom   // relationship: its former names
	khubRenamedValues = keyRenamedValues // value type: the former values of its enum
)

var (
	ossieRootKeys       = []string{"version", "name", "description", "ai_context", "requires", "ontology", "ontology_mappings", "annotations", "prefixes"}
	ossieConceptKeys    = []string{"concept", "type", "description", "extends", "derived_by", "identify_by", "requires", "relationships", "annotations", "iri"}
	ossieRelationKeys   = []string{"name", "description", "roles", "multiplicity", "derived_by", "requires", "verbalizes", "annotations", "iri"}
	ossieRoleKeys       = []string{"concept", "name", "annotations"}
	ossieConceptKinds   = []string{"EntityType", "ValueType"}
	ossieMultiplicities = []string{"ManyToOne", "OneToOne"}
)

// valueFacets is what a value type gives an attribute.
type valueFacets struct {
	scalar    string
	enum      []string
	pattern   *string
	renamed   []ValueRename
	parents   []string
	loc       []string
	resolving bool
	resolved  bool
}

// ossieRel is a relationship's shape, read before khub decides what it is.
type ossieRel struct {
	name        string
	loc         []string
	singleValue bool
	roles       []string
	khub        *omap.Map
	requires    []string
	derivedBy   []string
}

func (rel *ossieRel) khubLoc() []string { return at(rel.loc, "annotations", "khub") }

func (rel *ossieRel) khubHas(key string) bool {
	if rel.khub == nil {
		return false
	}
	_, ok := rel.khub.Get(key)
	return ok
}

type ossieReader struct {
	c           *vocabCollector
	base        *BaseBlock
	entities    map[string]bool
	values      map[string]*valueFacets
	unevaluated []Unevaluated
}

// buildOssieDecls walks one Ossie ontology document. Shape errors go to the
// collector, as the khub vocabulary walk reports them. A concept declared
// twice is the one refusal with its own code.
func buildOssieDecls(doc *omap.Map, base *BaseBlock, c *vocabCollector) (*Ordered[*TypeDecl], []Unevaluated, *errs.Located) {
	r := &ossieReader{c: c, base: base.orEmpty(), entities: map[string]bool{}, values: map[string]*valueFacets{}}
	out := NewOrdered[*TypeDecl]()

	r.root(doc)
	items, _ := doc.Get("ontology")
	list, _ := items.([]any)

	// Every concept is named before any is read, so a relationship may point at
	// a concept declared further down.
	concepts := make([]*omap.Map, len(list))
	names := make([]string, len(list))
	for i, it := range list {
		m, ok := it.(*omap.Map)
		if !ok {
			c.add("model_type", []string{"ontology", strconv.Itoa(i)}, msgModel("OntologyComponent"))
			continue
		}
		name, ok := r.requiredName(m, "concept", []string{"ontology", strconv.Itoa(i)})
		if !ok {
			continue
		}
		loc := []string{"ontology", name}
		if name == ossie.Any || ossie.BuiltinValue[name] != "" || r.entities[name] || r.values[name] != nil {
			return nil, nil, errs.DuplicateType(name)
		}
		kind := ""
		if kv, has := m.Get("type"); has {
			kind = takeLiteral(kv, ossieConceptKinds, at(loc, "type"), c)
		} else {
			c.add("missing", at(loc, "type"), msgMissing)
		}
		switch kind {
		case "EntityType":
			r.entities[name] = true
		case "ValueType":
			r.values[name] = &valueFacets{loc: loc}
		default:
			continue
		}
		concepts[i], names[i] = m, name
	}

	for i, m := range concepts {
		if m != nil && r.values[names[i]] != nil {
			r.valueConcept(names[i], m)
		}
	}
	for i, m := range concepts {
		if m != nil && r.values[names[i]] != nil {
			r.resolveValue(names[i])
		}
	}
	for i, m := range concepts {
		if m != nil && r.entities[names[i]] {
			out.Set(names[i], r.entityConcept(names[i], m))
		}
	}
	return out, r.unevaluated, nil
}

func (r *ossieReader) note(concept, relationship, rule, reason string) {
	r.unevaluated = append(r.unevaluated, Unevaluated{Concept: concept, Relationship: relationship, Rule: rule, Reason: reason})
}

func (r *ossieReader) noteAll(concept, relationship string, rules []string, reason string) {
	for _, rule := range rules {
		r.note(concept, relationship, rule, reason)
	}
}

func (r *ossieReader) root(doc *omap.Map) {
	r.requiredName(doc, "name", nil)
	takeStrOrNil(doc, "description", nil, r.c)
	r.noteAll("", "", r.strings(doc, "requires", nil), reasonRulePlace)
	if km := r.khubAnnotations(doc, nil, khubVersion); km != nil {
		takeStrOrNil(km, khubVersion, []string{"annotations", "khub"}, r.c)
	}
	r.extras(doc, nil, ossieRootKeys)
}

// valueConcept reads a value type's own facets. Its supertypes are folded in
// by resolveValue once every value type has been read.
func (r *ossieReader) valueConcept(name string, m *omap.Map) {
	f := r.values[name]
	takeStrOrNil(m, "description", f.loc, r.c)
	f.parents = r.strings(m, "extends", f.loc)
	for i, rule := range r.strings(m, "requires", f.loc) {
		switch cl := ossie.Classify(rule); {
		case cl.Kind == ossie.InList && cl.Subject.Is(name) && f.enum == nil:
			f.enum = cl.Values
		case cl.Kind == ossie.RegexpLike && cl.Subject.Is(name) && f.pattern == nil:
			f.pattern = &cl.Pattern
			if err := (&ResolvedAttribute{Pattern: f.pattern}).CompilePattern(); err != nil {
				r.c.add("value_error", at(f.loc, "requires", strconv.Itoa(i)),
					fmt.Sprintf("Value error, invalid pattern: %s", err))
			}
		default:
			r.note(name, "", rule, reasonRuleForm)
		}
	}
	r.noteAll(name, "", r.strings(m, "derived_by", f.loc), reasonDerivation)
	for _, rel := range r.relationships(name, m, f.loc) {
		r.note(name, rel.name, rel.name, reasonOnValue)
	}
	if km := r.khubAnnotations(m, f.loc, khubRenamedValues); km != nil {
		f.renamed = takeRenamedValues(km, at(f.loc, "annotations", "khub"), r.c)
	}
	r.extras(m, f.loc, ossieConceptKeys)
}

// resolveValue gives a value type its scalar type, and the enum and pattern it
// does not declare itself, from its first supertype. The former values of an
// enum come with it, each unless the type maps that value itself.
func (r *ossieReader) resolveValue(name string) *valueFacets {
	if scalar := ossie.BuiltinValue[name]; scalar != "" {
		return &valueFacets{scalar: scalar, resolved: true}
	}
	f := r.values[name]
	if f == nil || f.resolved || f.resolving {
		return f
	}
	f.resolving = true
	for i, parent := range f.parents {
		p := r.resolveValue(parent)
		if p == nil {
			r.c.add("value_error", at(f.loc, "extends", strconv.Itoa(i)),
				fmt.Sprintf("Value error, '%s' is no value type", parent))
			continue
		}
		if f.scalar != "" {
			r.note(name, "", "extends", reasonFirstParent)
			break
		}
		f.scalar = p.scalar
		if f.enum == nil {
			f.enum = p.enum
			for _, was := range p.renamed {
				if !slices.ContainsFunc(f.renamed, func(own ValueRename) bool { return own.Old == was.Old }) {
					f.renamed = append(f.renamed, was)
				}
			}
		}
		if f.pattern == nil {
			f.pattern = p.pattern
		}
	}
	f.resolving, f.resolved = false, true
	if f.scalar == "" {
		r.c.add("value_error", at(f.loc, "extends"),
			"Value error, a value type extends a built-in value type such as String")
	}
	return f
}

func (r *ossieReader) entityConcept(name string, m *omap.Map) *TypeDecl {
	loc := []string{"ontology", name}
	td := &TypeDecl{Format: "md", Attributes: NewOrdered[*AttrDecl](), Relations: NewOrdered[*RelationDecl]()}
	takeStrOrNil(m, "description", loc, r.c)

	parents := r.strings(m, "extends", loc)
	inherits := len(parents) > 0 && !slices.Equal(parents, []string{ossie.Any})
	if inherits {
		r.note(name, "", "extends", reasonSupertype)
	}
	r.noteAll(name, "", r.strings(m, "derived_by", loc), reasonDerivation)
	if len(r.strings(m, "identify_by", loc)) > 0 {
		r.note(name, "", "identify_by", reasonIdentity)
	}

	// unread holds the relationships khub models as neither a field nor an edge.
	var unread []string
	for _, rel := range r.relationships(name, m, loc) {
		if !r.classify(name, td, rel) {
			unread = append(unread, rel.name)
		}
		r.noteAll(name, rel.name, rel.derivedBy, reasonDerivation)
		r.noteAll(name, rel.name, rel.requires, reasonRulePlace)
	}

	for i, rule := range r.strings(m, "requires", loc) {
		cl := ossie.Classify(rule)
		if cl.Kind != ossie.Presence || !cl.Subject.Is(name) {
			r.note(name, "", rule, reasonRuleForm)
			continue
		}
		rloc := at(loc, "requires", strconv.Itoa(i))
		switch {
		case r.require(td, cl.Member, true):
		case namesAny(r.base.Relations.Keys(), cl.Member):
			r.c.add("value_error", rloc, fmt.Sprintf(
				"Value error, '%s' is a base relation; redeclare it on %s to require it", cl.Member.Text, name))
		case inherits || namesAny(unread, cl.Member):
			r.note(name, "", rule, reasonUnread)
		default:
			r.c.add("value_error", rloc, fmt.Sprintf(
				"Value error, '%s' names no relationship of %s", cl.Member.Text, name))
		}
	}

	if km := r.khubAnnotations(m, loc, khubWhen, khubOptional); km != nil {
		kloc := at(loc, "annotations", "khub")
		td.When = takeStrOrNil(km, khubWhen, kloc, r.c)
		for i, n := range r.strings(km, khubOptional, kloc) {
			if !r.require(td, ossie.Name{Text: n, Quoted: true}, false) {
				r.c.add("value_error", at(kloc, khubOptional, strconv.Itoa(i)),
					fmt.Sprintf("Value error, '%s' names no attribute of %s", n, name))
			}
		}
	}
	r.extras(m, loc, ossieConceptKeys)
	return td
}

func namesAny(list []string, n ossie.Name) bool {
	return slices.ContainsFunc(list, n.Is)
}

// require sets `required` on the attribute or relation a rule names. A base
// attribute the type does not redeclare gets an override that carries only
// that facet. A relation is optional unless a rule requires it, so it takes
// no `required: false`.
func (r *ossieReader) require(td *TypeDecl, member ossie.Name, required bool) bool {
	for _, an := range td.Attributes.Keys() {
		if member.Is(an) {
			ad, _ := td.Attributes.Get(an)
			ad.Required = &required
			return true
		}
	}
	for _, rn := range td.Relations.Keys() {
		if member.Is(rn) {
			if !required {
				return false
			}
			rd, _ := td.Relations.Get(rn)
			rd.Required = true
			return true
		}
	}
	for _, an := range r.base.Attributes.Keys() {
		if member.Is(an) {
			td.Attributes.Set(an, &AttrDecl{Required: &required})
			return true
		}
	}
	return false
}

// relationships reads the shape of every relationship a concept declares, in
// order, and refuses a name declared twice.
func (r *ossieReader) relationships(concept string, m *omap.Map, loc []string) []*ossieRel {
	rv, has := m.Get("relationships")
	if !has || rv == nil {
		return nil
	}
	list, ok := rv.([]any)
	if !ok {
		r.c.add("list_type", at(loc, "relationships"), msgList)
		return nil
	}
	var out []*ossieRel
	seen := map[string]bool{}
	for i, it := range list {
		iloc := at(loc, "relationships", strconv.Itoa(i))
		rm, ok := it.(*omap.Map)
		if !ok {
			r.c.add("model_type", iloc, msgModel("Relationship"))
			continue
		}
		name, ok := r.requiredName(rm, "name", iloc)
		if !ok {
			continue
		}
		rel := &ossieRel{name: name, loc: at(loc, "relationships", name)}
		if seen[name] {
			r.c.add("value_error", rel.loc, fmt.Sprintf("Value error, relationship '%s' is declared twice on %s", name, concept))
			continue
		}
		seen[name] = true

		takeStrOrNil(rm, "description", rel.loc, r.c)
		if _, has := rm.Get("verbalizes"); has {
			r.strings(rm, "verbalizes", rel.loc)
		} else {
			r.c.add("missing", at(rel.loc, "verbalizes"), msgMissing)
		}
		if mv, has := rm.Get("multiplicity"); has && mv != nil {
			rel.singleValue = takeLiteral(mv, ossieMultiplicities, at(rel.loc, "multiplicity"), r.c) != ""
		}
		rel.roles = r.roles(rm, rel.loc)
		rel.khub = r.khubAnnotations(rm, rel.loc, khubAttribute, khubDefault, khubTo, khubInverse, khubAcyclic, khubRenamedFrom)
		r.extras(rm, rel.loc, ossieRelationKeys)
		rel.derivedBy = r.strings(rm, "derived_by", rel.loc)
		rel.requires = r.strings(rm, "requires", rel.loc)
		out = append(out, rel)
	}
	return out
}

// classify adds the attribute or the relation a relationship declares to td.
// It reports false for a relationship khub models as neither.
func (r *ossieReader) classify(concept string, td *TypeDecl, rel *ossieRel) bool {
	kloc := rel.khubLoc()
	var ad *AttrDecl
	switch {
	case rel.khubHas(khubAttribute):
		av, _ := rel.khub.Get(khubAttribute)
		if ad = buildAttrDecl(av, at(kloc, khubAttribute), r.c); ad == nil {
			return true
		}
	case len(rel.roles) != 1:
		r.note(concept, rel.name, rel.name, reasonArity)
		return false
	default:
		if f := r.resolveValue(rel.roles[0]); f != nil {
			ad = attrOfValue(rel.roles[0], f, rel.singleValue)
		}
	}

	if ad != nil {
		for _, key := range []string{khubTo, khubInverse, khubAcyclic} {
			if rel.khubHas(key) {
				r.c.add("value_error", at(kloc, key),
					fmt.Sprintf("Value error, '%s' applies only to a relationship to an entity type", key))
			}
		}
		if r.base.Relations.Has(rel.name) {
			r.c.add("value_error", rel.loc, fmt.Sprintf(
				"Value error, '%s' is a base relation, and %s declares it as an attribute; rename one", rel.name, concept))
		}
		if rel.khubHas(khubDefault) {
			ad.Default, _ = rel.khub.Get(khubDefault)
		}
		if rel.khubHas(khubRenamedFrom) {
			if rel.khubHas(khubAttribute) {
				r.c.add("value_error", at(kloc, khubRenamedFrom), "Value error, 'renamed_from' goes inside 'attribute', beside the rest of the declaration")
			}
			ad.RenamedFrom = takeRenamedFrom(rel.khub, kloc, r.c)
		}
		td.Attributes.Set(rel.name, ad)
		return true
	}

	if rel.khubHas(khubDefault) {
		r.c.add("value_error", at(kloc, khubDefault), "Value error, 'default' applies only to a relationship to a value type")
	}
	if r.base.Attributes.Has(rel.name) {
		r.c.add("value_error", rel.loc, fmt.Sprintf(
			"Value error, '%s' is a base attribute, and %s declares it as a relation; rename one", rel.name, concept))
	}
	rd := &RelationDecl{To: ToDecl{One: rel.roles[0]}, Many: !rel.singleValue}
	switch {
	case rel.roles[0] != ossie.Any:
		if rel.khubHas(khubTo) {
			r.c.add("value_error", at(kloc, khubTo), "Value error, 'to' lists the types an Any role accepts, and this role names one concept")
		}
	case rel.khubHas(khubTo):
		tv, _ := rel.khub.Get(khubTo)
		rd.To = ToDecl{List: takeStrList(tv, at(kloc, khubTo), r.c), IsList: true}
	default:
		rd.To = ToDecl{One: "any"}
	}
	if rel.khub != nil {
		rd.Inverse = takeStrOrNil(rel.khub, khubInverse, kloc, r.c)
		rd.Acyclic = takeBool(rel.khub, khubAcyclic, kloc, r.c)
		rd.RenamedFrom = takeRenamedFrom(rel.khub, kloc, r.c)
	}
	td.Relations.Set(rel.name, rd)
	return true
}

// attrOfValue builds the attribute a value type gives. Without a multiplicity
// the relationship holds many values, which is a list. A list of plain strings
// declares no items, as `type: list` does.
func attrOfValue(concept string, f *valueFacets, singleValue bool) *AttrDecl {
	scalar := f.scalar
	ad := &AttrDecl{Type: &scalar, Enum: f.enum, Pattern: f.pattern, RenamedValues: f.renamed}
	if singleValue {
		return ad
	}
	list := "list"
	if concept == ossie.String {
		return &AttrDecl{Type: &list}
	}
	return &AttrDecl{Type: &list, Items: ad}
}

// roles returns the concept each further role names.
func (r *ossieReader) roles(m *omap.Map, loc []string) []string {
	rv, has := m.Get("roles")
	if !has || rv == nil {
		return nil
	}
	list, ok := rv.([]any)
	if !ok {
		r.c.add("list_type", at(loc, "roles"), msgList)
		return nil
	}
	out := make([]string, 0, len(list))
	for i, it := range list {
		rloc := at(loc, "roles", strconv.Itoa(i))
		rm, ok := it.(*omap.Map)
		if !ok {
			r.c.add("model_type", rloc, msgModel("Role"))
			continue
		}
		if concept, ok := r.requiredName(rm, "concept", rloc); ok {
			out = append(out, concept)
		}
		takeStrOrNil(rm, "name", rloc, r.c)
		r.khubAnnotations(rm, rloc)
		r.extras(rm, rloc, ossieRoleKeys)
	}
	return out
}

// requiredName reads a key that must hold a non-empty string.
func (r *ossieReader) requiredName(m *omap.Map, key string, loc []string) (string, bool) {
	v, has := m.Get(key)
	if !has {
		r.c.add("missing", at(loc, key), msgMissing)
		return "", false
	}
	s, ok := v.(string)
	if !ok {
		r.c.add("string_type", at(loc, key), msgString)
		return "", false
	}
	if strings.TrimSpace(s) == "" {
		r.c.add("string_too_short", at(loc, key), msgTooShort)
		return "", false
	}
	return s, true
}

// strings reads an optional list of strings.
func (r *ossieReader) strings(m *omap.Map, key string, loc []string) []string {
	v, has := m.Get(key)
	if !has || v == nil {
		return nil
	}
	return takeStrList(v, at(loc, key), r.c)
}

// khubAnnotations returns the `khub` entry of the open annotations object and
// refuses a key in it that is not one of known. Every other annotation key
// belongs to another tool and is left alone.
func (r *ossieReader) khubAnnotations(m *omap.Map, loc []string, known ...string) *omap.Map {
	v, has := m.Get("annotations")
	if !has || v == nil {
		return nil
	}
	am, ok := v.(*omap.Map)
	if !ok {
		r.c.add("dict_type", at(loc, "annotations"), msgDict)
		return nil
	}
	kv, has := am.Get("khub")
	if !has || kv == nil {
		return nil
	}
	km, ok := kv.(*omap.Map)
	if !ok {
		r.c.add("dict_type", at(loc, "annotations", "khub"), msgDict)
		return nil
	}
	addExtras(km, at(loc, "annotations", "khub"), r.c, known...)
	return km
}

// extras reports a key the Ossie specification does not define at this level.
func (r *ossieReader) extras(m *omap.Map, loc []string, known []string) {
	before := len(r.c.list)
	addExtras(m, loc, r.c, known...)
	for i := before; i < len(r.c.list); i++ {
		r.c.list[i].ossie = true
	}
}

// IsOssieOntology reports an authored document whose `ontology` is a list of
// concepts.
func IsOssieOntology(doc *omap.Map) bool {
	ontology, _ := doc.Get("ontology")
	_, isList := ontology.([]any)
	return isList
}

// InKhubVocabulary reports an authored document that declares types under
// `ontology.entities`, khub's own vocabulary.
func InKhubVocabulary(doc *omap.Map) bool {
	ontology, _ := doc.Get("ontology")
	om, isMap := ontology.(*omap.Map)
	if !isMap {
		return false
	}
	entities, _ := om.Get("entities")
	return entities != nil && !pyFalsy(entities)
}

// DeclaredTypes returns the type names an authored ontology document declares,
// in order, whichever form it is written in. It reads leniently, so a document
// that does not resolve still answers the names it carries.
func DeclaredTypes(doc *omap.Map) []string {
	names := []string{}
	switch ontology, _ := doc.Get("ontology"); o := ontology.(type) {
	case *omap.Map:
		if entities, _ := o.Get("entities"); entities != nil {
			if em, ok := entities.(*omap.Map); ok {
				names = append(names, em.Keys()...)
			}
		}
	case []any:
		for _, item := range o {
			m, ok := item.(*omap.Map)
			if !ok {
				continue
			}
			kind, _ := m.Get("type")
			name, _ := m.Get("concept")
			if s, isStr := name.(string); isStr && kind == "EntityType" {
				names = append(names, s)
			}
		}
	}
	return names
}
