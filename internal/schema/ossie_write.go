package schema

// ossie_write.go translates a khub-vocabulary ontology into the Apache Ossie
// document that buildOssieDecls reads back as the same declarations. What
// Ossie can say is written in Ossie. What only khub knows goes under
// `annotations.khub`.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
)

// OssieOntology returns the Ossie ontology document, named name, that declares
// the types of doc, a document in khub's vocabulary. baseDoc is the embedded
// base, which decides how an override of a base attribute is written. The
// top-level `version` of doc is a preset's own, and it is carried under
// `annotations.khub`.
//
// An Ossie document holds the ontology alone, so a doc that also carries a
// policy or storage block is refused, and so is one already in Ossie. A
// document that declares no type, a type named like a built-in Ossie concept,
// or an empty name has no Ossie form and is refused too.
func OssieOntology(baseDoc, doc *omap.Map, name string) (*omap.Map, error) {
	layers, err := mergeLayers([]schemaDoc{{name: name, m: doc}})
	if err != nil {
		return nil, err
	}
	if layers.ossie != nil {
		return nil, errs.New("invalid_schema", "Invalid schema at ontology: the document is an Ossie ontology already")
	}
	for _, block := range []struct {
		key string
		m   *omap.Map
	}{{"policy", layers.policy}, {"storage", layers.storage}} {
		if block.m.Len() > 0 {
			return nil, errs.New("invalid_schema", fmt.Sprintf(
				"Invalid schema at %s: an Ossie ontology document holds no %s block; move it to %s.yaml",
				block.key, block.key, block.key))
		}
	}
	sf, err := walkLayers(baseDoc, layers)
	if err != nil {
		return nil, err
	}
	w := &ossieWriter{base: sf.Base.orEmpty(), types: sf.Entities, taken: map[string]bool{}, byDef: map[string]string{}}
	out, err := w.document(name)
	if err != nil {
		return nil, err
	}
	if v, ok := doc.Get("version"); ok && v != nil {
		khub := omap.New()
		khub.Set(khubVersion, fmt.Sprint(v))
		annotate(out, khub)
	}
	return out, nil
}

type ossieWriter struct {
	base  *BaseBlock
	types *Ordered[*TypeDecl]
	// values holds the value types the attributes needed, in first-use order.
	values []any
	// taken holds every concept name in use, lowercased. Ossie reads a regular
	// identifier without regard to case.
	taken map[string]bool
	// byDef maps a value type's definition to its name, so one definition is
	// written once.
	byDef map[string]string
	// shared marks the attribute names whose enum and pattern are the same on
	// every type, which lets their value type carry the attribute's own name.
	shared map[string]bool
	// exact marks the type names another type name matches but for case.
	exact map[string]bool
}

func (w *ossieWriter) document(name string) (*omap.Map, error) {
	if w.types.Len() == 0 {
		return nil, errs.New("invalid_schema",
			"Invalid schema at ontology.entities: no type is declared, and an Ossie ontology declares at least one concept")
	}
	w.exact = caseTwins(w.types.Keys())
	for concept := range ossie.BuiltinValue {
		w.taken[strings.ToLower(concept)] = true
	}
	w.taken[strings.ToLower(ossie.Any)] = true
	for _, tn := range w.types.Keys() {
		td, _ := w.types.Get(tn)
		if tn == ossie.Any || ossie.BuiltinValue[tn] != "" {
			return nil, errs.New("invalid_schema", fmt.Sprintf(
				"Invalid schema at ontology.entities.%s: '%s' is a built-in Ossie concept; rename the type", tn, tn))
		}
		for _, n := range slices.Concat([]string{tn}, td.Attributes.Keys(), td.Relations.Keys()) {
			if strings.TrimSpace(n) == "" {
				return nil, errs.New("invalid_schema", fmt.Sprintf(
					"Invalid schema at ontology.entities.%s: an Ossie concept or relationship needs a name, and one here is empty", tn))
			}
		}
		// A type spelled like a built-in but for case is quoted in every rule,
		// so no reader takes it for the built-in.
		if ossie.Builtin(tn) {
			w.exact[tn] = true
		}
		w.taken[strings.ToLower(tn)] = true
	}
	w.shared = w.sharedValueNames()

	entities := make([]any, 0, w.types.Len())
	for _, tn := range w.types.Keys() {
		td, _ := w.types.Get(tn)
		entities = append(entities, w.entity(tn, td))
	}
	doc := omap.New()
	doc.Set("version", ossie.Version)
	doc.Set("name", name)
	doc.Set("ontology", append(w.values, entities...))
	return doc, nil
}

