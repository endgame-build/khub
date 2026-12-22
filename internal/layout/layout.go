// Package layout changes a type's storage layout and format on a live
// corpus — `khub layout migrate`. Per-type `layout`/`format`/`path` is
// config in .khub/storage.yaml; this is the verb that moves the entities
// with it, so file → collection, md → json or folder → file is one planned,
// validated, journaled change instead of a hand-run of git mv and a schema
// edit that leave `check` to find what went wrong.
//
// The shape follows bwrb's `identity migrate`: the whole set is validated
// before anything is written, a dry run is the default, and the execution
// runs under the workspace lock through the same journaled publication
// `khub upgrade` uses (workspace.PublishChanges), so a failure restores the
// tree and a crash leaves a journal to read.
//
// Everything here is schema-generic: the renderers read the resolved type's
// storage and attributes, and the destination config is checked by resolving
// it, so every rule the schema already enforces (the layout × format matrix,
// overlapping paths, control paths, device names) applies to a migration
// without a second copy of it.
package layout

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/integrity"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/trust"
	"github.com/endgame-build/khub/internal/values"
	"github.com/endgame-build/khub/internal/workspace"
)

// Storage is one type's storage config as the plan reports it. Path is the
// workspace-relative directory or file (a templated type lists its templates,
// joined by ", ").
type Storage struct {
	Layout string
	Format string
	Path   string
}

// Target is what the caller asked for. An empty Layout or Format keeps the
// type's current value; an empty Path derives the destination from the
// current one (see derivePath).
type Target struct {
	Layout string
	Format string
	Path   string
}

// Options controls execution. Without Execute the plan is computed and
// nothing is written or locked. Now is the clock `check` judges expiry by
// when the plan compares the candidate's findings with the live tree's.
// Tails runs after a real migration has published, still under the workspace
// lock, so the index tail sees the tree the migration committed; the callee
// must use reindex.ReindexHeld, because fsio.Locked is not re-entrant. Tails
// are non-fatal.
type Options struct {
	Execute bool
	Now     time.Time
	Tails   func(root string)
}

// Plan is what a migration will do, or did. Create, Rewrite and Remove are
// workspace-relative slash paths in entity order: files the plan writes that
// do not exist, files it overwrites (an existing destination holding the
// same bytes, or an empty collection file), and the entity files it removes.
// Rewritten lists the sources whose bytes a format change does not
// reproduce on the way back — hand comments, quoting, block or flow style,
// CRLF, blank space around a body — so the operator decides before --execute.
// DeadLinks lists the body links that name a file today and nothing after the
// move. StaleReset counts the undated entities whose git-derived date the move
// resets. StorageYAML reports that .khub/storage.yaml is rewritten (always,
// once a plan exists; a plan that would change nothing is refused).
type Plan struct {
	Type        string
	From        Storage
	To          Storage
	Entities    int
	Create      []string
	Rewrite     []string
	Remove      []string
	Rewritten   []string
	DeadLinks   []DeadLink
	StaleReset  int
	StorageYAML bool
	Executed    bool

	changes  []workspace.FileChange
	dirs     []string
	emptied  []string // directories to drop once they hold nothing, deepest first
	entities []index.Node
}

// DeadLink is one relative link in an entity's body that the move breaks. ID
// names the entity holding it, Link is the destination as written.
type DeadLink struct {
	ID   string
	Link string
}

// Journal is the recovery journal a migration publishes under.
var Journal = workspace.Journal{Prefix: "migrate-", Noun: "Migration", Code: "migrate_recovery_failed"}

// StorageYAML is the layer file a migration rewrites.
const StorageYAML = ".khub/storage.yaml"

// Migrate plans, and with opt.Execute performs, the move of typeName's
// entities to target. A real run recomputes the plan under the workspace lock
// — the dry run's plan is a preview, never the input of the write.
func Migrate(root, typeName string, target Target, opt Options) (*Plan, error) {
	if !opt.Execute {
		return plan(root, typeName, target, opt.Now)
	}
	return fsio.Locked(root, func() (*Plan, error) {
		p, err := plan(root, typeName, target, opt.Now)
		if err != nil {
			return nil, err
		}
		modes := createdModes(p.changes)
		if err := workspace.PublishChanges(root, p.changes, p.dirs, Journal); err != nil {
			return nil, err
		}
		// ponytail: a crash between publication and here leaves the new files
		// at the default mode; the journal is already gone by then.
		for _, c := range modes {
			if err := fsio.ChmodIn(root, filepath.Join(root, c.Path), c.After.Mode); err != nil {
				return nil, err
			}
		}
		p.Executed = true
		dropEmptied(root, p.emptied)
		if opt.Tails != nil {
			opt.Tails(root)
		}
		return p, nil
	})
}

// Row is one line of `khub layout`: a type and where its bytes land.
type Row struct {
	Type string
	Storage
}

// Show lists every declared type's storage, in declaration order.
func Show(root string) ([]Row, error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	rows := make([]Row, 0, resolved.Types.Len())
	for _, name := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(name)
		rows = append(rows, Row{Type: name, Storage: describe(rtype)})
	}
	return rows, nil
}

// describe is the type's storage as the plan and the table report it.
func describe(rtype *schema.ResolvedType) Storage {
	return Storage{Layout: rtype.Storage.Layout, Format: rtype.Storage.Fmt, Path: rtype.StorageShape()}
}

// Layouts and Formats are the values --layout and --to-format take, in the
// order a refusal and TAB completion list them.
var (
	Layouts = []string{schema.LayoutFile, schema.LayoutFolder, schema.LayoutCollection}
	Formats = []string{"md", "json", "yaml", "jsonl"}
)

