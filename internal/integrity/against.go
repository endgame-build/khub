package integrity

import (
	"slices"

	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/graph"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/workspace"
)

// The ratings of a schema change, by what it does to the entities on disk.
const (
	RateSafe  = "safe"       // no entity is affected
	RateNeeds = "needs_data" // entities stay read, and a gate newly reports them
	RateLoses = "loses_data" // entities hold data the current schema does not read
)

// RatedChange is one row of a schema diff with its rating and the number of
// entities behind it.
type RatedChange struct {
	introspect.Change
	Rating   string
	Entities int
}

// RateChanges compares the workspace's schema with old and rates each change by
// the entities in the working tree. A finding that old already raises does not
// count, so a row says what the change itself asks for. `docs/cli.md` ("Schema
// changes since a commit") states the rule of each rating.
func RateChanges(root string, old *schema.ResolvedSchema) ([]RatedChange, error) {
	cur, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	changes, err := workspace.CompareSchemas(old, cur)
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	r, err := newRater(root, old, cur, changes)
	if err != nil {
		return nil, err
	}
	out := make([]RatedChange, 0, len(changes))
	for _, c := range changes {
		rating, n := r.rate(c)
		out = append(out, RatedChange{c, rating, n})
	}
	return out, nil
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
	before   findings
	after    findings
}

func newRater(root string, old, cur *schema.ResolvedSchema, changes []introspect.Change) (*rater, error) {
	r := &rater{old: old, cur: cur, changes: changes, lost: map[string]int{}}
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
	if r.was, err = readable(root, placed); err != nil {
		return nil, err
	}
	if moved {
		there := &schema.ResolvedSchema{Types: old.Types, Ignore: cur.Ignore}
		idx, err := readable(root, there)
		if err != nil {
			return nil, err
		}
		for _, n := range idx.Order {
			if cur.Types.Has(n.Type) && !r.is.Nodes[n] {
				r.lost[n.Type]++
			}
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
		if node.Type != c.Path[1] {
			continue
		}
		for a := range r.after[node] {
			if wanted(a) && !r.before[node][a] && r.behind(c, node, a) {
				n++
				break
			}
		}
	}
	return n
}

// behind reports whether c is behind a finding, when other changes bear on the
// same id or value. The changes that raise it alone are. When none does, they
// raise it together, and each of them is.
func (r *rater) behind(c introspect.Change, n index.Node, a aspect) bool {
	if a.missing || a.cycle || a.name == aspectBody {
		return true // one facet each
	}
	bearing := func(o introspect.Change) bool {
		return len(o.Path) > 2 && o.Path[1] == n.Type && r.bearsOn(o, a)
	}
	if !bearing(c) || r.raises(c, n, a) {
		return true
	}
	return !slices.ContainsFunc(r.changes, func(o introspect.Change) bool { return bearing(o) && r.raises(o, n, a) })
}

// bearsOn reports whether a change to a facet can decide the finding a.
func (r *rater) bearsOn(c introspect.Change, a aspect) bool {
	switch c.Path[2] {
	case "id_prefix", "id_date", "id_ordinal":
		return a.name == aspectID
	case "path_refs":
		return a.name != aspectID
	case "attributes", "relations":
		return len(c.Path) > 4 && a.name == "."+c.Path[3]
	}
	return false
}

// raises reports whether the old schema with c alone applied raises a.
func (r *rater) raises(c introspect.Change, n index.Node, a aspect) bool {
	alone, meta := r.alone(c), r.is.Meta[n]
	if a.name == aspectID {
		_, bad := idError(alone, n.Slug, meta)
		return bad
	}
	key := a.name[1:]
	value, _ := meta.Get(key)
	only := omap.New()
	only.Set(key, value)
	return len(fieldFindings(alone, n.Type, n.Slug, only, r.is, false)) > 0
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
		t.IDPrefix = ct.IDPrefix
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
			return a.name != "" && a.name[0] == '.' && !a.missing && !a.cycle && ct.Relations.Has(a.name[1:])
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
	typeName, name := c.Path[1], c.Path[3]
	facet := ""
	if len(c.Path) > 4 {
		facet = c.Path[4]
	}
	removed := facet == "" && c.Op == "removed"
	if removed || facet == "fields" || facet == "items" || facet == "type" {
		holders := map[index.Node]bool{}
		for _, e := range evolve.Dropped(r.old, r.cur) {
			if e.Type == typeName && len(e.Path) > 0 && e.Path[0] == name {
				for _, n := range evolve.Holders(r.was, e) {
					holders[n] = true
				}
			}
		}
		if removed || len(holders) > 0 {
			return loses(len(holders))
		}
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
		case "default", "inverse":
			return false
		}
		return !a.missing && !a.cycle
	})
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
