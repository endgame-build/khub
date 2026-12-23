package schema

// Ports src/khub/core/model.py — the resolved-schema in-memory model (post
// base-merge, WPK-000-1). The single contract every surface reads: attributes
// (scalars/enums) and relations (typed/union/any edges), plus khub storage
// config (layout/path/format). Populated by Resolve; consumed by
// introspection, validation, and the graph/query layers.
//
// Pointer fields (*string) carry Python's None; nil slices carry an absent
// enum/target list. All *Ordered fields iterate in declaration order.

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/values"
)

// Relation kinds (model.ResolvedRelation.kind literals).
const (
	KindTyped = "typed"
	KindUnion = "union"
	KindAny   = "any"
)

// Layouts (schema_model.TypeDecl.layout / model.StorageConfig.layout literals).
const (
	LayoutFile       = "file"
	LayoutFolder     = "folder"
	LayoutCollection = "collection"
	LayoutSingleton  = "singleton"
)

// StorageConfig is khub-only storage metadata — never enters LinkML validation.
//
// Collection layout: one file holds every entity of the type as a row; Path
// names that file (default "{type}.{fmt}") instead of a directory.
type StorageConfig struct {
	Layout string
	Path   *string // nil = not declared; the first template on a templated type
	Fmt    string  // effective format (post storage-matrix derivation)
	// Rows is the Ossie model list a `format: ossie` collection reads; "" else.
	Rows string
	// Templates is set on a templated `file` type: every path its entities
	// may live at, in declared order. nil on every plain layout.
	Templates []*PathTemplate
}

// IsOrphan is khub's orphan rule, stated once. A node no edge reaches or leaves
// is an orphan unless its type declares `orphan: true` — edge-less is that
// type's normal condition, and a health count that can never reach zero is not
// a health count.
//
// The receiver must be a type the schema declares — every caller reaches it via
// Types.Get on a node's own type, which the scan produced from that same
// schema, so a nil receiver here means the index and the schema disagree and a
// panic is the correct report.
//
// It takes the two booleans rather than a graph because its callers derive them
// differently and cannot share that part: query and viz read degrees off a
// built graph, while project counts them during the same traversal it uses to
// find broken references, which no Graph can report. What must not diverge is
// the rule — in particular the exemption — so only the rule lives here.
func (t *ResolvedType) IsOrphan(hasOut, hasIn bool) bool {
	return !hasOut && !hasIn && !t.Orphan
}

// ResolvedAttribute is an attribute on a resolved type (base merged,
// overrides applied). Fields declares an object's keys and Items a list's
// element; each is nil unless declared. An element carries its list's Name, so
// a message about it names the field the user wrote.
type ResolvedAttribute struct {
	patternOnce        sync.Once
	patternRE          *regexp.Regexp
	patternErr         error
	Name               string
	BaseType           string // "text" when undeclared
	Required           bool
	Pattern            *string
	Enum               []string // nil = no enum
	Default            any      // nil = no default (Python None)
	OverriddenFromBase bool
	Fields             *Ordered[*ResolvedAttribute]
	Items              *ResolvedAttribute
}

// HoldsObjects reports whether the attribute's value is a mapping or a list of
// mappings — a shape no single command-line string can express.
func (a *ResolvedAttribute) HoldsObjects() bool {
	return a.BaseType == "object" || (a.BaseType == "list" && a.Items != nil && a.Items.BaseType == "object")
}

// Typed reads v as the attribute's type: a `bool` attribute's `yes`, `on` or
// `off` is the boolean validate takes it for, though YAML 1.2 loads it as
// text. A list is read item by item, and every other value is itself.
func (a *ResolvedAttribute) Typed(v any) any {
	if list, isList := v.([]any); isList && a.Items != nil {
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = a.Items.Typed(item)
		}
		return out
	}
	if s, isText := v.(string); isText && a.BaseType == "bool" && values.IsBool(s) {
		return values.AsBool(s)
	}
	return v
}

