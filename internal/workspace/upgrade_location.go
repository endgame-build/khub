package workspace

import (
	"errors"
	"io/fs"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

// Location is where a type's entities land.
type Location struct {
	Layout string
	Format string
	Path   string
}

// LocationOf is a resolved type's location, its path templates joined as the
// schema reports print them.
func LocationOf(rt *schema.ResolvedType) Location {
	return Location{Layout: rt.Storage.Layout, Format: rt.Storage.Fmt, Path: rt.StorageShape()}
}

// KeptLocation is a type whose entities stay where the workspace has them
// while the preset ships another location.
type KeptLocation struct {
	Type    string
	Kept    Location
	Shipped Location
}

// locationKeys are the storage keys that say where a type's entities are. They
// mean nothing apart, so upgrade keeps or replaces them together.
var locationKeys = []string{"layout", "format", "path"}

// settleLocations returns the shipped storage document with every type the
// workspace already stores left where it is, at any preset version: the
// entities are there, and a schema that names another place would lose them.
// A type new to the workspace takes the shipped location. A kept path template
// follows the renames names declares (withCurrentNames), and no file moves.
//
// A location the new schema cannot hold refuses the upgrade, because the
// entities would vanish from every read. The policy places nothing, so one that
// does not resolve changes no answer. A workspace whose ontology or storage
// does not resolve holds no location to rely on, so there it is dropped with
// the reason.
func settleLocations(target, khubDir string, merged *flattened, names *schema.ResolvedSchema, declared map[string]bool) (*omap.Map, []Carried, []Dropped, error) {
	own, err := workspaceLocations(target, khubDir)
	if err != nil {
		return nil, nil, nil, err
	}
	for _, t := range own.Keys() {
		if loc, _ := mapIn(own, t); declared[t] {
			own.Set(t, withCurrentNames(loc, names, t))
		}
	}
	doc, kept := placeTypes(merged.Storage, own, declared, nil)
	if len(kept) == 0 {
		return merged.Storage, nil, nil, nil
	}
	holds := func(storage *omap.Map) error {
		_, err := resolveDocs(merged.Ontology, map[string]*omap.Map{"policy.yaml": merged.Policy, "storage.yaml": storage})
		return err
	}
	reason, reliable := holds(doc), true
	if reason == nil {
		return doc, kept, nil, nil
	}
	if _, oldErr := introspect.LoadSchemaAnyVocabulary(osPath(target)); oldErr != nil {
		declared, _, err := declaredSchema(osPath(target), false, oldErr)
		if err != nil {
			return nil, nil, nil, err
		}
		reliable = declared != nil
	}
	if reliable {
		return nil, nil, nil, errs.LocationConflict(reason.Error())
	}
	var types []string
	var dropped []Dropped
	for _, t := range own.Keys() {
		trial := append(slices.Clone(types), t)
		doc, keys := placeTypes(merged.Storage, own, declared, trial)
		reason := holds(doc)
		if reason == nil {
			types = trial
			continue
		}
		for _, k := range keys {
			if k.Type == t {
				dropped = append(dropped, Dropped{k.File, k.Type, k.Key, reason.Error()})
			}
		}
	}
	if len(types) == 0 {
		return merged.Storage, nil, dropped, nil
	}
	doc, kept = placeTypes(merged.Storage, own, declared, types)
	return doc, kept, dropped, nil
}

// workspaceLocations reads each type's location keys from the workspace's
// layer files, leniently: a layer that does not parse says nothing. The files
// merge as the resolver merges them, so a storage block outside storage.yaml
// counts. A declared type with no entry is stored under a directory of its own
// name, and is listed when that directory exists.
func workspaceLocations(target, khubDir string) (*omap.Map, error) {
	entries, out := omap.New(), omap.New()
	var types []string
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		raw, err := fsio.ReadFile(osPath(target), osPath(pyJoin(khubDir, name)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		doc, perr := schema.ParseDoc(name, string(raw))
		if perr != nil {
			continue
		}
		types = append(types, schema.DeclaredTypes(doc)...)
		if storage, ok := mapIn(doc, "storage"); ok {
			for _, t := range storage.Keys() {
				v, _ := storage.Get(t)
				entries.Set(t, v)
			}
		}
	}
	for _, t := range entries.Keys() {
		entry, ok := mapIn(entries, t)
		if !ok {
			continue
		}
		loc := omap.New()
		for _, k := range locationKeys {
			if v, has := entry.Get(k); has {
				loc.Set(k, v)
			}
		}
		if _, has := loc.Get("layout"); has {
			out.Set(t, loc)
		}
	}
	for _, t := range types {
		if _, has := entries.Get(t); has {
			continue
		}
		info, err := fsio.Stat(osPath(target), osPath(pyJoin(target, t)))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			loc := omap.New()
			loc.Set("layout", schema.LayoutFile)
			loc.Set("path", t)
			out.Set(t, loc)
		}
	}
	return out, nil
}

// placeTypes lays the workspace's locations over the shipped storage document
// and lists the keys that differ. only, when set, limits it to those types.
func placeTypes(shipped, own *omap.Map, declared map[string]bool, only []string) (*omap.Map, []Carried) {
	incoming, _ := mapIn(shipped, "storage")
	storage := omap.New()
	if incoming != nil {
		for _, t := range incoming.Keys() {
			v, _ := incoming.Get(t)
			storage.Set(t, v)
		}
	}
	var kept []Carried
	for _, t := range own.Keys() {
		if !declared[t] || (only != nil && !slices.Contains(only, t)) {
			continue
		}
		loc, _ := mapIn(own, t)
		entry, _ := mapIn(storage, t)
		if entry == nil {
			entry = omap.New()
			entry.Set("layout", schema.LayoutFile)
			entry.Set("path", t)
		}
		var moved []string
		for _, k := range locationKeys {
			if !canon.EqualValues(locationValue(entry, k), locationValue(loc, k)) {
				moved = append(moved, k)
			}
		}
		if len(moved) == 0 {
			continue
		}
		out := omap.New()
		for _, k := range entry.Keys() {
			v, _ := entry.Get(k)
			out.Set(k, v)
		}
		for _, k := range moved {
			kept = append(kept, Carried{File: ".khub/" + presets.StorageFile, Type: t, Key: k})
			if v, has := loc.Get(k); has {
				out.Set(k, v)
			} else {
				out.Delete(k)
			}
		}
		// The resolver refuses `template` on a type that reads no body
		// template. The shipped key comes back once the type is md again.
		if !readsTemplate(out) {
			out.Delete("template")
		}
		storage.Set(t, out)
	}
	if len(kept) == 0 {
		return shipped, nil
	}
	result := omap.New()
	for _, k := range shipped.Keys() {
		v, _ := shipped.Get(k)
		result.Set(k, v)
	}
	result.Set("storage", storage)
	return result, kept
}

// locationValue is an entry's value for a location key. An entry without
// `format` stores md.
func locationValue(entry *omap.Map, key string) any {
	v, has := entry.Get(key)
	if key == "format" && !has {
		return "md"
	}
	return v
}

// readsTemplate reports whether a storage entry describes md files.
func readsTemplate(entry *omap.Map) bool {
	layout, _ := entry.Get("layout")
	return layout != schema.LayoutCollection && locationValue(entry, "format") == "md"
}

// keptLocations lists the types resolved stores elsewhere than the preset
// does, in declaration order.
func keptLocations(merged *flattened, resolved *schema.ResolvedSchema) ([]KeptLocation, error) {
	out := []KeptLocation{}
	shipped, err := resolveDocs(merged.Ontology, map[string]*omap.Map{"policy.yaml": merged.Policy, "storage.yaml": merged.Storage})
	if err != nil {
		return nil, err
	}
	for _, name := range shipped.Types.Keys() {
		theirs, _ := shipped.Types.Get(name)
		ours, ok := resolved.Types.Get(name)
		if !ok {
			continue
		}
		if kept, ship := LocationOf(ours), LocationOf(theirs); kept != ship {
			out = append(out, KeptLocation{Type: name, Kept: kept, Shipped: ship})
		}
	}
	return out, nil
}

// MigrateFlags are the `khub layout migrate` flags that move a type from one
// location to another, or nil where that verb cannot: a singleton has no layout
// to change, and a path template is written by hand.
func MigrateFlags(from, to Location) []string {
	if from.Layout == schema.LayoutSingleton || to.Layout == schema.LayoutSingleton || strings.ContainsAny(to.Path, "{}") {
		return nil
	}
	var flags []string
	if from.Layout != to.Layout {
		flags = append(flags, "--layout", to.Layout)
	}
	if from.Format != to.Format {
		flags = append(flags, "--to-format", to.Format)
	}
	if from.Layout != to.Layout || from.Path != to.Path {
		flags = append(flags, "--path", to.Path)
	}
	return flags
}