func plan(root, typeName string, target Target, now time.Time) (*Plan, error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	if err := refuseJournal(root); err != nil {
		return nil, err
	}
	rtype, ok := resolved.Types.Get(typeName)
	if !ok {
		return nil, workspace.UnknownType(root, typeName, resolved.Types.Keys())
	}
	from := describe(rtype)
	if rtype.Storage.Layout == schema.LayoutSingleton {
		return nil, errs.New("migrate_singleton", fmt.Sprintf(
			"'%s' is a singleton: one fixed file at %s, which has no layout to migrate. "+
				"Move the file by hand and edit storage.%s.path", typeName, from.Path, typeName))
	}
	to, err := resolveTarget(rtype, target)
	if err != nil {
		return nil, err
	}
	if to == from {
		return nil, errs.New("migrate_unchanged", fmt.Sprintf(
			"'%s' is already stored as %s/%s at %s; pass --layout, --to-format or --path for a different destination",
			typeName, to.Layout, to.Format, to.Path))
	}
	if to.Layout != schema.LayoutCollection {
		// A directory layout needs a directory: a file at --path is as much
		// "already there" as a collection file would be.
		if info, serr := fsio.Stat(root, filepath.Join(root, filepath.FromSlash(to.Path))); serr == nil && !info.IsDir() {
			return nil, errs.New("migrate_target_exists", fmt.Sprintf(
				"Refusing to migrate '%s': %s is a file, and a %s layout needs a directory there. "+
					"Move it away, or choose another --path", typeName, to.Path, to.Layout))
		} else if serr != nil && !errors.Is(serr, fs.ErrNotExist) {
			return nil, serr
		}
	}
	idx, err := index.BuildWithBodies(root, resolved)
	if err != nil {
		return nil, err
	}
	if err := refuseUnclean(rtype, idx); err != nil {
		return nil, err
	}
	p := &Plan{Type: typeName, From: from, To: to, Create: []string{}, Rewrite: []string{}, Remove: []string{}, Rewritten: []string{}, DeadLinks: []DeadLink{}, StorageYAML: true}
	for _, node := range idx.Order {
		if node.Type == typeName {
			p.entities = append(p.entities, node)
		}
	}
	p.Entities = len(p.entities)
	perItem := from.Layout != schema.LayoutCollection
	// A move that keeps the format copies each file's bytes: a hand comment
	// survives and git pairs the rename.
	verbatim := perItem && to.Layout != schema.LayoutCollection && from.Format == to.Format

	// Every entity, read at the edit altitude (the round-trip load, so a
	// value reaches the new file exactly as `edit` would have seen it), then
	// rendered under the destination.
	rows := omap.New() // the destination collection, in entity order
	var creates []workspace.FileChange
	var lossy []string
	removed := map[string]bool{}
	var collMode fs.FileMode // the narrowest source mode, for a new collection file
	for _, node := range p.entities {
		meta, body, before, rel, err := readSource(root, rtype, idx, node)
		if err != nil {
			return nil, err
		}
		if rel != "" && !removed[rel] {
			removed[rel] = true
			p.Remove = append(p.Remove, rel)
			p.changes = append(p.changes, workspace.FileChange{Path: filepath.FromSlash(rel), Before: before})
			p.emptied = appendEmptied(p.emptied, rel, rtype)
			if !perItem && rewritesCollection(before.Data, from.Format) {
				p.Rewritten = append(p.Rewritten, rel)
			}
		}
		if collMode == 0 {
			collMode = before.Mode
		}
		collMode &= before.Mode
		if perItem && absent(meta, "updated") {
			p.StaleReset++
		}
		if to.Layout != schema.LayoutCollection && schema.ReservedDeviceName(node.Slug) {
			return nil, errs.New("migrate_lossy", fmt.Sprintf(
				"'%s/%s' cannot become a %s: '%s' is a reserved device name on Windows, so no file or folder may carry it",
				typeName, node.Slug, to.Layout, node.Slug))
		}
		if verbatim {
			change, err := destination(root, rtype, destRel(to, node.Slug), before.Data, to, before.Mode)
			if err != nil {
				return nil, err
			}
			creates = append(creates, change)
			continue
		}
		if perItem {
			// The graph, get, query and validate read this file at the scan
			// altitude (YAML 1.1 for md); the migration re-emits what the edit
			// altitude (1.2) read. A value the two disagree on would change
			// silently on the way through — name it instead.
			lossy = append(lossy, altitudeDiffs(node, idx.Meta[node], meta)...)
			rendered, rerr := canon.Render(meta, body, from.Format)
			rewritten := rerr == nil && rendered != string(before.Data)
			if from.Format == "md" && to.Format != "md" {
				carried := graphBody(body)
				rewritten = rewritten || carried != body
				body = carried
			}
			if rewritten {
				p.Rewritten = append(p.Rewritten, rel)
			}
		}
		if textual(to.Format) {
			lossy = append(lossy, unrepresentable(node, meta, to.Format)...)
		}
		meta = reshape(rtype, node.Slug, meta, from, to, &lossy)
		if to.Layout == schema.LayoutCollection {
			if body != "" {
				meta.Set("body", body)
			}
			rows.Set(node.Slug, meta)
			continue
		}
		text, err := canon.Render(meta, body, to.Format)
		if err != nil {
			return nil, err
		}
		change, err := destination(root, rtype, destRel(to, node.Slug), []byte(text), to, before.Mode)
		if err != nil {
			return nil, err
		}
		creates = append(creates, change)
	}
	if len(lossy) > 0 {
		return nil, errs.New("migrate_lossy", fmt.Sprintf(
			"Refusing to migrate '%s': %d value(s) would not survive the move — %s. "+
				"Quote or rewrite each one first (`khub edit`), then migrate",
			typeName, len(lossy), strings.Join(lossy, "; ")))
	}
	if to.Layout == schema.LayoutCollection {
		text, err := canon.DumpCollection(rows, to.Format)
		if err != nil {
			return nil, err
		}
		change, err := destination(root, rtype, to.Path, []byte(text), to, collMode)
		if err != nil {
			return nil, err
		}
		creates = append(creates, change)
	}
	// Destinations first, the schema next, the sources last: an interrupted
	// run read under the old schema still sees every entity, and one read
	// under the new schema sees the moved ones (and, until the journal is
	// dealt with, the sources that were not yet removed).
	for _, c := range creates {
		rel := filepath.ToSlash(c.Path)
		if c.Before == nil {
			p.Create = append(p.Create, rel)
		} else {
			p.Rewrite = append(p.Rewrite, rel)
		}
	}
	for _, c := range creates {
		p.dirs = newDirs(root, p.dirs, filepath.Dir(c.Path))
	}
	storageChange, err := storageEntry(root, typeName, to)
	if err != nil {
		return nil, err
	}
	p.changes = append(append(creates, storageChange), p.changes...)
	if err := validateCandidate(root, resolved, idx, p, now); err != nil {
		return nil, err
	}
	return p, nil
}

