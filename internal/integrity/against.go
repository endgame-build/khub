package integrity

import (
	"slices"

	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/graph"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
	"github.com/endgame-build/khub/internal/workspace"
)

// The ratings of a schema change, by what it does to the entities on disk.
const (
	RateSafe  = "safe"       // no entity is affected
	RateNeeds = "needs_data" // entities stay read, and a gate newly reports them
	RateLoses = "loses_data" // entities hold data the current schema does not read
)

// RatedChange is one row of a schema diff with its rating and the number of
// entities behind it. Unreadable lists what khub cannot read where a removed or
// moved type kept its entities, by workspace-relative path.
type RatedChange struct {
	introspect.Change
	Rating     string
	Entities   int
	Unreadable []string
}

// RateChanges compares the workspace's schema with old and rates each change by
// the entities in the working tree. A finding that old already raises does not
// count, so a row says what the change itself asks for. Entities that still use
// a former name are behind the rename alone: every other row is rated as if
// `khub schema migrate` had run. `docs/cli.md` ("Schema changes since a
// commit") states the rule of each rating.
func RateChanges(root string, old *schema.ResolvedSchema) ([]RatedChange, error) {
	cur, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	changes, err := workspace.CompareSchemas(old, cur)
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	held, err := readable(root, cur)
	if err != nil {
		return nil, err
	}
	at := root
	if names, vals := migrate.Uses(cur, held); len(names)+len(vals) > 0 {
		dir, _, _, cleanup, err := workspace.Candidate(root, cur)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		if _, err := migrate.Renames(dir, cur, workspace.WriteCandidate); err != nil {
			return nil, err
		}
		at = dir
	}
	r, err := newRater(at, root, evolve.Renamed(old, cur), cur, changes)
	if err != nil {
		return nil, err
	}
	out := make([]RatedChange, 0, len(changes))
	for _, c := range changes {
		rating, n, isRename := rateRename(held, cur, c)
		if !isRename {
			rating, n = r.rate(c)
		}
		row := RatedChange{Change: c, Rating: rating, Entities: n}
		if leavesStorage(c) {
			if row.Unreadable = r.unread[c.Path[1]]; len(row.Unreadable) > 0 {
				row.Rating = RateLoses
			}
		}
		out = append(out, row)
	}
	return out, nil
}

// NeedsMigrate reports whether entities wait for `khub schema migrate` before
// this row is settled.
func (c RatedChange) NeedsMigrate() bool {
	return c.Rating == RateNeeds && (c.Op == introspect.OpRenamed || renameFacet(c.Change) != "")
}

// renameFacet is the facet of a declared rename that c changes, or "".
func renameFacet(c introspect.Change) string {
	for _, key := range c.Path[min(4, len(c.Path)):] {
		if key == "renamed_from" || key == "renamed_values" {
			return key
		}
	}
	return ""
}

// rateRename rates a row about a declared rename by the entities of held, the
// tree as it is, that still use the former name or value. A former name that
// is no longer declared loses what they hold under it.
func rateRename(held *index.Index, cur *schema.ResolvedSchema, c introspect.Change) (rating string, entities int, ok bool) {
	facet := renameFacet(c)
	if facet == "" && c.Op != introspect.OpRenamed {
		return "", 0, false
	}
	typeName, element := c.Path[1], c.Path[3]
	t, _ := cur.Types.Get(typeName)
	uses := func(names, olds []string) int {
		n := 0
		for _, node := range held.Order {
			if node.Type != typeName {
				continue
			}
			meta := held.Meta[node]
			if slices.ContainsFunc(names, func(name string) bool { _, has := meta.Get(name); return has }) || migrate.HoldsValue(t, element, meta, olds) {
				n++
			}
		}
		return n
	}
	var names, gone, olds []string
	switch {
	case facet == "renamed_values" && c.Path[len(c.Path)-1] == facet:
		olds = mapKeys(c.To)
	case facet == "renamed_values":
		olds = c.Path[len(c.Path)-1:]
	case facet == "renamed_from":
		was, is := texts(c.From), texts(c.To)
		names = without(is, was)
		gone = slices.DeleteFunc(without(was, is), func(name string) bool {
			_, renamed := t.RenamedTo(name)
			return renamed || t.Declares(name)
		})
	case c.Path[len(c.Path)-1] == "enum":
		olds = []string{values.Str(c.From)}
	default:
		names = []string{values.Str(c.From)}
	}
	if n := uses(gone, nil); n > 0 {
		return RateLoses, n, true
	}
	if n := uses(names, olds); n > 0 {
		return RateNeeds, n, true
	}
	return RateSafe, 0, true
}

