package ossie

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/endgame-build/khub/internal/omap"
)

// Vendor is the vendor_name of khub's entry in an item's
// nonportable_extensions, where khub keeps every field Ossie has no key for.
const Vendor = "KHUB"

// Datasets, Metrics and Relationships name the lists of a semantic model.
const (
	Datasets      = "datasets"
	Metrics       = "metrics"
	Relationships = "relationships"
)

// Lists are the lists of a semantic model whose items khub reads as entities.
var Lists = []string{Datasets, Metrics, Relationships}

// ModelKeys are the keys a semantic model document may hold, in the order the
// specification lists them.
var ModelKeys = []string{"version", "name", "description", "ai_context", "datasets", "relationships", "metrics", "nonportable_extensions"}

// ItemKeys are the keys an item of each list may hold, in the order the
// specification lists them. A key outside them that an item already holds is
// kept on it as written; khub writes none of its own there.
var ItemKeys = map[string][]string{
	Datasets:      {"name", "source", "primary_key", "unique_keys", "description", "ai_context", "fields", "metrics", "nonportable_extensions"},
	Metrics:       {"name", "expression", "description", "datatype", "ai_context", "nonportable_extensions"},
	Relationships: {"name", "from", "to", "from_columns", "to_columns", "ai_context", "nonportable_extensions"},
}

// refKeys are the keys of an item that name a dataset by its name. khub reads
// them as relations, whose values may carry a type qualifier.
var refKeys = map[string][]string{Relationships: {"from", "to"}}

// RefKeys are the keys of an item of list that name a dataset by its name.
func RefKeys(list string) []string { return refKeys[list] }

// CheckModel reports why a loaded document cannot be read as a semantic model,
// or nil. It checks what khub relies on; the full specification is the
// conformance test's.
func CheckModel(doc *omap.Map) error {
	if v, _ := doc.Get("version"); v != Version {
		return fmt.Errorf("the model states version %v; this khub reads Ossie %s", v, Version)
	}
	for _, k := range doc.Keys() {
		if !slices.Contains(ModelKeys, k) {
			return fmt.Errorf("the model holds '%s', which Ossie %s does not define", k, Version)
		}
	}
	if v, _ := doc.Get("datasets"); !nonEmptyList(v) {
		return errors.New("the model holds no datasets; an Ossie model holds at least one")
	}
	for _, list := range Lists {
		v, has := doc.Get(list)
		if !has {
			continue
		}
		items, ok := v.([]any)
		if !ok {
			return fmt.Errorf("'%s' is not a list", list)
		}
		seen := map[string]string{}
		for i, it := range items {
			item, ok := it.(*omap.Map)
			if !ok {
				return fmt.Errorf("%s[%d] is not a mapping", list, i)
			}
			name, err := itemName(item)
			if err != nil {
				return fmt.Errorf("%s[%d]: %s", list, i, err.Error())
			}
			folded := foldName(name)
			if prior, dup := seen[folded]; dup {
				return fmt.Errorf("%s holds '%s' and '%s', one name to Ossie, which compares names without case", list, prior, name)
			}
			seen[folded] = name
			if err := checkBlock(list, item); err != nil {
				return fmt.Errorf("%s '%s': %s", list, name, err.Error())
			}

			// body is khub's prose key. A value it cannot read faults the whole
			// model here, so no list loads from a file another list rejects.
			_, rec := Project(item)
			if body, _ := rec.Get("body"); body != nil {
				if _, isText := body.(string); !isText {
					return fmt.Errorf("%s '%s': its 'body' is not text", list, name)
				}
			}
		}
	}
	return nil
}

func itemName(item *omap.Map) (string, error) {
	v, _ := item.Get("name")
	name, ok := v.(string)
	if !ok || name == "" {
		return "", errors.New("it has no name")
	}
	if strings.ContainsAny(name, "/#") || strings.ContainsFunc(name, unicode.IsControl) {
		return "", fmt.Errorf("its name '%s' holds '/', '#' or a control character, which khub's ids cannot", name)
	}
	return name, nil
}