// refuseJournal refuses to plan while an earlier migration's journal holds
// a manifest: that run published something before it stopped, and a plan
// over its half-moved tree would read the leftovers as the type's state.
func refuseJournal(root string) error {
	journals, _ := filepath.Glob(filepath.Join(root, ".khub", "generated", Journal.Prefix+"*", "manifest.yaml"))
	if len(journals) == 0 {
		return nil
	}
	sort.Strings(journals)
	dir, _ := filepath.Rel(root, filepath.Dir(journals[0]))
	return errs.New("migrate_journal_present", fmt.Sprintf(
		"Refusing to plan a migration: an earlier run left its journal at %s (manifest.yaml lists the originals and "+
			"replacements it staged). Restore or finish that move by hand, then remove the directory", filepath.ToSlash(dir)))
}

// rewritesCollection reports a collection file whose bytes a format change
// does not reproduce on the way back: comments, quoting, style.
func rewritesCollection(data []byte, format string) bool {
	rows, err := canon.LoadCollection(canon.NormalizeNewlines(string(data)), format)
	if err != nil {
		return true
	}
	text, err := canon.DumpCollection(rows, format)
	return err != nil || text != string(data)
}

// graphBody is an md body as a format that keeps every byte must store it for
// the graph to read what it reads today. The scan drops the blank space around
// an md body and keeps it in json, yaml and a row, where it would change the
// revision a review recorded. The leading blank lines and the last line's
// trailing blanks go; the final newlines stay, since no revision counts them.
// An indented first line keeps its indentation, which is Markdown.
func graphBody(body string) string {
	text := strings.TrimRight(body, "\n")
	if text == strings.TrimSpace(body) {
		return body
	}
	end := body[len(text):]
	text = strings.TrimRightFunc(text, unicode.IsSpace)
	for {
		line, rest, more := strings.Cut(text, "\n")
		if !more || strings.TrimSpace(line) != "" {
			return text + end
		}
		text = rest
	}
}

// absent is `meta.get(key) is None`, as `stale` reads it.
func absent(meta *omap.Map, key string) bool {
	v, _ := meta.Get(key)
	return v == nil
}

// altitudeDiffs names every field the scan (YAML 1.1 for md) and the editor
// (1.2) read as different values: `010` is 8 to one and 10 to the other,
// `yes` a bool and a string, `1e3` a string and a float, `1:30` a number
// and a string.
func altitudeDiffs(node index.Node, scan, edit *omap.Map) []string {
	var out []string
	seen := map[string]bool{}
	for _, keys := range [][]string{edit.Keys(), scan.Keys()} {
		for _, k := range keys {
			if seen[k] {
				continue
			}
			seen[k] = true
			sv, _ := scan.Get(k)
			ev, _ := edit.Get(k)
			if !canon.EqualValues(sv, ev) {
				out = append(out, fmt.Sprintf("%s: %s reads %s to the graph (YAML 1.1) but %s to the editor (YAML 1.2)",
					node.ID(), k, repr(sv), repr(ev)))
			}
		}
	}
	return out
}

// unrepresentable names every value a json document cannot carry: an
// infinite or NaN float, at any depth.
func unrepresentable(node index.Node, meta *omap.Map, format string) []string {
	var out []string
	var walk func(at string, v any)
	walk = func(at string, v any) {
		switch x := v.(type) {
		case float64:
			if math.IsInf(x, 0) || math.IsNaN(x) {
				out = append(out, fmt.Sprintf("%s: %s is %s, which %s cannot carry", node.ID(), at, repr(x), format))
			}
		case *omap.Map:
			for _, k := range x.Keys() {
				kv, _ := x.Get(k)
				walk(at+"."+k, kv)
			}
		case []any:
			for i, it := range x {
				walk(fmt.Sprintf("%s[%d]", at, i), it)
			}
		}
	}
	for _, k := range meta.Keys() {
		v, _ := meta.Get(k)
		walk(k, v)
	}
	return out
}

// repr renders a value for a refusal: strings quoted so a string and the
// number it spells stay apart, everything else as the CLI prints it.
func repr(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return "'" + x + "'"
	case bool:
		if x {
			return "true"
		}
		return "false"
	case float64:
		if math.IsInf(x, 1) {
			return ".inf"
		}
		if math.IsInf(x, -1) {
			return "-.inf"
		}
		if math.IsNaN(x) {
			return ".nan"
		}
		return canon.PyFloatRepr(x)
	case []any, *omap.Map:
		doc, err := canon.EncodeCLI(x)
		if err != nil {
			return values.Str(x)
		}
		return doc
	}
	return values.Str(v)
}