// Supersedes is the base block's supersession predicate, stored on the
// replacement. SupersededBy is OKF's field for the same edge (§5.4), written
// on the replaced concept: khub derives it at read time and reads it on import.
const (
	Supersedes   = "supersedes"
	SupersededBy = "superseded_by"
)

// ResolvedRelation is a typed / union / any edge. The predicate is the
// authored field name.
type ResolvedRelation struct {
	Predicate string
	Targets   []string
	Kind      string // KindTyped | KindUnion | KindAny
	Many      bool
	Required  bool
	Inverse   *string
	// ByPath: a value that names no entity by id may name a workspace file by
	// its path (the owning type's policy `path_refs`). See index.ResolveTarget.
	ByPath bool
	// Cycle-checked by `check`. A hierarchy predicate (depends_on, supersedes)
	// is acyclic by contract; a plain association (related, affects) is not.
	Acyclic bool
	// Declared: the type declares this relation itself, rather than inheriting
	// it from the base block. A type may redeclare a base predicate (build-hub's
	// adr narrows `supersedes` to adr), and that relation is its own.
	Declared bool
}

// PrefixMember is one (enum value, prefix) pair of a by-value IDPrefix.
type PrefixMember struct {
	Value  string
	Prefix string
}

// IDPrefix is a type's prefixed-id policy: a literal prefix, or one per enum
// member. See TypeDecl.IDPrefix. By/Members are empty for the literal form.
type IDPrefix struct {
	Literal *string
	By      *string
	Members []PrefixMember
}

// Resolve returns the prefix for one entity's attributes; ok is false when its
// `by` value is absent or maps to no member (Python returns None).
func (p *IDPrefix) Resolve(attributes *omap.Map) (string, bool) {
	if p.Literal != nil {
		return *p.Literal, true
	}
	by := ""
	if p.By != nil {
		by = *p.By
	}
	value, _ := attributes.Get(by)
	s, ok := value.(string)
	if !ok {
		return "", false
	}
	for _, m := range p.Members {
		if m.Value == s {
			return m.Prefix, true
		}
	}
	return "", false
}

// All returns every prefix this policy can mint, deduplicated, first
// occurrence first (Python dict.fromkeys order).
func (p *IDPrefix) All() []string {
	if p.Literal != nil {
		return []string{*p.Literal}
	}
	seen := map[string]bool{}
	var out []string
	for _, m := range p.Members {
		if !seen[m.Prefix] {
			seen[m.Prefix] = true
			out = append(out, m.Prefix)
		}
	}
	return out
}

// ResolvedType is one resolved entity type: base merged in, overrides applied,
// predicates resolved.
type ResolvedType struct {
	Name       string
	Storage    StorageConfig
	Attributes *Ordered[*ResolvedAttribute]
	Relations  *Ordered[*ResolvedRelation]
	// Singleton-only (see TypeDecl.Required): a missing required singleton is
	// a `check` finding.
	Required bool
	// See TypeDecl.Orphan: this type's instances are exempt from the orphan sweep.
	Orphan bool
	// See TypeDecl.Retention: the end-of-life rule `check` reports against;
	// nil when the type declares none.
	Retention *RetentionDecl
	// See TypeDecl.IDPrefix: `add` mints `<prefix>-<slug>` when this is set.
	IDPrefix *IDPrefix
	// See TypeDecl.IDDate: the minted id carries its mint date,
	// `<prefix>-<YYYY-MM-DD>-<slug>`.
	IDDate bool
	// See TypeDecl.IDOrdinal: a `NNN-` ordinal opening the slug is accepted.
	IDOrdinal bool
	// See TypeDecl.Template / TemplateOff: the declared template stem and the
	// explicit opt-out. Read through TemplateName.
	Template    *string
	TemplateOff bool
	// See TypeDecl.When: the moment to capture this type, in domain language.
	When *string
	// See TypeDecl.Waivers: per-entity check-finding waivers, authored order.
	Waivers []Waiver
	// See TypeDecl.Locked / LockedRelations: what `khub upgrade` refuses to
	// drop unless unlocked.
	Locked          bool
	LockedRelations []string
}