func texts(list any) []string {
	var out []string
	for _, item := range values.Items(list) {
		out = append(out, values.Str(item))
	}
	return out
}

func mapKeys(v any) []string {
	if m, isMap := v.(*omap.Map); isMap {
		return m.Keys()
	}
	return nil
}

func without(names, drop []string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(drop, n) })
}

// The aspects of an entity a finding is about, beside its fields and
// relations by name.
const (
	aspectID   = "id"
	aspectBody = "body"
)

// aspect is what one finding is about. missing tells a field that is absent
// from one whose value is wrong, and cycle a relation that closes a circle.
type aspect struct {
	name           string
	missing, cycle bool
}

type findings map[index.Node]map[aspect]bool

func (f findings) add(n index.Node, a aspect) {
	if f[n] == nil {
		f[n] = map[aspect]bool{}
	}
	f[n][a] = true
}

type rater struct {
	old, cur *schema.ResolvedSchema
	was, is  *index.Index // the entities under the old rules and the current ones, at their current places
	changes  []introspect.Change
	lost     map[string]int
	unread   map[string][]string // by removed or moved type
	before   findings
	after    findings
}

// newRater reads the entities at root. live is the workspace itself, where a
// link a removed type kept its entities behind is still what it is.
func newRater(root, live string, old, cur *schema.ResolvedSchema, changes []introspect.Change) (*rater, error) {
	r := &rater{old: old, cur: cur, changes: changes, lost: map[string]int{}, unread: map[string][]string{}}
	var err error
	if r.is, err = readable(root, cur); err != nil {
		return nil, err
	}
	// The old rules are read at the current places, so a type that moved with
	// its files is judged on its content alone.
	placed := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType](), Ignore: cur.Ignore}
	moved := false
	for _, name := range old.Types.Keys() {
		ot, _ := old.Types.Get(name)
		if ct, kept := cur.Types.Get(name); kept {
			moved = moved || workspace.LocationOf(ot) != workspace.LocationOf(ct)
			at := *ot
			at.Storage = ct.Storage
			ot = &at
		}
		placed.Types.Set(name, ot)
	}
	if r.was, err = evolve.Scan(root, placed, cur); err != nil {
		return nil, err
	}
	seen := r.was
	if live != root {
		if seen, err = evolve.Scan(live, placed, cur); err != nil {
			return nil, err
		}
	}
	for _, name := range old.Types.Keys() {
		if !cur.Types.Has(name) {
			r.unread[name] = evolve.Unread(seen, name, r.is.Malformed)
		}
	}
	if moved {
		there := &schema.ResolvedSchema{Types: old.Types, Ignore: cur.Ignore}
		nowhere := &schema.ResolvedSchema{Types: schema.NewOrdered[*schema.ResolvedType]()}
		idx, err := evolve.Scan(live, there, nowhere)
		if err != nil {
			return nil, err
		}
		for _, n := range idx.Order {
			if cur.Types.Has(n.Type) && !r.is.Nodes[n] {
				r.lost[n.Type]++
			}
		}
		for _, name := range cur.Types.Keys() {
			r.unread[name] = evolve.Unread(idx, name, r.is.Malformed)
		}
	}
	// Bodies are read again from disk, so only for a change that judges them.
	bodies := slices.ContainsFunc(changes, func(c introspect.Change) bool {
		return c.Op == "added" && len(c.Path) == 2 || len(c.Path) == 3 && c.Path[2] == "template"
	})
	r.before = judge(root, placed, r.was, false)
	r.after = judge(root, cur, r.is, bodies)
	return r, nil
}

// readable scans the workspace without its strays.
func readable(root string, resolved *schema.ResolvedSchema) (*index.Index, error) {
	idx, err := index.Build(root, resolved)
	if err != nil {
		return nil, err
	}
	return index.Filter(idx, index.StrayNodes(idx)), nil
}