// resolveTarget is the destination storage: the caller's values over the
// type's current ones, with the derived path, checked against what a layout
// can carry before the resolver sees it so the refusal names the flag.
func resolveTarget(rtype *schema.ResolvedType, target Target) (Storage, error) {
	to := Storage{Layout: rtype.Storage.Layout, Format: rtype.Storage.Fmt}
	if target.Layout != "" {
		if !slices.Contains(Layouts, target.Layout) {
			e := errs.New("migrate_target", fmt.Sprintf(
				"--layout must be one of %s, got '%s'", strings.Join(Layouts, ", "), target.Layout))
			e.Expected, e.Suggestion = Layouts, errs.Nearest(target.Layout, Layouts)
			return to, e
		}
		to.Layout = target.Layout
	}
	if target.Format != "" {
		if !slices.Contains(Formats, target.Format) {
			e := errs.New("migrate_target", fmt.Sprintf(
				"--to-format must be one of %s, got '%s'", strings.Join(Formats, ", "), target.Format))
			e.Expected, e.Suggestion = Formats, errs.Nearest(target.Format, Formats)
			return to, e
		}
		to.Format = target.Format
	}
	if to.Layout == schema.LayoutCollection && !canon.Collection[to.Format] {
		return to, errs.New("migrate_target", fmt.Sprintf(
			"A collection stores json, jsonl or yaml rows, not %s; pass --to-format", to.Format))
	}
	if to.Layout != schema.LayoutCollection && !canon.PerItem[to.Format] {
		return to, errs.New("migrate_target", fmt.Sprintf(
			"A %s layout stores md, json or yaml files; %s is a collection format", to.Layout, to.Format))
	}
	if target.Path != "" {
		if schema.IsPathTemplate(target.Path) {
			return to, errs.New("migrate_target", fmt.Sprintf(
				"--path '%s' is a path template; a migration writes a plain directory or file. "+
					"Set a template by hand in %s after migrating", target.Path, StorageYAML))
		}
		to.Path = cleanPath(target.Path)
		if !filepath.IsLocal(filepath.FromSlash(to.Path)) {
			return to, errs.New("migrate_target", fmt.Sprintf(
				"--path '%s' leaves the workspace; a storage path is workspace-relative", target.Path))
		}
		if to.Layout == schema.LayoutCollection && strings.TrimPrefix(path.Ext(to.Path), ".") != to.Format {
			return to, errs.New("migrate_target", fmt.Sprintf(
				"--path '%s' must end in .%s: a collection file's extension names its format", target.Path, to.Format))
		}
	} else {
		if rtype.Templated() && to.Layout != schema.LayoutCollection {
			return to, errs.New("migrate_target", fmt.Sprintf(
				"'%s' stores its entities by path template (%s), which a migration cannot rewrite in place; "+
					"pass --path <directory> for a plain %s layout, or --layout collection",
				rtype.Name, rtype.StorageShape(), to.Layout))
		}
		to.Path = derivePath(rtype, to)
	}
	return to, nil
}

// derivePath keeps the type where it is: a directory layout keeps its
// directory, a collection becomes `<directory>.<format>`, and a collection
// unpacked into a directory drops its extension.
func derivePath(rtype *schema.ResolvedType, to Storage) string {
	base := rtype.StorageRelpath()
	if rtype.Storage.Layout == schema.LayoutCollection {
		base = strings.TrimSuffix(base, path.Ext(base))
	}
	if to.Layout == schema.LayoutCollection {
		return base + "." + to.Format
	}
	return base
}

// cleanPath is the caller's --path as the schema will store it: slash
// separated, cleaned, no `./` prefix. Escapes and control paths are left for
// the resolver, whose refusal names them.
func cleanPath(p string) string {
	return path.Clean(strings.TrimPrefix(filepath.ToSlash(p), "./"))
}

// refuseUnclean refuses a type whose storage holds what is not an entity of
// it: a malformed file, a stray (a file or row whose `type` disagrees), or a
// templated duplicate. A migration moves the type's entities and nothing
// else, and silently leaving those behind — or losing a stray row with the
// collection file — is the failure `check` exists to report first.
func refuseUnclean(rtype *schema.ResolvedType, idx *index.Index) error {
	var bad []string
	for _, rel := range idx.Malformed {
		if inRoots(rtype, rel) {
			bad = append(bad, rel+" (malformed)")
		}
	}
	for node := range index.StrayNodes(idx) {
		if node.Type == rtype.Name {
			loc := idx.Paths[node]
			if loc == "" {
				loc = rtype.CollectionRelpath() + "#" + node.Slug
			}
			bad = append(bad, loc+" (stray)")
		}
	}
	for _, d := range idx.Duplicates {
		if d.Type == rtype.Name {
			bad = append(bad, d.Path+" (duplicate)")
		}
	}
	if len(bad) == 0 {
		return nil
	}
	sort.Strings(bad)
	return errs.New("migrate_unclean", fmt.Sprintf(
		"Refusing to migrate '%s': %d file(s) or row(s) in its storage are not entities of it — %s. "+
			"Fix them first; `khub check` reports each", rtype.Name, len(bad), strings.Join(bad, ", ")))
}

func inRoots(rtype *schema.ResolvedType, rel string) bool {
	for _, sp := range rtype.StorageRoots() {
		if rel == sp || strings.HasPrefix(rel, sp+"/") {
			return true
		}
	}
	return false
}

