package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// Carried is one per-type key of policy.yaml or storage.yaml that upgrade
// kept from the workspace over the shipped file. File is workspace-relative.
type Carried struct {
	File string
	Type string
	Key  string
}

// carryEdits lays the workspace's own per-type keys of one layer file
// (policy or storage) over the shipped document and returns the result with
// what it kept. A key the shipped file lacks is the workspace's addition and
// is always kept, and so is a whole type entry the shipped file lacks. A key
// both carry with different values is kept only at the same preset version,
// where the shipped file has not moved and any difference is an edit. Across
// versions the shipped value wins and the edit stays in the .bak, because
// khub cannot tell an edit from the previous default. A type's location is
// settled before this (settleLocations), so shipped already carries it. Only
// types the shipped ontology declares are carried: ontology.yaml itself is
// replaced.
// names is the shipped schema, whose declared renames the kept keys follow.
// allow, when set, limits what is carried to the keys it accepts.
func carryEdits(target, path, top string, shipped *omap.Map, names *schema.ResolvedSchema, declared map[string]bool, sameVersion bool, allow func(Carried) bool) (*omap.Map, []Carried, error) {
	raw, err := fsio.ReadFile(osPath(target), osPath(path))
	if errors.Is(err, fs.ErrNotExist) {
		return shipped, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	doc, err := canon.LoadDoc(string(raw))
	if err != nil {
		return shipped, nil, nil // an unreadable edit is replaced and kept in the .bak
	}
	current, _ := mapIn(doc, top)
	if current == nil {
		return shipped, nil, nil
	}
	incoming, _ := mapIn(shipped, top)
	merged := omap.New()
	if incoming != nil {
		for _, t := range incoming.Keys() {
			v, _ := incoming.Get(t)
			merged.Set(t, v)
		}
	}
	name := relTo(target, path)
	var carried []Carried
	for _, t := range current.Keys() {
		if !declared[t] {
			continue
		}
		cv, _ := current.Get(t)
		ct, isMap := cv.(*omap.Map)
		if !isMap {
			continue
		}
		ct = withCurrentNames(ct, names, t)
		iv, _ := merged.Get(t)
		it, _ := iv.(*omap.Map)
		out := omap.New()
		if it != nil {
			for _, k := range it.Keys() {
				v, _ := it.Get(k)
				out.Set(k, v)
			}
		}
		for _, k := range ct.Keys() {
			if top == "storage" && slices.Contains(locationKeys, k) {
				continue
			}
			v, _ := ct.Get(k)
			was, shippedHas := out.Get(k)
			if shippedHas && (!sameVersion || canon.EqualValues(was, v)) {
				continue
			}
			c := Carried{File: name, Type: t, Key: k}
			if allow != nil && !allow(c) {
				continue
			}
			out.Set(k, v)
			carried = append(carried, c)
		}
		merged.Set(t, out)
	}
	if len(carried) == 0 {
		return shipped, nil, nil
	}
	result := omap.New()
	for _, k := range shipped.Keys() {
		v, _ := shipped.Get(k)
		result.Set(k, v)
	}
	result.Set(top, merged)
	return result, carried, nil
}

// withCurrentNames is entry, one type's policy or storage keys as the workspace
// wrote them, under the names the shipped schema declares now: the placeholders
// of its path, what decides its id prefix and its locked relations. An upgrade
// has no hand to edit them. names is nil when the shipped schema does not
// resolve.
func withCurrentNames(entry *omap.Map, names *schema.ResolvedSchema, typeName string) *omap.Map {
	if names == nil {
		return entry
	}
	t, _ := names.Types.Get(typeName)
	current := func(name any) any {
		if s, isStr := name.(string); isStr {
			if to, former := t.RenamedTo(s); former {
				return to
			}
		}
		return name
	}
	each := func(v any, rename func(any) any) any {
		list, isList := v.([]any)
		if !isList {
			return rename(v)
		}
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = rename(item)
		}
		return out
	}
	out := omap.New()
	for _, k := range entry.Keys() {
		v, _ := entry.Get(k)
		switch k {
		case "path":
			v = each(v, func(raw any) any {
				if s, isStr := raw.(string); isStr {
					return t.CurrentPath(s)
				}
				return raw
			})
		case "locked_relations":
			v = each(v, current)
		case "id_prefix":
			if spec, byValue := v.(*omap.Map); byValue {
				by := current(spec.Value("by"))
				prefix := omap.New()
				prefix.Set("by", by)
				prefix.Set("map", currentMembers(spec.Value("map"), t, by))
				v = prefix
			}
		}
		out.Set(k, v)
	}
	return out
}