// judge collects what validate and check report about each entity that a
// schema change can move: ids, values, relations, completeness, cycles and,
// when asked, the shape of bodies.
func judge(root string, resolved *schema.ResolvedSchema, idx *index.Index, bodies bool) findings {
	out := findings{}
	nodes := sortedNodes(idx)
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		if _, bad := idError(rtype, n.Slug, idx.Meta[n]); bad {
			out.add(n, aspect{name: aspectID})
		}
		for _, e := range fieldFindings(rtype, n.Type, n.Slug, idx.Meta[n], idx, false) {
			if rtype.Declares(e.Field) {
				out.add(n, aspect{name: "." + e.Field})
			}
		}
	}
	for _, i := range incompleteEntities(resolved, idx, nodes) {
		for _, name := range slices.Concat(i.MissingFields, i.MissingRelations) {
			out.add(index.Node{Type: i.Type, Slug: i.Slug}, aspect{name: "." + name, missing: true})
		}
	}
	g := graph.BuildCycleGraph(idx)
	for _, predicate := range acyclicPredicates(resolved) {
		for _, cycle := range graph.Cycles(g, predicate) {
			for _, n := range cycle {
				out.add(n, aspect{name: "." + predicate, cycle: true})
			}
		}
	}
	if bodies {
		for _, e := range bodyFindings(root, resolved, idx, nil).shape {
			out.add(index.Node{Type: e.Type, Slug: e.Slug}, aspect{name: aspectBody})
		}
	}
	return out
}

// newly counts the entities c makes validate or check report: those with a
// finding that wanted accepts, the old rules do not raise and c is behind.
func (r *rater) newly(c introspect.Change, wanted func(aspect) bool) int {
	n := 0
	for _, node := range r.is.Order {
		for a := range r.after[node] {
			if node.Type != c.Path[1] && !r.closes(c, a) {
				continue
			}
			if wanted(a) && !r.before[node][a] && r.behind(c, node, a) {
				n++
				break
			}
		}
	}
	return n
}

// closes reports whether a is a cycle of a relation c's type has. check looks
// for one in the edges of every type that has the predicate, so such a finding
// can sit on an entity of another type.
func (r *rater) closes(c introspect.Change, a aspect) bool {
	ct, ok := r.cur.Types.Get(c.Path[1])
	return ok && a.cycle && ct.Relations.Has(a.name[1:])
}

// behind reports whether c is behind the finding a.
func (r *rater) behind(c introspect.Change, n index.Node, a aspect) bool {
	if a.missing || a.cycle || a.name == aspectBody || wholeElement(c) {
		return true // no other facet decides these
	}
	ct, _ := r.cur.Types.Get(n.Type)
	return r.raises(ct, n, a) && r.answers(c,
		func(o introspect.Change) bool { return r.bearsOn(o, a) },
		func(o introspect.Change) bool { return r.raises(r.alone(o), n, a) })
}

// answers reports whether c is behind an effect that several changes to its
// type may bear on. The changes that have the effect alone are. When none
// does, they have it together, and each of them is.
func (r *rater) answers(c introspect.Change, bears, alone func(introspect.Change) bool) bool {
	if wholeElement(c) {
		return true
	}
	if !bears(c) || alone(c) {
		return bears(c)
	}
	return !slices.ContainsFunc(r.changes, func(o introspect.Change) bool {
		return len(o.Path) > 2 && o.Path[1] == c.Path[1] && bears(o) && alone(o)
	})
}

// wholeElement reports whether c adds or removes a type, a field or a relation.
func wholeElement(c introspect.Change) bool {
	return len(c.Path) == 2 || len(c.Path) == 4 && (c.Path[2] == "attributes" || c.Path[2] == "relations")
}

// bearsOn reports whether a change to a facet can decide the finding a.
func (r *rater) bearsOn(c introspect.Change, a aspect) bool {
	switch c.Path[2] {
	case "id_prefix", "id_date", "id_ordinal":
		return a.name == aspectID
	case "path_refs":
		ot, _ := r.old.Types.Get(c.Path[1])
		return a.name != aspectID && ot.Relations.Has(a.name[1:])
	case "attributes", "relations":
		return a.name == "."+c.Path[3] && judgesValues(c)
	}
	return false
}

// judgesValues reports whether c changes a facet that a value is held to.
func judgesValues(c introspect.Change) bool {
	if len(c.Path) < 5 {
		return false
	}
	switch c.Path[len(c.Path)-1] {
	case "type", "enum", "pattern", "fields", "items", "to", "many":
		return true
	}
	return false
}

// shapesObjects reports whether c changes which keys an object field declares.
func shapesObjects(c introspect.Change) bool {
	switch c.Path[len(c.Path)-1] {
	case "type", "fields", "items":
		return len(c.Path) > 4
	}
	return false
}