// checkBlock checks khub's entry in an item: at most one, a mapping of data,
// and no field that is also a key of the item.
func checkBlock(list string, item *omap.Map) error {
	v, present := item.Get("nonportable_extensions")
	if !present {
		return nil
	}
	exts, ok := v.([]any)
	if !ok {
		return errors.New("nonportable_extensions is not a list")
	}
	found := false
	for _, e := range exts {
		ext, ok := e.(*omap.Map)
		if !ok {
			return errors.New("an entry of nonportable_extensions is not a mapping")
		}
		if vn, _ := ext.Get("vendor_name"); vn != Vendor {
			continue
		}
		if found {
			return fmt.Errorf("it holds two %s entries", Vendor)
		}
		found = true
		for _, k := range ext.Keys() {
			if k != "vendor_name" && k != "data" {
				return fmt.Errorf("its %s entry holds '%s'; an entry holds vendor_name and data alone", Vendor, k)
			}
		}
		data, _ := ext.Get("data")
		dm, ok := data.(*omap.Map)
		if !ok {
			return fmt.Errorf("its %s entry's data is not a mapping", Vendor)
		}
		for _, k := range dm.Keys() {
			if k == "aliases" || slices.Contains(ItemKeys[list], k) || has(item, k) {
				return fmt.Errorf("its %s entry holds '%s', which the item itself carries", Vendor, k)
			}
		}
	}
	return nil
}

// Project turns an item of list into the record khub reads: its name is the
// id, its keys stay as written, `ai_context.synonyms` reads as `aliases`, and
// the data of khub's entry joins the record after them. Other vendors'
// entries stay under nonportable_extensions.
func Project(item *omap.Map) (string, *omap.Map) {
	name, _ := item.Get("name")
	rec := omap.New()
	var lifted *omap.Map
	for _, k := range item.Keys() {
		v, _ := item.Get(k)
		switch k {
		case "name":
		case "ai_context":
			ai, isMap := v.(*omap.Map)
			if !isMap {
				rec.Set(k, v)
				continue
			}
			rest := omap.New()
			for _, ak := range ai.Keys() {
				av, _ := ai.Get(ak)
				if ak == "synonyms" {
					rec.Set("aliases", av)
					continue
				}
				rest.Set(ak, av)
			}
			if rest.Len() > 0 || !has(ai, "synonyms") {
				rec.Set(k, rest)
			}
		case "nonportable_extensions":
			var others []any
			exts, _ := v.([]any)
			for _, e := range exts {
				if ext, ok := e.(*omap.Map); ok {
					if vn, _ := ext.Get("vendor_name"); vn == Vendor {
						data, _ := ext.Get("data")
						if dm, ok := data.(*omap.Map); ok {
							lifted = dm
							continue
						}
					}
				}
				others = append(others, e)
			}
			if len(others) > 0 {
				rec.Set(k, others)
			}
		default:
			rec.Set(k, v)
		}
	}
	if lifted != nil {
		for _, k := range lifted.Keys() {
			v, _ := lifted.Get(k)
			rec.Set(k, v)
		}
	}
	s, _ := name.(string)
	return s, rec
}

// errRename refuses a new name: an item's name is its id, which other tools
// use in their expressions.
var errRename = errors.New("its name is its id, which khub never changes; add an item under the new name instead")

// errAliasesOnText refuses aliases on an item whose ai_context is text, which
// has nowhere to hold synonyms.
var errAliasesOnText = errors.New("its ai_context is text, which holds no synonyms; " +
	"write ai_context as a mapping to give it aliases")