func (w *ossieWriter) entity(tn string, td *TypeDecl) *omap.Map {
	exactMember := caseTwins(slices.Concat(td.Attributes.Keys(), td.Relations.Keys()))
	presence := func(member string) string {
		return ossie.Ident(tn, w.exact[tn]) + "." + ossie.Ident(member, exactMember[member])
	}
	var requires, optional, relationships []any

	for _, an := range td.Attributes.Keys() {
		ad, _ := td.Attributes.Get(an)
		relationships = append(relationships, w.attribute(tn, an, ad))
		switch {
		case ad.Required == nil:
		case *ad.Required:
			requires = append(requires, presence(an))
		case w.base.Attributes.Has(an):
			optional = append(optional, an)
		}
	}
	for _, rn := range td.Relations.Keys() {
		rd, _ := td.Relations.Get(rn)
		relationships = append(relationships, w.relation(tn, rn, rd))
		if rd.Required {
			requires = append(requires, presence(rn))
		}
	}

	c := omap.New()
	c.Set("concept", tn)
	c.Set("type", "EntityType")
	if len(requires) > 0 {
		c.Set("requires", requires)
	}
	if len(relationships) > 0 {
		c.Set("relationships", relationships)
	}
	khub := omap.New()
	if td.When != nil {
		khub.Set(khubWhen, *td.When)
	}
	if len(optional) > 0 {
		khub.Set(khubOptional, optional)
	}
	annotate(c, khub)
	return c
}

// attribute writes an attribute as a relationship to a value type. An object,
// and a list with declared items, has no Ossie form, so its declaration goes
// in khub's annotation in the grammar it was written in.
func (w *ossieWriter) attribute(tn, an string, ad *AttrDecl) *omap.Map {
	kind := w.effectiveType(an, ad)
	rel := omap.New()
	rel.Set("name", an)
	khub := omap.New()
	concept := ossie.Any

	builtin, scalar := w.scalar(an, ad)
	switch {
	case scalar:
		concept = builtin
		if needsValueType(ad) {
			concept = w.valueType(tn, an, builtin, ad)
		}
		rel.Set("roles", roleOf(concept))
		rel.Set("multiplicity", "ManyToOne")
	case kind == "list" && ad.Fields == nil && ad.Items == nil && !needsValueType(ad) && !w.baseHasShape(an):
		concept = ossie.String
		rel.Set("roles", roleOf(concept))
	default:
		rel.Set("roles", roleOf(concept))
		if kind != "list" {
			rel.Set("multiplicity", "ManyToOne")
		}
		decl := attrDeclMap(ad, true)
		decl.Set("type", kind)
		khub.Set(khubAttribute, moveFirst(decl, "type"))
	}
	if _, whole := khub.Get(khubAttribute); !whole {
		setRenames(khub, ad.RenamedFrom, nil)
	}
	rel.Set("verbalizes", []any{sentence(tn, "has "+words(an), concept)})
	if ad.Default != nil {
		khub.Set(khubDefault, ad.Default)
	}
	annotate(rel, khub)
	return rel
}

// scalar reports the built-in value concept of an attribute that holds one
// plain value, and false for a list or an object.
func (w *ossieWriter) scalar(an string, ad *AttrDecl) (string, bool) {
	builtin := ossie.ValueConcept[w.effectiveType(an, ad)]
	return builtin, builtin != "" && ad.Fields == nil && ad.Items == nil
}

// needsValueType reports an enum, its former values or a pattern, which a named
// value type carries.
func needsValueType(ad *AttrDecl) bool {
	return len(ad.Enum) > 0 || ad.Pattern != nil || len(ad.RenamedValues) > 0
}