// WaivableFindings is the `check` buckets a policy `waive` entry may name, in
// the order `check` emits them. Each is a finding about one entity, so a
// waiver names it by slug under the entity's own type. Path-addressed and
// multi-entity findings (strays, misplaced, cycles, alias conflicts, the
// template and singleton buckets) have no single owner to waive them on.
var WaivableFindings = []string{"incomplete", "orphans", "dangling", "body_shape", "thin"}

// Waiver is one policy `waive` entry: the `check` finding Finding on the
// entity Slug (of the type that declares it) is accepted, for Reason. A waived
// finding is still reported — under `waived`, with the reason — and stops
// counting against `passed`; a waiver no finding matches is reported as stale
// and fails the gate, so a waiver cannot outlive what it was written for.
type Waiver struct {
	Slug    string
	Finding string
	Reason  string
}

// Templated reports whether the type stores its entities by path template.
func (t *ResolvedType) Templated() bool { return len(t.Storage.Templates) > 0 }

// PathField reads a scalar path placeholder from frontmatter. Relation values
// place their slug when qualified as type/slug.
func (t *ResolvedType) PathField(meta *omap.Map, name string) (string, bool) {
	v, has := meta.Get(name)
	if !has || v == nil {
		return "", false
	}
	if _, isList := v.([]any); isList {
		return "", false
	}
	s := values.Str(v)
	if _, isRel := t.Relations.Get(name); isRel {
		if _, after, qualified := strings.Cut(s, "/"); qualified {
			s = after
		}
	}
	return s, s != ""
}

// MatchTemplate is the first of the type's templates rel matches, with its
// captures.
func (t *ResolvedType) MatchTemplate(rel string) (*PathTemplate, map[string]string, bool) {
	rel = filepath.ToSlash(filepath.Clean(rel))
	for _, tp := range t.Storage.Templates {
		if caps, ok := tp.Match(rel); ok {
			return tp, caps, true
		}
	}
	return nil, nil, false
}

// StorageRoots are the directories (or, for a singleton or collection, the
// file) the type keeps entities under: each template's literal prefix, else
// the one storage path.
func (t *ResolvedType) StorageRoots() []string {
	if !t.Templated() {
		return []string{t.StorageRelpath()}
	}
	var out []string
	for _, tp := range t.Storage.Templates {
		if p := tp.Prefix(); !containsName(out, p) {
			out = append(out, p)
		}
	}
	return out
}

// StorageShape renders where the type's entities live, for a message: the
// templates joined, else the storage path.
func (t *ResolvedType) StorageShape() string {
	if !t.Templated() {
		return t.StorageRelpath()
	}
	parts := make([]string, len(t.Storage.Templates))
	for i, tp := range t.Storage.Templates {
		parts[i] = tp.String()
	}
	return strings.Join(parts, ", ")
}

// shapes are templates describing every path the type claims, for overlap.
func (t *ResolvedType) shapes() []*PathTemplate {
	if t.Templated() {
		return t.Storage.Templates
	}
	base := t.StorageRelpath()
	switch t.Storage.Layout {
	case LayoutCollection, LayoutSingleton:
		return []*PathTemplate{literalTemplate(base)}
	case LayoutFolder:
		tp := literalTemplate(base)
		tp.segs = append(tp.segs, tseg{name: SlugField}, tseg{lit: "_index." + t.Storage.Fmt})
		return []*PathTemplate{tp}
	}
	tp := literalTemplate(base)
	tp.segs = append(tp.segs, tseg{name: SlugField, ext: "." + t.Storage.Fmt})
	return []*PathTemplate{tp}
}

// TemplateName is the template file stem this type reads
// (.khub/templates/<stem>.yaml), "" when the type is explicitly untemplated.
// Undeclared falls back to the type's own name — the standing convention, so
// a schema declaring nothing behaves exactly as before the key existed.
func (t *ResolvedType) TemplateName() string {
	if t.TemplateOff {
		return ""
	}
	if t.Template != nil {
		return *t.Template
	}
	return t.Name
}