// raises reports whether the rules of rtype raise a. An edge that dangles
// under the old rules too, because entities of another type are no longer read,
// is not the work of these rules.
func (r *rater) raises(rtype *schema.ResolvedType, n index.Node, a aspect) bool {
	meta := r.is.Meta[n]
	if a.name == aspectID {
		_, bad := idError(rtype, n.Slug, meta)
		return bad
	}
	key := a.name[1:]
	value, _ := meta.Get(key)
	field := omap.New()
	field.Set(key, value)
	finds := func(t *schema.ResolvedType, idx *index.Index) bool {
		return len(fieldFindings(t, n.Type, n.Slug, field, idx, false)) > 0
	}
	ot, _ := r.old.Types.Get(n.Type)
	return finds(rtype, r.was) || finds(rtype, r.is) && !finds(ot, r.is)
}

// alone is c's type as the old schema declares it, at its current place, with
// c applied and no other change.
func (r *rater) alone(c introspect.Change) *schema.ResolvedType {
	ot, _ := r.old.Types.Get(c.Path[1])
	ct, _ := r.cur.Types.Get(c.Path[1])
	t := *ot
	t.Storage = ct.Storage
	switch c.Path[2] {
	case "id_prefix":
		t.IDPrefix = withPrefix(ot.IDPrefix, ct.IDPrefix, c.Path[3:])
	case "id_date":
		t.IDDate = ct.IDDate
	case "id_ordinal":
		t.IDOrdinal = ct.IDOrdinal
	case "path_refs":
		t.Relations = schema.NewOrdered[*schema.ResolvedRelation]()
		for _, name := range ot.Relations.Keys() {
			or, _ := ot.Relations.Get(name)
			rel := *or
			if cr, kept := ct.Relations.Get(name); kept {
				rel.ByPath = cr.ByPath
			}
			t.Relations.Set(name, &rel)
		}
	case "attributes":
		oa, _ := ot.Attributes.Get(c.Path[3])
		ca, _ := ct.Attributes.Get(c.Path[3])
		t.Attributes = schema.NewOrdered[*schema.ResolvedAttribute]()
		t.Attributes.Set(oa.Name, withFacet(oa, ca, c.Path[4:]))
	case "relations":
		or, _ := ot.Relations.Get(c.Path[3])
		cr, _ := ct.Relations.Get(c.Path[3])
		rel := *or
		switch c.Path[4] {
		case "to":
			rel.Targets, rel.Kind = cr.Targets, cr.Kind
		case "many":
			rel.Many = cr.Many
		}
		t.Relations = schema.NewOrdered[*schema.ResolvedRelation]()
		t.Relations.Set(or.Predicate, &rel)
	}
	return &t
}

// withPrefix is old with the part at path taken from cur: all of it, the
// deciding field, or the prefix of one value.
func withPrefix(old, cur *schema.IDPrefix, path []string) *schema.IDPrefix {
	if len(path) == 0 {
		return cur
	}
	p := *old
	if path[0] == "by" {
		p.By = cur.By
		return &p
	}
	is := func(m schema.PrefixMember) bool { return m.Value == path[1] }
	p.Members = slices.DeleteFunc(slices.Clone(old.Members), is)
	if i := slices.IndexFunc(cur.Members, is); i >= 0 {
		p.Members = append(p.Members, cur.Members[i])
	}
	return &p
}

// withFacet is old with the one facet at path taken from cur. path goes on
// inside a list's items.
func withFacet(old, cur *schema.ResolvedAttribute, path []string) *schema.ResolvedAttribute {
	a := &schema.ResolvedAttribute{Name: old.Name, BaseType: old.BaseType, Pattern: old.Pattern, Enum: old.Enum, Fields: old.Fields, Items: old.Items}
	switch path[0] {
	case "type":
		a.BaseType = cur.BaseType
	case "enum":
		a.Enum = cur.Enum
	case "pattern":
		a.Pattern = cur.Pattern
	case "fields":
		a.Fields = cur.Fields
	case "items":
		if a.Items = cur.Items; len(path) > 1 {
			a.Items = withFacet(old.Items, cur.Items, path[1:])
		}
	}
	return a
}

// leavesStorage reports whether c removes a type or a part of its location.
func leavesStorage(c introspect.Change) bool {
	if len(c.Path) == 2 {
		return c.Op == "removed"
	}
	return slices.Contains([]string{"layout", "format", "path", "paths"}, c.Path[2])
}