// currentMembers is the prefix of each enum value of the field by, under the
// value's current name. Two values that became one and disagree on the prefix
// stay as written, so the resolver says why the key cannot be kept.
func currentMembers(members any, t *schema.ResolvedType, by any) any {
	m, isMap := members.(*omap.Map)
	name, _ := by.(string)
	a, declared := t.Attributes.Get(name)
	if !isMap || !declared || a.EnumHolder() == nil {
		return members
	}
	out := omap.New()
	for _, value := range m.Keys() {
		to, former := a.EnumHolder().CurrentValue(value)
		if !former {
			to = value
		}
		if prior, taken := out.Get(to); taken && prior != m.Value(value) {
			return members
		}
		out.Set(to, m.Value(value))
	}
	return out
}

// mapIn is doc[key] when both are mappings.
func mapIn(doc any, key string) (*omap.Map, bool) {
	m, ok := doc.(*omap.Map)
	if !ok {
		return nil, false
	}
	v, _ := m.Get(key)
	inner, ok := v.(*omap.Map)
	return inner, ok
}

// Dropped is a carried key upgrade let go because the schema it produced did
// not resolve; Reason is the resolver's message.
type Dropped struct {
	File   string
	Type   string
	Key    string
	Reason string
}

// settleCarried builds the policy and storage documents upgrade writes,
// carrying the workspace's locations (settleLocations) and keys (carryEdits). A
// key that is no part of a location never blocks the upgrade: when the result does not resolve, the keys are kept one at a time,
// in order, while the schema still resolves, and the rest are dropped with
// the resolver's reason. Nothing is written here.
func settleCarried(target, khubDir string, merged *flattened, declared map[string]bool, sameVersion bool) (map[string]*omap.Map, []Carried, []Dropped, error) {
	names, err := resolveDocs(merged.Ontology, map[string]*omap.Map{"policy.yaml": merged.Policy, "storage.yaml": merged.Storage})
	if err != nil {
		names = nil // loading the result reports it
	}
	storage, located, unplaced, err := settleLocations(target, khubDir, merged, names, declared)
	if err != nil {
		return nil, nil, nil, err
	}
	build := func(allow func(Carried) bool) (map[string]*omap.Map, []Carried, error) {
		docs := map[string]*omap.Map{}
		var carried []Carried
		for _, layer := range []struct {
			file string
			doc  *omap.Map
		}{{"policy.yaml", merged.Policy}, {"storage.yaml", storage}} {
			top := strings.TrimSuffix(layer.file, ".yaml")
			doc, keys, err := carryEdits(target, pyJoin(khubDir, layer.file), top, layer.doc, names, declared, sameVersion, allow)
			if err != nil {
				return nil, nil, err
			}
			docs[layer.file] = doc
			carried = append(carried, keys...)
		}
		return docs, carried, nil
	}
	docs, all, err := build(nil)
	if err != nil {
		return nil, nil, nil, err
	}
	if len(all) == 0 {
		return docs, located, unplaced, nil
	}
	if _, rerr := resolveDocs(merged.Ontology, docs); rerr == nil {
		return docs, append(located, all...), unplaced, nil
	}
	var kept []Carried
	dropped := unplaced
	for _, c := range all {
		trial := append(slices.Clone(kept), c)
		docs, _, err := build(func(x Carried) bool { return slices.Contains(trial, x) })
		if err != nil {
			return nil, nil, nil, err
		}
		if _, rerr := resolveDocs(merged.Ontology, docs); rerr != nil {
			dropped = append(dropped, Dropped{c.File, c.Type, c.Key, rerr.Error()})
			continue
		}
		kept = trial
	}
	docs, kept, err = build(func(x Carried) bool { return slices.Contains(kept, x) })
	return docs, append(located, kept...), dropped, err
}

// resolveDocs loads the shipped ontology with these policy and storage
// documents, laid out in a scratch workspace.
func resolveDocs(ontology *omap.Map, docs map[string]*omap.Map) (*schema.ResolvedSchema, error) {
	dir, err := os.MkdirTemp("", "khub-carry-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	khub := filepath.Join(dir, ".khub")
	if err := os.MkdirAll(khub, 0o755); err != nil {
		return nil, err
	}
	for name, doc := range map[string]*omap.Map{"ontology.yaml": ontology, "policy.yaml": docs["policy.yaml"], "storage.yaml": docs["storage.yaml"]} {
		text, err := canon.DumpWide(doc)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(khub, name), []byte(text), 0o644); err != nil {
			return nil, err
		}
	}
	return introspect.LoadSchemaAnyVocabulary(dir)
}