// ReadsTemplate reports whether this type consults a body template at all.
// Body templates exist only where a body does: per-item and singleton md.
// The resolver already rejects a DECLARED `template:` on any other type
// (the storage matrix), so this is what constrains the undeclared case —
// without it every type claims its conventional stem, and a template file
// sitting beside a collection type reads as claimed while no verb consults
// it. `add`, `validate` and `check` all gate on this one predicate.
func (t *ResolvedType) ReadsTemplate() bool {
	return t.Storage.Fmt == "md" && t.Storage.Layout != LayoutCollection
}

// ClaimedTemplate is the template stem this type keeps from being stray, or ""
// for a type that reads none. A type that opted out still claims the file named
// after it, which is where an author parks the text.
func (t *ResolvedType) ClaimedTemplate() string {
	switch {
	case !t.ReadsTemplate():
		return ""
	case t.TemplateOff:
		return t.Name
	}
	return t.TemplateName()
}

// IDShape renders the id pattern this type declares — `fr|cst|br-slug`,
// `ad-YYYY-MM-DD-slug`, `slug` — once, for every message that shows it. The
// `bad_id` finding and `schema show` both name it, and a reader fixing a slug
// against one while reading the other must not be told two things. A
// singleton mints nothing and renders "".
func (t *ResolvedType) IDShape() string {
	if t.Storage.Layout == LayoutSingleton {
		return ""
	}
	var parts []string
	if t.IDPrefix != nil {
		parts = append(parts, strings.Join(t.IDPrefix.All(), "|"))
	}
	if t.IDDate {
		parts = append(parts, "YYYY-MM-DD")
	}
	if t.IDOrdinal {
		parts = append(parts, "[NNN]")
	}
	parts = append(parts, "slug")
	return strings.Join(parts, "-")
}

// Declares reports whether the type declares name as an attribute or a
// relation.
func (t *ResolvedType) Declares(name string) bool {
	return t.Attributes.Has(name) || t.Relations.Has(name)
}

// FieldNames lists the type's declared field names — attributes, then
// relations, each in declaration order. A template's lens `when` clauses are
// validated against this set (template.LoadTemplate's fields parameter).
func (t *ResolvedType) FieldNames() []string {
	return slices.Concat(t.Attributes.Keys(), t.Relations.Keys())
}

// CollectionRelpath is the one workspace-relative path of a collection type's
// inventory file. The single source of the default-path rule (path else
// "{name}.{fmt}") — scan, write, integrity, and gitlog all address the file
// through here.
func (t *ResolvedType) CollectionRelpath() string {
	if t.Storage.Path != nil && *t.Storage.Path != "" {
		return *t.Storage.Path
	}
	return fmt.Sprintf("%s.%s", t.Name, t.Storage.Fmt)
}

// RowLocator is a collection row's address, which every surface prints:
// `path#slug`, or `path#list/slug` for an item of an Ossie model, whose names
// are unique only per list; "" for a type stored one entity per file.
func (t *ResolvedType) RowLocator(slug string) string {
	if t.Storage.Layout != LayoutCollection {
		return ""
	}
	return t.CollectionRelpath() + "#" + t.rowKey(slug)
}

// RowConceptRelpath is where a collection row's concept lands in an exported
// bundle: the collection file's path without its extension, then the row.
func (t *ResolvedType) RowConceptRelpath(slug string) string {
	rel := t.CollectionRelpath()
	return strings.TrimSuffix(rel, path.Ext(rel)) + "/" + t.rowKey(slug) + ".md"
}

func (t *ResolvedType) rowKey(slug string) string {
	if t.Storage.Rows != "" {
		return t.Storage.Rows + "/" + slug
	}
	return slug
}

// Inherited reports whether the type's relation of that name is the base
// block's, not one the type declares itself (ResolvedRelation.Declared).
func (s *ResolvedSchema) Inherited(typeName, predicate string) bool {
	rtype, ok := s.Types.Get(typeName)
	if !ok {
		return false
	}
	rel, ok := rtype.Relations.Get(predicate)
	return ok && !rel.Declared
}