// readSource is one entity at the edit altitude: its meta and body, and for
// a file its staged state and workspace-relative path ("" for a row).
func readSource(root string, rtype *schema.ResolvedType, idx *index.Index, node index.Node) (*omap.Map, string, *workspace.FileState, string, error) {
	if rtype.Storage.Layout == schema.LayoutCollection {
		rows := idx.Collections[node.Type]
		rowAny, _ := rows.Get(node.Slug)
		row, _ := rowAny.(*omap.Map)
		if row == nil {
			return nil, "", nil, "", errs.LookupError(node.ID())
		}
		meta, body, err := canon.SplitRow(row, rtype.Storage.Fmt)
		if err != nil {
			return nil, "", nil, "", err
		}
		rel := rtype.CollectionRelpath()
		before, err := workspace.ReadFileState(root, filepath.FromSlash(rel))
		if err != nil {
			return nil, "", nil, "", err
		}
		return meta, body, before, rel, nil
	}
	rel := idx.Paths[node]
	before, err := workspace.ReadFileState(root, filepath.FromSlash(rel))
	if err != nil {
		return nil, "", nil, "", err
	}
	if before == nil {
		return nil, "", nil, "", errs.LookupError(node.ID())
	}
	meta, body, err := canon.ReadDoc(canon.NormalizeNewlines(string(before.Data)), rtype.Storage.Fmt)
	if err != nil {
		return nil, "", nil, "", errs.New("migrate_unclean", fmt.Sprintf(
			"Refusing to migrate '%s': %s cannot be round-tripped (%s)", rtype.Name, rel, err.Error()))
	}
	return meta, body, before, rel, nil
}

// reshape is the entity's meta as the destination stores it: `type` opens a
// file and leaves a row (the collection's binding supplies it); a row's
// redundant `slug` goes; a value the destination cannot carry is named in
// lossy; and a declared date or datetime read back from json's strings
// becomes a date again on the way to md or yaml (restoreInstants), so a round
// trip reproduces the file it started from. Nothing else moves: `status`,
// `generated`, `verified` and every other base field cross as they are, since
// a migration is not a write that stamps.
func reshape(rtype *schema.ResolvedType, slug string, meta *omap.Map, from, to Storage, lossy *[]string) *omap.Map {
	out := omap.New()
	if to.Layout != schema.LayoutCollection {
		if _, has := meta.Get("type"); !has {
			out.Set("type", rtype.Name)
		}
	}
	for _, k := range meta.Keys() {
		v, _ := meta.Get(k)
		switch {
		case k == "type" && to.Layout == schema.LayoutCollection:
			continue
		case k == "slug" && to.Layout == schema.LayoutCollection:
			if s, ok := v.(string); ok && s == slug {
				continue // redundant with the row key; dropped, never restored
			}
			*lossy = append(*lossy, fmt.Sprintf(
				"%s/%s: slug is %s, which disagrees with the slug a collection row is keyed by", rtype.Name, slug, repr(v)))
		case k == "body" && to.Format != "md":
			*lossy = append(*lossy, fmt.Sprintf(
				"%s/%s: body is a frontmatter field, and the prose channel of a %s entity", rtype.Name, slug, to.Format))
		}
		out.Set(k, v)
	}
	if textual(from.Format) && !textual(to.Format) {
		for _, name := range rtype.Attributes.Keys() {
			attr, _ := rtype.Attributes.Get(name)
			if v, has := out.Get(name); has {
				out.Set(name, restoreInstants(attr, v))
			}
		}
		if v, has := out.Get(trust.LensKey); has {
			out.Set(trust.LensKey, restoreInstants(lensEvents, v))
		}
	}
	return out
}

// lensEvents is the shape `khub review --record` gives trust.LensKey, which no
// schema declares.
var lensEvents = func() *schema.ResolvedAttribute {
	fields := schema.NewOrdered[*schema.ResolvedAttribute]()
	fields.Set("at", &schema.ResolvedAttribute{Name: "at", BaseType: "datetime"})
	event := &schema.ResolvedAttribute{BaseType: "object", Fields: fields}
	return &schema.ResolvedAttribute{Name: trust.LensKey, BaseType: "list", Items: event}
}()

// restoreInstants is v with every string a declared `date` or `datetime`
// attribute holds — at the top, inside an object's fields, or in a list's
// items — read back as the scalar an md or yaml file stores: json carries
// `created: "2026-01-15"` and `generated.at: "2026-01-14T23:00:00Z"` as
// strings, and the way back gives them their plain spelling, as `add` writes
// them. Only a string both altitudes read as that scalar is restored, so the
// graph reads the same value before and after; anything else stays a string.
func restoreInstants(attr *schema.ResolvedAttribute, v any) any {
	switch attr.BaseType {
	case "date", "datetime":
		s, isStr := v.(string)
		if !isStr {
			return v
		}
		edit := canon.ResolvePlainScalarMode(s, canon.Mode12)
		if !canon.EqualValues(edit, canon.ResolvePlainScalarMode(s, canon.Mode11)) {
			return v
		}
		switch edit.(type) {
		case canon.Date:
			if attr.BaseType == "date" {
				return edit
			}
		case canon.DateTime:
			if attr.BaseType == "datetime" {
				return edit
			}
		}
		return v
	case "object":
		m, ok := v.(*omap.Map)
		if !ok || attr.Fields == nil {
			return v
		}
		for _, name := range attr.Fields.Keys() {
			field, _ := attr.Fields.Get(name)
			if fv, has := m.Get(name); has {
				m.Set(name, restoreInstants(field, fv))
			}
		}
		return m
	case "list":
		items, ok := v.([]any)
		if !ok || attr.Items == nil {
			return v
		}
		for i := range items {
			items[i] = restoreInstants(attr.Items, items[i])
		}
		return items
	}
	return v
}