// Unproject writes rec back as an item of list named name, the inverse of
// Project. prior is the item as the file holds it, or nil for a new item: a
// key keeps the place it had, a key native to the item stays on it, even one
// khub does not know, and every other field goes into khub's entry, created at
// the end of the item when it holds something. A key cleared to null is
// dropped, since Ossie gives no key a null value, and the name, the id, never
// changes.
func Unproject(list, name string, rec, prior *omap.Map) (*omap.Map, error) {
	if prior == nil {
		prior = omap.New()
	}
	if v, renamed := rec.Get("name"); renamed && v != name {
		return nil, errRename
	}
	native := func(k string) bool {
		return k == "aliases" || slices.Contains(ItemKeys[list], k) || has(prior, k)
	}
	data := omap.New()
	for _, k := range rec.Keys() {
		if !native(k) {
			v, _ := rec.Get(k)
			data.Set(k, v)
		}
	}
	ai, hasAI, err := aiContext(rec, prior)
	if err != nil {
		return nil, err
	}
	exts := extensions(rec, prior, data)

	out := omap.New()
	set := func(k string) {
		switch k {
		case "name":
			out.Set(k, name)
		case "ai_context":
			if hasAI {
				out.Set(k, ai)
			}
		case "nonportable_extensions":
			if len(exts) > 0 {
				out.Set(k, exts)
			}
		default:
			if v, has := rec.Get(k); has && (v != nil || heldNull(prior, k)) {
				out.Set(k, expression(k, unqualify(list, k, v), prior))
			}
		}
	}
	order := slices.Clone(prior.Keys())
	if !slices.Contains(order, "name") {
		order = append([]string{"name"}, order...)
	}
	// Keys new to the item go after the ones it had, in the specification's
	// order, with khub's entry last.
	for _, k := range ItemKeys[list] {
		if !slices.Contains(order, k) && k != "nonportable_extensions" {
			order = append(order, k)
		}
	}
	for _, k := range rec.Keys() {
		if native(k) && k != "aliases" && !slices.Contains(order, k) {
			order = append(order, k)
		}
	}
	if !slices.Contains(order, "nonportable_extensions") {
		order = append(order, "nonportable_extensions")
	}
	for _, k := range order {
		set(k)
	}
	return out, nil
}

// aiContext rebuilds the item's ai_context from the record's, with its
// aliases as synonyms where the item kept them, and whether it has one.
func aiContext(rec, prior *omap.Map) (any, bool, error) {
	ai, hasAI := rec.Get("ai_context")
	aliases, hasAliases := rec.Get("aliases")
	if !hasAliases || aliases == nil {
		if ai == nil && !heldNull(prior, "ai_context") {
			return nil, false, nil
		}
		return ai, hasAI, nil
	}
	if _, isText := ai.(string); isText {
		return nil, false, errAliasesOnText
	}
	rest, _ := ai.(*omap.Map)
	if rest == nil {
		rest = omap.New()
	}
	out := omap.New()
	var priorKeys []string
	if pm, ok := prior.Get("ai_context"); ok {
		if m, isMap := pm.(*omap.Map); isMap {
			priorKeys = m.Keys()
		}
	}
	for _, k := range priorKeys {
		if k == "synonyms" {
			out.Set(k, aliases)
		} else if v, has := rest.Get(k); has {
			out.Set(k, v)
		}
	}
	for _, k := range rest.Keys() {
		if !has(out, k) {
			v, _ := rest.Get(k)
			out.Set(k, v)
		}
	}
	if !has(out, "synonyms") {
		out.Set("synonyms", aliases)
	}
	return out, true, nil
}

// extensions is the item's nonportable_extensions: other vendors' entries as
// the record holds them, and khub's entry holding data, in the place it had.
func extensions(rec, prior, data *omap.Map) []any {
	var others []any
	if v, ok := rec.Get("nonportable_extensions"); ok {
		others, _ = v.([]any)
	}
	khub := func() *omap.Map {
		e := omap.New()
		e.Set("vendor_name", Vendor)
		e.Set("data", data)
		return e
	}
	var out []any
	placed := false
	if v, ok := prior.Get("nonportable_extensions"); ok {
		pl, _ := v.([]any)
		oi := 0
		for _, e := range pl {
			ext, _ := e.(*omap.Map)
			if vn, _ := ext.Get("vendor_name"); vn == Vendor {
				// An entry the item already had stays, even emptied, so an
				// unchanged item reads back exactly as written.
				out = append(out, khub())
				placed = true
				continue
			}
			if oi < len(others) {
				out = append(out, others[oi])
				oi++
			}
		}
		out = append(out, others[oi:]...)
	} else {
		out = append(out, others...)
	}
	if !placed && data.Len() > 0 {
		out = append(out, khub())
	}
	return out
}

// expression writes an `expression` given as text, as from a command line, as
// the `{sql: …}` mapping Ossie reads. Text the item already held as text stays
// as written.
func expression(k string, v any, prior *omap.Map) any {
	s, isText := v.(string)
	if k != "expression" || !isText {
		return v
	}
	if pv, had := prior.Get(k); had {
		if _, wasText := pv.(string); wasText {
			return v
		}
	}
	m := omap.New()
	m.Set("sql", s)
	return m
}