// ResolvedSchema is all declared types, base merged in — ready for compile.
//
// BaseAttributes/BaseRelations are the resolved base block, retained so the
// compiler can emit them once on an abstract base and emit only each type's
// delta.
type ResolvedSchema struct {
	Types          *Ordered[*ResolvedType]
	BaseAttributes *Ordered[*ResolvedAttribute]
	BaseRelations  *Ordered[*ResolvedRelation]
	// Ignore is the workspace's `.khub/ignore`; nil ignores nothing.
	Ignore *IgnoreList
	// Unevaluated lists the constructs of an Ossie ontology document that khub
	// keeps as written and does not act on.
	Unevaluated []Unevaluated
	// KhubVocabulary reports that the types were declared in khub's own
	// vocabulary (`ontology.entities`) and not in an Ossie document.
	KhubVocabulary bool
	// ossie reports an Ossie document, whose locations errors name.
	ossie bool
}

// StorageRelpath is the effective path, shared by scanning and ownership checks.
// A templated type answers its first template's literal prefix.
func (t *ResolvedType) StorageRelpath() string {
	if t.Templated() {
		return t.Storage.Templates[0].Prefix()
	}
	if t.Storage.Path != nil && *t.Storage.Path != "" {
		return *t.Storage.Path
	}
	if t.Storage.Layout == LayoutCollection || t.Storage.Layout == LayoutSingleton {
		return t.Name + "." + t.Storage.Fmt
	}
	return t.Name
}

// ReservedEntityName reports whether a file name is OKF navigation, never an
// entity at any depth: index.md and log.md.
func ReservedEntityName(name string) bool { return name == "index.md" || name == "log.md" }

// AcceptsEntityPath describes exactly the paths ScanType reads, including depth.
// A templated type claims a matching file only when the file's `type` names
// it, which this path-only test cannot see.
func (t *ResolvedType) AcceptsEntityPath(rel string) bool {
	rel = filepath.ToSlash(filepath.Clean(rel))
	if t.Templated() {
		_, _, ok := t.MatchTemplate(rel)
		return ok && !ReservedEntityName(path.Base(rel))
	}
	base := t.StorageRelpath()
	if t.Storage.Layout == LayoutCollection || t.Storage.Layout == LayoutSingleton {
		return rel == base
	}
	sub, ok := strings.CutPrefix(rel, base+"/")
	if !ok {
		return false
	}
	parts := strings.Split(sub, "/")
	suffix := "." + t.Storage.Fmt
	if t.Storage.Layout == LayoutFolder {
		return len(parts) == 2 && parts[1] == "_index"+suffix
	}
	return len(parts) == 1 && sub != "_index"+suffix && !ReservedEntityName(sub) && strings.HasSuffix(sub, suffix)
}

// MatchPattern is the shared write/integrity full-match gate. Cache belongs to
// the resolved schema, so serving edited schemas never retains stale patterns.
//
// RE2 matches in linear time, so an author-supplied pattern needs no timeout.
// Resolve compiles every pattern and refuses a bad one, so a compile error here
// means an attribute bypassed Resolve.
func (a *ResolvedAttribute) MatchPattern(value string) bool {
	if a.Pattern == nil {
		return true
	}
	if err := a.CompilePattern(); err != nil {
		panic(fmt.Sprintf("pattern for %s was not validated at resolve: %v", a.Name, err))
	}
	return a.patternRE.MatchString(value)
}

// CompilePattern compiles the attribute's pattern once, anchored at both ends;
// Resolve calls it to refuse a bad pattern before any verb runs.
func (a *ResolvedAttribute) CompilePattern() error {
	a.patternOnce.Do(func() {
		if a.Pattern == nil {
			return
		}
		a.patternRE, a.patternErr = regexp.Compile(`\A(?:` + *a.Pattern + `)\z`)
	})
	return a.patternErr
}