// textual reports a format that carries dates as strings.
func textual(format string) bool { return format == "json" || format == "jsonl" }

// destRel is the file one entity lands in under to.
func destRel(to Storage, slug string) string {
	switch to.Layout {
	case schema.LayoutFolder:
		return to.Path + "/" + slug + "/_index." + to.Format
	case schema.LayoutCollection:
		return to.Path
	}
	return to.Path + "/" + slug + "." + to.Format
}

// destination is the change that writes data at rel. A path that exists is
// taken only when it already holds these bytes or is an empty collection
// file; anything else is refused, since a migration never overwrites what it
// did not produce. An ignored path is refused too: no scan would read it back.
// A new file takes mode, the permissions of the source it is made from.
func destination(root string, rtype *schema.ResolvedType, rel string, data []byte, to Storage, mode fs.FileMode) (workspace.FileChange, error) {
	if ignore := currentIgnore(root); ignore.Ignored(rel, false) {
		return workspace.FileChange{}, errs.New("migrate_target", fmt.Sprintf(
			"Refusing to migrate '%s' to %s: .khub/ignore excludes that path, so no scan would read it; "+
				"remove the pattern or choose another --path", rtype.Name, rel))
	}
	existing, err := workspace.ReadFileState(root, filepath.FromSlash(rel))
	if err != nil {
		return workspace.FileChange{}, err
	}
	change := workspace.FileChange{Path: filepath.FromSlash(rel), After: &workspace.FileState{Data: data, Mode: mode}}
	if existing == nil {
		return change, nil
	}
	empty := false
	if to.Layout == schema.LayoutCollection && rel == to.Path {
		rows, lerr := canon.LoadCollection(canon.NormalizeNewlines(string(existing.Data)), to.Format)
		empty = lerr == nil && rows.Len() == 0
	}
	if !bytes.Equal(existing.Data, data) && !empty {
		return workspace.FileChange{}, errs.New("migrate_target_exists", fmt.Sprintf(
			"Refusing to migrate '%s': %s exists and is not what the migration would write. "+
				"Move it away, or choose another --path", rtype.Name, rel))
	}
	change.Before = existing
	change.After.Mode = existing.Mode
	return change, nil
}

// createdModes is the files a plan creates, other than storage.yaml, with the
// modes their sources had. Publication creates files at the default mode, so
// these are set once it has committed. A file with no source (the empty
// collection of a type with no entities) carries mode 0 and keeps the default.
func createdModes(changes []workspace.FileChange) []workspace.FileChange {
	var out []workspace.FileChange
	for _, c := range changes {
		if c.Before == nil && c.After != nil && c.After.Mode != 0 && c.Path != filepath.FromSlash(StorageYAML) {
			out = append(out, workspace.FileChange{Path: c.Path, After: &workspace.FileState{Mode: c.After.Mode}})
		}
	}
	return out
}

// currentIgnore reads the workspace's ignore list; an unreadable one ignores
// nothing here, since the scan that produced the plan already refused it.
func currentIgnore(root string) *schema.IgnoreList {
	l, err := schema.LoadIgnore(root)
	if err != nil {
		return nil
	}
	return l
}

// newDirs appends the directories dir needs that the live tree lacks,
// shallowest first, once each.
func newDirs(root string, dirs []string, dir string) []string {
	var missing []string
	for d := dir; d != "." && d != "" && d != string(filepath.Separator); d = filepath.Dir(d) {
		if _, err := fsio.Stat(root, filepath.Join(root, d)); err == nil {
			break
		}
		missing = append(missing, d)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if !slices.Contains(dirs, missing[i]) {
			dirs = append(dirs, missing[i])
		}
	}
	return dirs
}

// appendEmptied records the directories a removed file may leave empty, up
// to and including the type's storage root, deepest first.
func appendEmptied(emptied []string, rel string, rtype *schema.ResolvedType) []string {
	for d := path.Dir(rel); d != "." && d != "/"; d = path.Dir(d) {
		if !slices.Contains(emptied, d) {
			emptied = append(emptied, d)
		}
		if !inRoots(rtype, d) || slices.Contains(rtype.StorageRoots(), d) {
			break
		}
	}
	return emptied
}

// dropEmptied removes the directories a migration emptied. A directory that
// still holds something stays, as does one that cannot be removed: nothing
// here is part of the contract the journal covers.
func dropEmptied(root string, emptied []string) {
	sort.Slice(emptied, func(i, j int) bool { return len(emptied[i]) > len(emptied[j]) })
	for _, d := range emptied {
		_ = fsio.Remove(root, filepath.Join(root, filepath.FromSlash(d)), false)
	}
}