// baseHasShape reports a base attribute that declares fields or items. An
// override of one is written as the list or object it is.
func (w *ossieWriter) baseHasShape(an string) bool {
	b, ok := w.base.Attributes.Get(an)
	return ok && (b.Fields != nil || b.Items != nil)
}

// effectiveType is the type an attribute resolves to. An override that states
// none keeps the base attribute's.
func (w *ossieWriter) effectiveType(an string, ad *AttrDecl) string {
	if ad.Type != nil {
		return *ad.Type
	}
	if b, ok := w.base.Attributes.Get(an); ok && b.Type != nil {
		return *b.Type
	}
	return "text"
}

func (w *ossieWriter) relation(tn, rn string, rd *RelationDecl) *omap.Map {
	rel := omap.New()
	rel.Set("name", rn)
	khub := omap.New()
	concept := rd.To.One
	switch {
	case rd.To.IsList:
		concept = ossie.Any
		targets := make([]any, len(rd.To.List))
		for i, t := range rd.To.List {
			targets[i] = t
		}
		khub.Set(khubTo, targets)
	case rd.To.One == "any":
		concept = ossie.Any
	}
	// A type related to itself plays both roles, so Ossie needs the second
	// one named.
	role, object := roleOf(concept), concept
	if concept == tn {
		role[0].(*omap.Map).Set("name", rn)
		object = rn
	}
	rel.Set("roles", role)
	if !rd.Many {
		rel.Set("multiplicity", "ManyToOne")
	}
	sentences := []any{sentence(tn, words(rn), object)}
	if rd.Inverse != nil {
		// Ossie takes each sentence once, and a relation that is its own
		// inverse on its own type reads the same both ways.
		if back := sentence(object, words(*rd.Inverse), tn); back != sentences[0] {
			sentences = append(sentences, back)
		}
		khub.Set(khubInverse, *rd.Inverse)
	}
	rel.Set("verbalizes", sentences)
	if rd.Acyclic {
		khub.Set(khubAcyclic, true)
	}
	setRenames(khub, rd.RenamedFrom, nil)
	annotate(rel, khub)
	return rel
}

// valueType returns the name of the value type that carries an attribute's
// enum and pattern, declaring it on first use.
func (w *ossieWriter) valueType(tn, an, builtin string, ad *AttrDecl) string {
	def := valueDef(builtin, ad)
	if name, ok := w.byDef[def]; ok {
		return name
	}
	// The attribute's own name where every type agrees on the definition and
	// no concept holds it, else the type's name before it.
	name := pascal(tn) + pascal(an)
	if short := pascal(an); w.shared[an] && short != "" && !w.taken[strings.ToLower(short)] {
		name = short
	}
	if name == "" {
		name = "Value"
	}
	for stem, n := name, 2; w.taken[strings.ToLower(name)]; n++ {
		name = fmt.Sprintf("%s%d", stem, n)
	}
	w.taken[strings.ToLower(name)] = true
	w.byDef[def] = name

	c := omap.New()
	c.Set("concept", name)
	c.Set("type", "ValueType")
	c.Set("extends", []any{builtin})
	var requires []any
	if len(ad.Enum) > 0 {
		members := make([]string, len(ad.Enum))
		for i, m := range ad.Enum {
			members[i] = ossie.Str(m)
		}
		requires = append(requires, ossie.Ident(name, false)+" IN ("+strings.Join(members, ", ")+")")
	}
	if ad.Pattern != nil {
		requires = append(requires, "REGEXP_LIKE("+ossie.Ident(name, false)+", "+ossie.Str(*ad.Pattern)+")")
	}
	if len(requires) > 0 {
		c.Set("requires", requires)
	}
	khub := omap.New()
	setRenames(khub, nil, ad.RenamedValues)
	annotate(c, khub)
	w.values = append(w.values, c)
	return name
}

// valueDef is the identity of a value type, made of its built-in, its enum,
// the former values of that enum and its pattern. Each part is quoted, so no
// two definitions share a key.
func valueDef(builtin string, ad *AttrDecl) string {
	var b strings.Builder
	b.WriteString(builtin)
	for _, member := range ad.Enum {
		b.WriteString(" e" + strconv.Quote(member))
	}
	for _, r := range ad.RenamedValues {
		b.WriteString(" r" + strconv.Quote(r.Old) + strconv.Quote(r.New))
	}
	if ad.Pattern != nil {
		b.WriteString(" p" + strconv.Quote(*ad.Pattern))
	}
	return b.String()
}