// unqualify drops a type qualifier from a reference key's value: the model
// names an item by its name alone.
func unqualify(list, k string, v any) any {
	s, ok := v.(string)
	if !ok || !slices.Contains(refKeys[list], k) {
		return v
	}
	if i := strings.LastIndexByte(s, '/'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// Merge is incoming as the item of list that replaces existing, or nil for a
// new item: every key of incoming, and khub's entry from existing, never from
// incoming. ignored reports that incoming held a khub entry, which is dropped.
// A khub field that the merged item also carries as its own key refuses.
func Merge(list string, existing, incoming *omap.Map) (*omap.Map, bool, error) {
	var kept any
	if existing != nil {
		v, _ := existing.Get("nonportable_extensions")
		exts, _ := v.([]any)
		for _, e := range exts {
			if isKhub(e) {
				kept = e
			}
		}
	}
	out, ignored := omap.New(), false
	for _, k := range incoming.Keys() {
		v, _ := incoming.Get(k)
		if k != "nonportable_extensions" {
			out.Set(k, v)
			continue
		}
		in, _ := v.([]any)
		var exts []any
		for _, e := range in {
			if isKhub(e) {
				ignored = true
				continue
			}
			exts = append(exts, e)
		}
		if kept != nil {
			exts, kept = append(exts, kept), nil
		}
		if len(exts) > 0 {
			out.Set(k, exts)
		}
	}
	if kept != nil {
		out.Set("nonportable_extensions", []any{kept})
	}
	return out, ignored, checkBlock(list, out)
}

// Template is the item a write of merged lays its record out against: prior's
// keys in prior's order, then the keys merged adds, each holding merged's
// value. Every key merged carries is then the item's own, even one Ossie does
// not define, and an expression written as text stays text. prior's
// extensions stay, so khub's entry keeps its place. prior may be nil.
func Template(prior, merged *omap.Map) *omap.Map {
	out := omap.New()
	if prior != nil {
		for _, k := range prior.Keys() {
			v, _ := prior.Get(k)
			if mv, ok := merged.Get(k); ok && k != "nonportable_extensions" {
				v = mv
			}
			out.Set(k, v)
		}
	}
	for _, k := range merged.Keys() {
		if !has(out, k) {
			v, _ := merged.Get(k)
			out.Set(k, v)
		}
	}
	return out
}

// Changed lists the keys whose value differs between prior and merged, khub's
// entry aside: prior's keys in order, then the keys merged adds.
func Changed(prior, merged *omap.Map) []string {
	keys := slices.Clone(prior.Keys())
	for _, k := range merged.Keys() {
		if !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	var out []string
	for _, k := range keys {
		a, inA := prior.Get(k)
		b, inB := merged.Get(k)
		if k == "nonportable_extensions" {
			a, b = othersOf(a), othersOf(b)
			inA, inB = a != nil, b != nil
		}
		if inA != inB || !reflect.DeepEqual(a, b) {
			out = append(out, k)
		}
	}
	return out
}

// othersOf is the entries of an extensions list that are not khub's, or nil.
func othersOf(v any) any {
	exts, _ := v.([]any)
	var out []any
	for _, e := range exts {
		if !isKhub(e) {
			out = append(out, e)
		}
	}
	if out == nil {
		return nil
	}
	return out
}

func isKhub(e any) bool {
	ext, ok := e.(*omap.Map)
	if !ok {
		return false
	}
	vn, _ := ext.Get("vendor_name")
	return vn == Vendor
}

func has(m *omap.Map, k string) bool {
	_, ok := m.Get(k)
	return ok
}

func nonEmptyList(v any) bool {
	l, ok := v.([]any)
	return ok && len(l) > 0
}

// heldNull reports whether prior holds k with a null value, which the item
// keeps as written.
func heldNull(prior *omap.Map, k string) bool {
	v, ok := prior.Get(k)
	return ok && v == nil
}

// foldName is one key for every spelling strings.EqualFold takes as one name,
// the comparison import and lookup make: the least rune each rune folds to.
func foldName(name string) string {
	return strings.Map(func(r rune) rune {
		least := r
		for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
			least = min(least, f)
		}
		return least
	}, name)
}
