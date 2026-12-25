package introspect

// renames.go lets a schema diff show a declared rename as one. The old side is
// rewritten to the current names first, so what is left to compare is what the
// change did besides renaming.

import (
	"slices"

	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// OpRenamed is the op of a declared rename. For a field or a relation, Path is
// the current element, From its former name and To the current one. For an enum
// value, Path is the enum and From and To are values. For a path template that
// follows a renamed field, Path is the type's paths and From and To are
// templates.
const OpRenamed = "renamed"

var elementSections = []string{"attributes", "relations"}

// renamedView returns old under the names cur declares, and one change for each
// rename that has something to rename in old. Both are snapshot views, and old
// is left as it is.
func renamedView(old, cur *omap.Map) (*omap.Map, []Change) {
	oldTypes, _ := old.Value("types").(*omap.Map)
	curTypes, _ := cur.Value("types").(*omap.Map)
	if oldTypes == nil || curTypes == nil {
		return old, nil
	}
	var changes []Change
	types := omap.New()
	for _, name := range oldTypes.Keys() {
		ot, isMap := oldTypes.Value(name).(*omap.Map)
		ct, kept := curTypes.Value(name).(*omap.Map)
		if !isMap || !kept {
			types.Set(name, oldTypes.Value(name))
			continue
		}
		renamed, rows := renamedType([]string{"types", name}, ot, ct)
		types.Set(name, renamed)
		changes = append(changes, rows...)
	}
	out := copied(old)
	out.Set("types", types)
	return out, changes
}

func renamedType(path []string, old, cur *omap.Map) (*omap.Map, []Change) {
	var changes []Change
	out := copied(old)
	for _, section := range elementSections {
		if elements, has := old.Value(section).(*omap.Map); has {
			out.Set(section, copied(elements))
		}
	}
	former := map[string]string{}
	for _, section := range elementSections {
		elements := asMap(cur.Value(section))
		for _, name := range elements.Keys() {
			element := asMap(elements.Value(name))
			at := append(slices.Clone(path), section, name)
			was, _ := element.Value("renamed_from").([]any)
			took := false
			for _, f := range was {
				from, _ := f.(string)
				former[from] = name
				if !takeElement(out, section, from, name, element) {
					continue
				}
				took = true
				changes = append(changes, Change{OpRenamed, at, from, name})
			}
			prior, has := asMap(out.Value(section)).Value(name).(*omap.Map)
			if !has {
				continue
			}
			prior = copied(prior)
			asMap(out.Value(section)).Set(name, prior)
			if took {
				prior.Set("renamed_from", was)
			}
			if section == "attributes" {
				members := renameMembers(at, prior, element)
				renameDefault(prior, element)
				renamePrefix(out, name, was, members)
				changes = append(changes, members...)
			}
		}
	}
	return out, append(changes, renamePaths(path, out, former)...)
}

// renamePaths renames the placeholders of a type's path templates, former name
// to current one.
func renamePaths(path []string, out *omap.Map, former map[string]string) []Change {
	templates, _ := out.Value("paths").([]any)
	var changes []Change
	renamed := make([]any, len(templates))
	for i, was := range templates {
		renamed[i] = was
		from, _ := was.(string)
		to := schema.RenamePlaceholders(from, func(name string) (string, bool) { to, has := former[name]; return to, has })
		if to != from {
			renamed[i] = to
			changes = append(changes, Change{OpRenamed, append(slices.Clone(path), "paths"), from, to})
		}
	}
	if len(changes) > 0 {
		out.Set("paths", renamed)
		out.Set("path", renamed[0])
	}
	return changes
}

// renameDefault brings prior's default to the current values of element's enum,
// or of its items'.
func renameDefault(prior, element *omap.Map) {
	renames := asMap(element.Value("renamed_values"))
	if items, isList := element.Value("items").(*omap.Map); isList && renames.Len() == 0 {
		renames = asMap(items.Value("renamed_values"))
	}
	current := func(v any) any {
		if s, isStr := v.(string); isStr && renames.Value(s) != nil {
			return renames.Value(s)
		}
		return v
	}
	v, has := prior.Get("default")
	if !has {
		return
	}
	if list, isList := v.([]any); isList {
		out := make([]any, len(list))
		for i, item := range list {
			out[i] = current(item)
		}
		v = out
	} else {
		v = current(v)
	}
	prior.Set("default", v)
}

// renamePrefix carries a rename of the field name into a by-value `id_prefix`
// that the field decides.
func renamePrefix(out *omap.Map, name string, was []any, members []Change) {
	prefix, byValue := out.Value("id_prefix").(*omap.Map)
	if !byValue || prefix.Value("by") != name && !slices.Contains(was, prefix.Value("by")) {
		return
	}
	prefix = copied(prefix)
	prefix.Set("by", name)
	mapping := asMap(prefix.Value("map"))
	for _, c := range members {
		if from, to := c.From.(string), c.To.(string); mapping.Value(from) != nil {
			mapping = renamedKey(mapping, from, to, mapping.Value(from))
		}
	}
	prefix.Set("map", mapping)
	out.Set("id_prefix", prefix)
}

// takeElement moves what out holds under from to name, in place, and reports
// whether there was anything. What name holds already stays. A field that
// became a relation, or the reverse, has no facet in common with what it was,
// so the current element stands for it.
func takeElement(out *omap.Map, section, from, name string, element *omap.Map) bool {
	for _, was := range elementSections {
		elements := asMap(out.Value(was))
		prior, held := elements.Value(from).(*omap.Map)
		if !held {
			continue
		}
		target := asMap(out.Value(section))
		switch {
		case target.Value(name) != nil:
			elements.Delete(from)
		case was == section:
			out.Set(section, renamedKey(elements, from, name, prior))
		default:
			elements.Delete(from)
			target.Set(name, element)
			out.Set(section, target)
		}
		return true
	}
	return false
}

// renameMembers rewrites the former values of prior's enum to the current ones
// element declares, on the field itself or on the items of its list.
func renameMembers(at []string, prior, element *omap.Map) []Change {
	if now, isList := element.Value("items").(*omap.Map); isList {
		if was, had := prior.Value("items").(*omap.Map); had {
			items := copied(was)
			prior.Set("items", items)
			return renameMembers(append(slices.Clone(at), "items"), items, now)
		}
	}
	renames := asMap(element.Value("renamed_values"))
	enum, _ := prior.Value("enum").([]any)
	var changes []Change
	var members []any
	for _, m := range enum {
		s, _ := m.(string)
		if to := renames.Value(s); to != nil {
			changes = append(changes, Change{OpRenamed, append(slices.Clone(at), "enum"), s, to})
			m = to
		}
		if !slices.Contains(members, m) {
			members = append(members, m)
		}
	}
	if len(changes) == 0 {
		return nil
	}
	// The order of an enum decides nothing, so only another member is a change.
	if now, _ := element.Value("enum").([]any); sameMembers(members, now) {
		members = now
	}
	prior.Set("enum", members)
	prior.Set("renamed_values", renames)
	return changes
}

func sameMembers(a, b []any) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(m any) bool { return !slices.Contains(b, m) })
}

func asMap(v any) *omap.Map {
	if m, ok := v.(*omap.Map); ok {
		return m
	}
	return omap.New()
}

func copied(m *omap.Map) *omap.Map {
	out := omap.New()
	for _, k := range m.Keys() {
		out.Set(k, m.Value(k))
	}
	return out
}

func renamedKey(m *omap.Map, from, to string, v any) *omap.Map {
	out := omap.New()
	for _, k := range m.Keys() {
		if k == from {
			out.Set(to, v)
		} else {
			out.Set(k, m.Value(k))
		}
	}
	return out
}

// setRenames adds the declared renames to a rendered field or relation, only
// where there are any, so a schema that renames nothing renders as before.
func setRenames(view *omap.Map, from []string, renamed []schema.ValueRename) {
	if len(from) > 0 {
		view.Set("renamed_from", toAny(from))
	}
	if len(renamed) > 0 {
		view.Set("renamed_values", schema.RenamedValuesMap(renamed))
	}
}