// storageEntry is the change that records the destination in storage.yaml:
// the type's entry opens with layout, format and path (format written when
// the destination is off the md default, or kept when the entry spelled md),
// keeps its other keys after them, and the file keeps every other byte
// through canon.SpliceEntry. A CRLF file is spliced as LF and given its line
// ending back. A document the splice cannot address is re-emitted whole
// behind its leading comment lines.
func storageEntry(root, typeName string, to Storage) (workspace.FileChange, error) {
	rel := filepath.FromSlash(StorageYAML)
	before, err := workspace.ReadFileState(root, rel)
	if err != nil {
		return workspace.FileChange{}, err
	}
	raw := ""
	if before != nil {
		raw = string(before.Data)
	}
	crlf := strings.Contains(raw, "\r\n")
	raw = canon.NormalizeNewlines(raw)
	doc, nonMap, err := canon.LoadDocMap(raw, canon.Mode12)
	if err != nil {
		return workspace.FileChange{}, errs.New("schema_error", fmt.Sprintf("Cannot parse schema %s: %s", StorageYAML, err.Error()))
	}
	if nonMap != nil {
		return workspace.FileChange{}, errs.New("schema_error", fmt.Sprintf("Cannot parse schema %s: the document is not a mapping", StorageYAML))
	}
	var current *omap.Map
	storage, _ := doc.Get("storage")
	if sm, ok := storage.(*omap.Map); ok {
		if ev, has := sm.Get(typeName); has {
			current, _ = ev.(*omap.Map)
		}
	}
	entry := omap.New()
	entry.Set("layout", to.Layout)
	// md is the default: it is written only where the entry already spelled
	// it, so a round trip through another format restores the entry.
	declaredMD := false
	if current != nil {
		f, _ := current.Get("format")
		declaredMD = f == "md"
	}
	if declaredMD || to.Format != "md" {
		entry.Set("format", to.Format)
	}
	entry.Set("path", to.Path)
	if current != nil {
		for _, k := range current.Keys() {
			if k == "layout" || k == "format" || k == "path" {
				continue
			}
			v, _ := current.Get(k)
			entry.Set(k, v)
		}
	}
	out, err := canon.SpliceEntry([]byte(raw), []string{"storage", typeName}, entry, canon.Mode12)
	if errors.Is(err, canon.ErrNoSplice) {
		sm, _ := storage.(*omap.Map)
		if sm == nil {
			sm = omap.New()
			doc.Set("storage", sm)
		}
		sm.Set(typeName, entry)
		text, derr := canon.DumpWide(doc)
		if derr != nil {
			return workspace.FileChange{}, derr
		}
		out = []byte(leadingComments(raw) + text)
	} else if err != nil {
		return workspace.FileChange{}, err
	}
	if crlf {
		out = []byte(strings.ReplaceAll(string(out), "\n", "\r\n"))
	}
	after := &workspace.FileState{Data: out, Mode: 0o644}
	if before != nil {
		after.Mode = before.Mode
	}
	return workspace.FileChange{Path: rel, Before: before, After: after}, nil
}

// leadingComments is the comment and blank lines a document opens with — the
// layer provenance header a whole-document re-emit must keep.
func leadingComments(text string) string {
	var b strings.Builder
	for _, line := range strings.SplitAfter(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			break
		}
		b.WriteString(line)
	}
	return b.String()
}

// validateCandidate applies the plan to a copy of the workspace and holds it
// to the contract the live one meets: the schema resolves, every entity of
// the type re-parses under the new storage as the same set of nodes,
// `validate` reports no error it did not already report, `check` gains no
// finding in a bucket that fails it, and every review that counts still does.
// Resolver refusals pass through as they are; the rest is migrate_invalid,
// migrate_check for a finding, or migrate_lossy for a review. The links the
// move breaks are listed in the plan and refuse nothing. live is the index of
// the workspace at root, built with bodies.
func validateCandidate(root string, resolved *schema.ResolvedSchema, live *index.Index, p *Plan, now time.Time) error {
	cand, _, _, cleanup, err := workspace.Candidate(root, resolved)
	if err != nil {
		return err
	}
	defer cleanup()
	for _, c := range p.changes {
		target := filepath.Join(cand, c.Path)
		if c.After == nil {
			if err := os.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o777); err != nil {
			return err
		}
		if err := os.WriteFile(target, c.After.Data, 0o666); err != nil {
			return err
		}
	}
	dropEmptied(cand, p.emptied)
	after, err := introspect.LoadSchema(cand)
	if err != nil {
		return err
	}
	rtype, _ := after.Types.Get(p.Type)
	idx, err := index.BuildWithBodies(cand, after)
	if err != nil {
		return err
	}
	invalid := func(detail string) error {
		return errs.New("migrate_invalid", fmt.Sprintf(
			"Refusing to migrate '%s': under the new storage %s", p.Type, detail))
	}
	for _, rel := range idx.Malformed {
		if inRoots(rtype, rel) {
			return invalid(fmt.Sprintf("%s does not parse", rel))
		}
	}
	strays := index.StrayNodes(idx)
	var got []string
	for _, node := range idx.Order {
		if node.Type == p.Type && !strays[node] {
			got = append(got, node.Slug)
		}
	}
	want := make([]string, 0, len(p.entities))
	for _, node := range p.entities {
		want = append(want, node.Slug)
	}
	sort.Strings(got)
	sort.Strings(want)
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		return invalid(fmt.Sprintf("the scan finds %d entities where %d were migrated", len(got), len(want)))
	}
	if err := refuseLapsedReviews(resolved, live, after, idx, p); err != nil {
		return err
	}
	p.DeadLinks = brokenLinks(root, resolved, live, cand, after, idx)
	liveReport, err := integrity.Validate(root, nil, false)
	if err != nil {
		return err
	}
	candReport, err := integrity.Validate(cand, nil, false)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, e := range liveReport.Errors {
		known[e.ID()+"\x00"+e.Field+"\x00"+e.Reason] = true
	}
	var fresh []string
	for _, e := range candReport.Errors {
		if !known[e.ID()+"\x00"+e.Field+"\x00"+e.Reason] {
			fresh = append(fresh, fmt.Sprintf("%s: %s: %s", e.ID(), e.Field, e.Reason))
		}
	}
	if len(fresh) > 0 {
		return invalid(fmt.Sprintf("`khub validate` would report %d new error(s) — %s", len(fresh), joinShown(fresh)))
	}
	liveCheck, err := integrity.Check(root, false, now)
	if err != nil {
		return err
	}
	candCheck, err := integrity.Check(cand, false, now)
	if err != nil {
		return err
	}
	had := map[string]bool{}
	for _, f := range checkFindings(liveCheck) {
		had[f] = true
	}
	var gained []string
	for _, f := range checkFindings(candCheck) {
		if !had[f] {
			gained = append(gained, f)
		}
	}
	if len(gained) > 0 {
		return errs.New("migrate_check", fmt.Sprintf(
			"Refusing to migrate '%s': under the new storage `khub check` would report %d new finding(s) — %s. "+
				"Fix the cause first; `khub check` explains each bucket", p.Type, len(gained), joinShown(gained)))
	}
	return nil
}