// rate is the rating of one change and the entities behind it.
func (r *rater) rate(c introspect.Change) (string, int) {
	loses := func(n int) (string, int) {
		if n == 0 {
			return RateSafe, 0
		}
		return RateLoses, n
	}
	needs := func(wanted func(aspect) bool) (string, int) {
		n := r.newly(c, wanted)
		if n == 0 {
			return RateSafe, 0
		}
		return RateNeeds, n
	}
	typeName := c.Path[1]
	ct, _ := r.cur.Types.Get(typeName)
	if len(c.Path) == 2 {
		if c.Op == "removed" {
			return loses(len(evolve.Holders(r.was, evolve.Element{Kind: evolve.KindType, Type: typeName})))
		}
		if r.lacksSingleton(ct) {
			return RateNeeds, 0
		}
		return needs(func(aspect) bool { return true })
	}
	switch c.Path[2] {
	case "layout", "format", "path", "paths":
		return loses(r.lost[typeName])
	case "id_prefix", "id_date", "id_ordinal":
		return needs(func(a aspect) bool { return a.name == aspectID })
	case "path_refs":
		return needs(func(a aspect) bool {
			return a.name != "" && a.name[0] == '.' && !a.missing && ct.Relations.Has(a.name[1:])
		})
	case "template":
		return needs(func(a aspect) bool { return a.name == aspectBody })
	case "required":
		if r.lacksSingleton(ct) {
			return RateNeeds, 0
		}
		return RateSafe, 0
	case "attributes", "relations":
		return r.rateField(c, loses, needs)
	}
	return RateSafe, 0 // orphan: check reports an orphan and passes
}

// rateField rates a change to one attribute or relation, or to a facet of it.
func (r *rater) rateField(c introspect.Change, loses func(int) (string, int), needs func(func(aspect) bool) (string, int)) (string, int) {
	name, facet := c.Path[3], ""
	if len(c.Path) > 4 {
		facet = c.Path[4]
	}
	if n := len(r.losers(c)); n > 0 || facet == "" && c.Op == "removed" {
		return loses(n)
	}
	return needs(func(a aspect) bool {
		if a.name != "."+name {
			return false
		}
		switch facet {
		case "":
			return true
		case "required":
			return a.missing
		case "acyclic":
			return a.cycle
		case "to":
			return !a.missing // a value that resolves now can close a cycle
		case "default", "inverse":
			return false
		}
		return !a.missing && !a.cycle
	})
}

// losers are the entities that hold data under c's field which the current
// schema does not read and c is behind.
func (r *rater) losers(c introspect.Change) map[index.Node]bool {
	typeName, name := c.Path[1], c.Path[3]
	element := []string{name}
	if ot, _ := r.old.Types.Get(typeName); c.Op == "removed" && len(c.Path) == 4 {
		element = append(element, ot.FormerNames(name)...)
	}
	drops := func(o introspect.Change, e evolve.Element) bool {
		ot, _ := r.old.Types.Get(typeName)
		return slices.ContainsFunc(evolve.Dropped(oneType(ot), oneType(r.alone(o))), func(d evolve.Element) bool {
			return slices.Equal(d.Path, e.Path)
		})
	}
	out := map[index.Node]bool{}
	for _, e := range evolve.Dropped(r.old, r.cur) {
		if e.Type != typeName || len(e.Path) == 0 || !slices.Contains(element, e.Path[0]) {
			continue
		}
		bears := func(o introspect.Change) bool {
			return o.Path[2] == "attributes" && o.Path[3] == name && shapesObjects(o)
		}
		if r.answers(c, bears, func(o introspect.Change) bool { return drops(o, e) }) {
			for _, n := range evolve.Holders(r.was, e) {
				out[n] = true
			}
		}
	}
	return out
}

// oneType is a schema that declares t and nothing else.
func oneType(t *schema.ResolvedType) *schema.ResolvedSchema {
	types := schema.NewOrdered[*schema.ResolvedType]()
	types.Set(t.Name, t)
	return &schema.ResolvedSchema{Types: types}
}

// lacksSingleton reports whether t is a required singleton with no published
// file.
func (r *rater) lacksSingleton(t *schema.ResolvedType) bool {
	if t.Storage.Layout != schema.LayoutSingleton || !t.Required {
		return false
	}
	n := index.Node{Type: t.Name, Slug: t.Name}
	return !r.is.Nodes[n] || t.IsDraft(r.is.Meta[n])
}