// sharedValueNames finds the attribute names that need one value type across
// the whole ontology.
func (w *ossieWriter) sharedValueNames() map[string]bool {
	defs := map[string]map[string]bool{}
	for _, tn := range w.types.Keys() {
		td, _ := w.types.Get(tn)
		for _, an := range td.Attributes.Keys() {
			ad, _ := td.Attributes.Get(an)
			builtin, scalar := w.scalar(an, ad)
			if !scalar || !needsValueType(ad) {
				continue
			}
			if defs[an] == nil {
				defs[an] = map[string]bool{}
			}
			defs[an][valueDef(builtin, ad)] = true
		}
	}
	shared := map[string]bool{}
	for an, set := range defs {
		shared[an] = len(set) == 1
	}
	return shared
}

// attrDeclMap writes an attribute declaration back in khub's grammar. The top
// declaration leaves out `required` and `default`, which Ossie and the
// relationship's own annotation carry.
func attrDeclMap(ad *AttrDecl, top bool) *omap.Map {
	m := omap.New()
	if ad.Type != nil {
		m.Set("type", *ad.Type)
	}
	if !top {
		if ad.Required != nil {
			m.Set("required", *ad.Required)
		}
		if ad.Default != nil {
			m.Set("default", ad.Default)
		}
	}
	if len(ad.Enum) > 0 {
		members := make([]any, len(ad.Enum))
		for i, e := range ad.Enum {
			members[i] = e
		}
		m.Set("enum", members)
	}
	if ad.Pattern != nil {
		m.Set("pattern", *ad.Pattern)
	}
	if ad.Fields != nil {
		fields := omap.New()
		for _, k := range ad.Fields.Keys() {
			f, _ := ad.Fields.Get(k)
			fields.Set(k, attrDeclMap(f, false))
		}
		m.Set("fields", fields)
	}
	if ad.Items != nil {
		m.Set("items", attrDeclMap(ad.Items, false))
	}
	setRenames(m, ad.RenamedFrom, ad.RenamedValues)
	return m
}

// moveFirst returns m with key first.
func moveFirst(m *omap.Map, key string) *omap.Map {
	out := omap.New()
	v, _ := m.Get(key)
	out.Set(key, v)
	for _, k := range m.Keys() {
		if k != key {
			kv, _ := m.Get(k)
			out.Set(k, kv)
		}
	}
	return out
}

// annotate sets `annotations.khub` on m when khub has anything to say.
func annotate(m, khub *omap.Map) {
	if khub.Len() == 0 {
		return
	}
	a := omap.New()
	a.Set("khub", khub)
	m.Set("annotations", a)
}

func roleOf(concept string) []any {
	role := omap.New()
	role.Set("concept", concept)
	return []any{role}
}

// sentence is the default reading of a relationship, which Ossie requires.
func sentence(subject, verb, object string) string {
	return "{" + subject + "} " + verb + " {" + object + "}"
}

func words(name string) string {
	return strings.NewReplacer("_", " ", "-", " ").Replace(name)
}

// pascal joins the letter and digit runs of name, each capitalized.
func pascal(name string) string {
	var b strings.Builder
	upper := true
	for _, r := range name {
		alnum := r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
		if !alnum {
			upper = true
			continue
		}
		if upper {
			r = unicode.ToUpper(r)
			upper = false
		}
		b.WriteRune(r)
	}
	if s := b.String(); s != "" && unicode.IsDigit(rune(s[0])) {
		return "V" + s
	}
	return b.String()
}

// caseTwins returns the names that another name in the list matches but for
// case. An expression must quote them.
func caseTwins(list []string) map[string]bool {
	count := map[string]int{}
	for _, n := range list {
		count[strings.ToLower(n)]++
	}
	out := map[string]bool{}
	for _, n := range list {
		out[n] = count[strings.ToLower(n)] > 1
	}
	return out
}