// refuseLapsedReviews refuses a move after which a review that counts would
// not. A review holds for the content it recorded, and the graph reads some
// content differently under another format: an md body loses the blank space
// around it, which json, yaml and a row keep.
func refuseLapsedReviews(before *schema.ResolvedSchema, live *index.Index, after *schema.ResolvedSchema, cand *index.Index, p *Plan) error {
	was, _ := before.Types.Get(p.Type)
	is, _ := after.Types.Get(p.Type)
	var lapsed []string
	for _, node := range p.entities {
		events := trust.Events(live.Meta[node])
		if len(events) == 0 {
			continue
		}
		known := map[int]bool{}
		for _, s := range trust.Superseded(was, live.Meta[node], live.Body[node]) {
			known[s.Index] = true
		}
		for _, s := range trust.Superseded(is, cand.Meta[node], cand.Body[node]) {
			if !known[s.Index] {
				by, _ := events[s.Index].Get("by")
				lapsed = append(lapsed, fmt.Sprintf("%s by %s", node.ID(), repr(by)))
			}
		}
	}
	if len(lapsed) == 0 {
		return nil
	}
	return errs.New("migrate_lossy", fmt.Sprintf(
		"Refusing to migrate '%s': %d review(s) would no longer count, because the content reads differently as %s — %s. "+
			"Remove the blank space each body starts or ends with, verify it again, then migrate",
		p.Type, len(lapsed), p.To.Format, joinShown(lapsed)))
}

// brokenLinks is every body link that names a file in the live workspace and
// nothing in the candidate.
func brokenLinks(root string, before *schema.ResolvedSchema, live *index.Index, cand string, after *schema.ResolvedSchema, idx *index.Index) []DeadLink {
	known := map[DeadLink]bool{}
	for _, l := range integrity.DeadLinks(root, before, index.Filter(live, index.StrayNodes(live))) {
		known[DeadLink{l.Node.ID(), l.Dest}] = true
	}
	out := []DeadLink{}
	for _, l := range integrity.DeadLinks(cand, after, index.Filter(idx, index.StrayNodes(idx))) {
		link := DeadLink{l.Node.ID(), l.Dest}
		if known[link] {
			continue
		}
		// The candidate leaves these trees out and the move never touches
		// them, so the live workspace answers.
		if uncopied(l.Path) {
			if _, err := fsio.Stat(root, filepath.Join(root, filepath.FromSlash(l.Path))); err == nil {
				continue
			}
		}
		out = append(out, link)
	}
	return out
}

// uncopied reports a workspace path workspace.Candidate does not carry.
func uncopied(rel string) bool {
	if rel == ".khub/generated" || strings.HasPrefix(rel, ".khub/generated/") {
		return true
	}
	return slices.ContainsFunc(strings.Split(rel, "/"), func(part string) bool { return fsio.SkipDirs[part] })
}

// checkFindings renders every gating finding of a check report as
// "<bucket>: <item>", the buckets Passed consults. Orphans and
// the informational buckets are left out: a move changes no edge. The list
// mirrors CheckReport.Passed in internal/integrity/check.go.
func checkFindings(r *integrity.CheckReport) []string {
	var out []string
	add := func(bucket, item string) { out = append(out, bucket+": "+item) }
	for _, i := range r.Incomplete {
		add("incomplete", i.ID())
	}
	for _, d := range r.Dangling {
		add("dangling", d.ID()+" "+d.Predicate+" -> "+d.Target)
	}
	for _, s := range r.Strays {
		add("strays", s)
	}
	for _, s := range r.StrayTemplates {
		add("stray_templates", s)
	}
	for _, s := range r.MissingTemplates {
		add("missing_templates", s)
	}
	for _, e := range r.TemplateInvalid {
		add("template_invalid", e.ID())
	}
	for _, e := range r.BodyShape {
		add("body_shape", e.ID())
	}
	for _, c := range r.Cycles {
		add("cycles", strings.Join(c, " -> "))
	}
	for _, s := range r.Malformed {
		add("malformed", s)
	}
	for _, s := range r.MissingSingletons {
		add("missing_singletons", s)
	}
	for _, s := range r.DraftRequiredSingletons {
		add("draft_required_singletons", s)
	}
	for _, m := range r.Misplaced {
		add("misplaced", m.Path)
	}
	for _, a := range r.AliasConflicts {
		add("alias_conflicts", a.Alias)
	}
	if r.StaleGate {
		for _, s := range r.Expired {
			add("expired", s.ID)
		}
	}
	for _, f := range r.BelowGate() {
		add("below_tier", f.ID()+" "+f.Trust)
	}
	if r.LensGate {
		for _, l := range r.Lenses {
			add("lenses", l.ID()+" "+l.Lens+" "+l.State)
		}
	}
	for _, f := range r.FlagShadowed {
		add("flag_shadowed", f.Type+" "+f.Field)
	}
	for _, w := range r.StaleWaivers {
		add("stale_waivers", w.ID()+" "+w.Finding)
	}
	return out
}

// joinShown joins the first three items and counts the rest.
func joinShown(items []string) string {
	shown := items
	more := ""
	if len(shown) > 3 {
		more = fmt.Sprintf(" (+%d more)", len(shown)-3)
		shown = shown[:3]
	}
	return strings.Join(shown, "; ") + more
}
