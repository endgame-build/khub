// Package index ports core/index.py — the shared entity scan behind status,
// query, and the write verbs. A snapshot of the entity tree keyed by
// (type, slug): the nodes that exist, the types each bare slug maps to, and
// each node's frontmatter.
package index

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// Node is the (type, slug) key every projection is built on.
type Node struct{ Type, Slug string }

// ID renders the qualified id carried by every JSON record.
func (n Node) ID() string { return n.Type + "/" + n.Slug }

// Less orders nodes the way Python sorts (type, slug) tuples: field by field,
// never on the joined string.
func (n Node) Less(o Node) bool {
	if n.Type != o.Type {
		return n.Type < o.Type
	}
	return n.Slug < o.Slug
}

// SortNodes orders nodes by (type, slug), the graph's ordering rule.
func SortNodes(ns []Node) { sort.Slice(ns, func(i, j int) bool { return ns[i].Less(ns[j]) }) }

// Index is a scanned view of the entity tree. Order holds the scan order
// (schema declaration order × sorted glob) so downstream projections that rely
// on insertion order — FTS rowids, adjacency — stay deterministic.
type Index struct {
	Resolved    *schema.ResolvedSchema
	Collections map[string]*omap.Map // parsed inventories, reused by batch reads
	Nodes       map[Node]bool
	Order       []Node
	TypesBySlug map[string]map[string]bool
	Meta        map[Node]*omap.Map
	Body        map[Node]string     // nil unless built by BuildWithBodies
	fileRevs    map[Node]string     // read through Revision
	Malformed   []string            // workspace-relative, sorted
	Unread      map[string][]string // Malformed by type
	// Root is the workspace the scan read; Paths each per-item or singleton
	// node's workspace-relative file, slash-separated. Both serve path
	// references (schema.ResolvedRelation.ByPath).
	Root  string
	Paths map[Node]string
	// Duplicates are files a templated type matched under a slug an earlier
	// file already holds. `check` reports each as misplaced.
	Duplicates []Duplicate

	pathOnce sync.Once
	byPath   map[string]Node

	// folded maps casefolded slug -> stored slugs, built once on first
	// case-insensitive miss. Without it CanonicalSlug casefolded EVERY stored
	// slug per miss, which made the read path quadratic: on a 5000-entity
	// workspace that was 428 misses x 5000 slugs = 2.1M casefolds, 19% of CPU.
	foldOnce sync.Once
	folded   map[string][]string

	// aliases maps each casefolded alias to the nodes claiming it, in scan
	// order. Built once, on the first lookup that misses every slug.
	aliasOnce sync.Once
	aliases   map[string][]Node

	// names maps each type and nameKey to the nodes it names, in scan order.
	// Built once, on the first name lookup.
	nameOnce sync.Once
	names    map[string]map[string][]Node
}

// foldIndex builds (once) the casefolded slug lookup.
func (idx *Index) foldIndex() map[string][]string {
	idx.foldOnce.Do(func() {
		idx.folded = make(map[string][]string, len(idx.TypesBySlug))
		for s := range idx.TypesBySlug {
			f := casefold(s)
			idx.folded[f] = append(idx.folded[f], s)
		}
	})
	return idx.folded
}

// CanonicalSlug returns the stored slug matching case-insensitively when
// exactly one does. Exact match always wins; this is only the fallback (so
// `add --id CMP-001-Api` and `get CMP-001-Api` cannot disagree).
func (idx *Index) CanonicalSlug(slug string) (string, bool) {
	if _, ok := idx.TypesBySlug[slug]; ok {
		return slug, true
	}
	if hits := idx.foldIndex()[casefold(slug)]; len(hits) == 1 {
		return hits[0], true
	}
	return "", false
}

// AliasesOf is the entity's declared `aliases`: a list, or a scalar read as a
// one-item list. Empty strings name nothing and are dropped.
func AliasesOf(meta *omap.Map) []string {
	v, _ := meta.Get("aliases")
	var raw []any
	switch x := v.(type) {
	case nil:
		return nil
	case []any:
		raw = x
	default:
		raw = []any{x}
	}
	out := make([]string, 0, len(raw))
	for _, a := range raw {
		if s := strings.TrimSpace(values.Str(a)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// Revision is the revision of n's stored bytes as this scan read them: its
// file's, or for a collection row RowRevision's.
func (idx *Index) Revision(n Node) (string, error) {
	if rev, ok := idx.fileRevs[n]; ok {
		return rev, nil
	}
	rtype, _ := idx.Resolved.Types.Get(n.Type)
	row, _ := idx.Collections[n.Type].Get(n.Slug)
	return RowRevision(n.Slug, row.(*omap.Map), rtype.Storage.Fmt)
}

// RowRevision is the revision of one collection row: of the text `get --format
// raw` prints for it, so a change to another row of the file leaves it alone. A
// row's own comments and spacing are not in it: a write may re-emit the whole
// file, and that must not make another row's revision stale.
func RowRevision(slug string, row *omap.Map, format string) (string, error) {
	text, err := canon.RenderRow(slug, row, format)
	if err != nil {
		return "", err
	}
	return canon.Revision([]byte(text)), nil
}

func (idx *Index) aliasIndex() {
	idx.aliasOnce.Do(func() {
		idx.aliases = map[string][]Node{}
		for _, n := range idx.Order {
			for _, a := range AliasesOf(idx.Meta[n]) {
				f := casefold(a)
				idx.aliases[f] = appendNode(idx.aliases[f], n)
			}
		}
	})
}

func appendNode(ns []Node, n Node) []Node {
	if slices.Contains(ns, n) {
		return ns
	}
	return append(ns, n)
}

// AliasOwners returns the nodes declaring alias, matched case-insensitively,
// in scan order. Aliases are free text, so case never picks one claimant over
// another: `Globex` and `globex` on two entities are one ambiguous alias.
// Callers consult it only after the slug lookups miss, so an alias never
// shadows a real slug.
func (idx *Index) AliasOwners(alias string) []Node {
	idx.aliasIndex()
	return idx.aliases[casefold(alias)]
}

// nameKey folds a name for comparing two entities: as an alias is matched
// (trimmed, composed, casefolded), with a run of white space read as one space.
func nameKey(s string) string { return casefold(strings.Join(strings.Fields(s), " ")) }

// ownNames is an entity's `name` and `title`, the ones it carries.
func ownNames(meta *omap.Map) []string {
	var out []string
	for _, key := range []string{"name", "title"} {
		v, _ := meta.Get(key)
		if s := values.Str(v); v != nil && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func (idx *Index) nameIndex() map[string]map[string][]Node {
	idx.nameOnce.Do(func() {
		idx.names = map[string]map[string][]Node{}
		for _, n := range idx.Order {
			idx.indexNames(n)
		}
	})
	return idx.names
}

// indexNames puts n's names into the built index. A type whose ids carry a
// date records things that recur, such as a decision taken again, so its names
// identify nothing and are left out.
func (idx *Index) indexNames(n Node) {
	if rtype, _ := idx.Resolved.Types.Get(n.Type); rtype.IDDate {
		return
	}
	byKey := idx.names[n.Type]
	if byKey == nil {
		byKey = map[string][]Node{}
		idx.names[n.Type] = byKey
	}
	for _, name := range append(ownNames(idx.Meta[n]), AliasesOf(idx.Meta[n])...) {
		k := nameKey(name)

		// All of n's names arrive together, so a repeat can only be the last.
		if held := byKey[k]; len(held) == 0 || held[len(held)-1] != n {
			byKey[k] = append(held, n)
		}
	}
}

// NameHolder is the first entity of the type that already holds the `name` or
// `title` in meta, as its own name, title or alias, and that name as meta
// spells it. ok is false when none does, and always for a type whose names
// recur.
func (idx *Index) NameHolder(typeName string, meta *omap.Map) (name string, holder Node, ok bool) {
	for _, name := range ownNames(meta) {
		if held := idx.nameIndex()[typeName][nameKey(name)]; len(held) > 0 {
			return name, held[0], true
		}
	}
	return "", Node{}, false
}

// SharedName is one name that two or more entities of a type hold, at least
// one as its `name` or `title`.
type SharedName struct {
	Type, Name string
	Nodes      []Node // sorted
}

// SharedNames lists every shared name, by type and then by name. A name held
// only as an alias is left out: that is an alias conflict.
func (idx *Index) SharedNames() []SharedName {
	out := []SharedName{}
	for typeName, byKey := range idx.nameIndex() {
		for k, nodes := range byKey {
			if len(nodes) < 2 {
				continue
			}
			nodes = slices.Clone(nodes)
			SortNodes(nodes)
			if name, ok := idx.spelling(k, nodes); ok {
				out = append(out, SharedName{typeName, name, nodes})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return nameKey(a.Name) < nameKey(b.Name)
	})
	return out
}

// spelling is the name behind key as the first of nodes to carry it as its own
// name or title writes it.
func (idx *Index) spelling(key string, nodes []Node) (string, bool) {
	for _, n := range nodes {
		for _, name := range ownNames(idx.Meta[n]) {
			if nameKey(name) == key {
				return name, true
			}
		}
	}
	return "", false
}

// ResolveTarget returns the nodes a relation value resolves to.
//
// A relation resolving by path (rel.ByPath) that names no entity by id falls
// back to the entity whose file the value names.
func (idx *Index) ResolveTarget(rel *schema.ResolvedRelation, target string) map[Node]bool {
	out := resolveTarget(idx, rel, target)
	if len(out) == 0 && rel.ByPath {
		if n, ok := idx.pathNode(target); ok && (rel.Kind == schema.KindAny || contains(rel.Targets, n.Type)) {
			out[n] = true
		}
	}
	return out
}

// Build scans every declared type into an Index.
func Build(root string, resolved *schema.ResolvedSchema) (*Index, error) {
	return build(root, resolved, false, nil)
}

// BuildPast is Build for a schema the workspace is leaving. A type in leaving
// never aborts the scan: what khub refuses to read there, such as a link, is
// listed beside the files that do not parse.
func BuildPast(root string, resolved *schema.ResolvedSchema, leaving func(typeName string) bool) (*Index, error) {
	return build(root, resolved, false, leaving)
}

// BuildWithBodies is Build that also keeps each entity's body, for search.
// Other reads leave bodies to the garbage collector.
func BuildWithBodies(root string, resolved *schema.ResolvedSchema) (*Index, error) {
	return build(root, resolved, true, nil)
}

// ScanOne scans one declared type exactly as Build does — the templated
// walk or the storage-path scan, `.khub/ignore` applied — and returns only
// the error that would abort Build. A malformed file is not an error here,
// as it is not one for Build. `khub doctor` reads it per type, so it can
// name every type whose storage stops a scan rather than the first.
func ScanOne(root string, resolved *schema.ResolvedSchema, rtype *schema.ResolvedType) error {
	var err error
	if rtype.Templated() {
		_, _, _, err = scanTemplated(root, rtype, resolved.Ignore, false)
	} else {
		_, _, err = scanType(root, rtype, map[string]*omap.Map{}, resolved.Ignore, false)
	}
	return err
}

// Duplicate is a templated file whose slug another file of its type holds.
type Duplicate struct {
	Path, Type, Holder string // workspace-relative, slash-separated
}

func build(root string, resolved *schema.ResolvedSchema, bodies bool, leaving func(string) bool) (*Index, error) {
	idx := &Index{
		Resolved:    resolved,
		Collections: map[string]*omap.Map{},
		Nodes:       map[Node]bool{},
		TypesBySlug: map[string]map[string]bool{},
		Meta:        map[Node]*omap.Map{},
		Root:        root,
		Paths:       map[Node]string{},
		Unread:      map[string][]string{},
		fileRevs:    map[Node]string{},
	}
	if bodies {
		idx.Body = map[Node]string{}
	}
	var malformed []string
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		var pairs []Pair
		var bad []string
		var err error
		past := leaving != nil && leaving(tname)
		if rtype.Templated() {
			var dups []Duplicate
			pairs, bad, dups, err = scanTemplated(root, rtype, resolved.Ignore, past)
			idx.Duplicates = append(idx.Duplicates, dups...)
		} else {
			pairs, bad, err = scanType(root, rtype, idx.Collections, resolved.Ignore, past)
		}
		if err != nil {
			if !past {
				return nil, err
			}
			// The storage itself cannot be read, so its place stands for all of it.
			for _, sp := range rtype.StorageRoots() {
				bad = append(bad, filepath.Join(root, filepath.FromSlash(sp)))
			}
		}
		for _, p := range pairs {
			node := Node{Type: tname, Slug: p.Slug}
			if p.Rel != "" {
				idx.Paths[node] = p.Rel
				idx.fileRevs[node] = p.rev
			}
			idx.Nodes[node] = true
			idx.Order = append(idx.Order, node)
			if idx.TypesBySlug[p.Slug] == nil {
				idx.TypesBySlug[p.Slug] = map[string]bool{}
			}
			idx.TypesBySlug[p.Slug][tname] = true
			idx.Meta[node] = p.Meta
			if bodies {
				idx.Body[node] = p.Body
			}
		}
		malformed = append(malformed, bad...)
		if len(bad) > 0 {
			idx.Unread[tname] = relPaths(root, bad)
		}
	}
	idx.Malformed = relPaths(root, malformed)
	return idx, nil
}

// relPaths are paths made workspace-relative, sorted, each once.
func relPaths(root string, paths []string) []string {
	// Templated types sharing a directory each meet an unparseable file there;
	// it is one finding.
	rel := make([]string, 0, len(paths))
	seen := map[string]bool{}
	for _, p := range paths {
		r, err := filepath.Rel(root, p)
		if err != nil {
			r = p
		}
		if r = filepath.ToSlash(r); !seen[r] {
			seen[r] = true
			rel = append(rel, r)
		}
	}
	sort.Strings(rel)
	return rel
}

// Pair is one scanned entity: its slug, frontmatter and body.
type Pair struct {
	Slug string
	Meta *omap.Map
	Body string
	Rel  string // the workspace-relative file, slash-separated; "" for a row
	rev  string // the file's revision; "" for a row
}

// ScanType returns the (slug, frontmatter) pairs stored for one type, plus its
// malformed files. A single unparseable file becomes a malformed entry instead
// of raising — validate/check/query/status/get never crash on one bad file.
func ScanType(root string, rtype *schema.ResolvedType) ([]Pair, []string, error) {
	return scanType(root, rtype, nil, nil, false)
}

// scanType skips what ignore excludes: a singleton or collection file reads
// as absent, a per-item entry as not there. past lists an entry khub refuses to
// read as malformed instead of failing.
func scanType(root string, rtype *schema.ResolvedType, collections map[string]*omap.Map, ignore *schema.IgnoreList, past bool) ([]Pair, []string, error) {
	base := filepath.Join(root, rtype.StorageRelpath())
	if ignore.Ignored(rtype.StorageRelpath(), rtype.Storage.Layout == schema.LayoutFile || rtype.Storage.Layout == schema.LayoutFolder) {
		return nil, nil, nil
	}
	r, baseRel, err := fsio.OpenPath(root, base)
	if err != nil {
		return nil, nil, err
	}
	defer r.Close()
	info, err := r.Stat(baseRel)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if rtype.Storage.Layout == schema.LayoutCollection {
		return scanCollection(root, rtype, collections)
	}
	if rtype.Storage.Layout == schema.LayoutSingleton {
		if !info.Mode().IsRegular() {
			return nil, nil, &fs.PathError{Op: "scan", Path: base, Err: fs.ErrInvalid}
		}
		raw, err := r.ReadFile(baseRel)
		if err != nil {
			return nil, nil, err
		}
		res := parseEntry(raw, base, rtype.Name, rtype.Storage.Fmt)
		if res.malformed != "" {
			return nil, []string{res.malformed}, nil
		}
		res.pair.Rel = filepath.ToSlash(baseRel)
		return []Pair{res.pair}, nil, nil
	}
	entries, err := fsio.ReadDirIn(r, baseRel, base)
	if err != nil {
		return nil, nil, err
	}
	// One Root scoped to the type directory. Reading through the workspace
	// Root re-opened every path component per file (three openat calls for
	// knowledge/requirements/req-x.md), which was two thirds of a query's time
	// at 2000 entities. From here a file-layout read is one component and a
	// folder-layout read two; the leaf still opens O_NOFOLLOW, and the
	// directory descriptor is pinned, so a swap after OpenPath validated it
	// cannot redirect a read.
	dir, err := r.OpenRoot(baseRel)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()

	// Entries are read and parsed concurrently. Each result lands at its
	// entry's index and is merged in listing order, so Order, Malformed and
	// the first error reported are the same as a serial scan's.
	results := make([]entryResult, len(entries))
	each(len(entries), func(i int) {
		results[i] = scanEntry(dir, root, base, rtype, entries[i], ignore)
	})
	var out []Pair
	var malformed []string
	for i, res := range results {
		switch {
		case res.err != nil && past:
			malformed = append(malformed, filepath.Join(base, entries[i].Name()))
		case res.err != nil:
			return nil, nil, res.err
		case res.skip:
		case res.malformed != "":
			malformed = append(malformed, res.malformed)
		default:
			out = append(out, res.pair)
		}
	}
	return out, malformed, nil
}

// entryResult is one directory entry's scan outcome: a pair, a malformed
// path, a skip, or an error that aborts the whole scan.
type entryResult struct {
	pair      Pair
	malformed string
	skip      bool
	err       error
}

// scanEntry reads and parses one entry of a type directory. It depends on
// nothing but the entry, so entries may be scanned in any order.
func scanEntry(dir *os.Root, root, base string, rtype *schema.ResolvedType, entry fs.DirEntry, ignore *schema.IgnoreList) entryResult {
	name := entry.Name()
	path := filepath.Join(base, name)
	if rel, err := filepath.Rel(root, path); err == nil && ignore.Ignored(rel, entry.IsDir()) {
		return entryResult{skip: true}
	}
	if err := fsio.RefuseLinkEntry(entry, path); err != nil {
		return entryResult{err: err}
	}
	slug := strings.TrimSuffix(name, "."+rtype.Storage.Fmt)
	inDir := name
	if rtype.Storage.Layout == schema.LayoutFolder {
		if !entry.IsDir() {
			return entryResult{skip: true}
		}
		slug = name
		inDir = filepath.Join(name, "_index."+rtype.Storage.Fmt)
		path = filepath.Join(base, inDir)
		st, err := dir.Lstat(inDir)
		if errors.Is(err, fs.ErrNotExist) {
			return entryResult{skip: true}
		}
		if err != nil {
			return entryResult{err: rootRelative(err, root, path)}
		}
		if !st.Mode().IsRegular() {
			return entryResult{err: &fs.PathError{Op: "scan", Path: path, Err: fs.ErrInvalid}}
		}
	} else {
		rel, _ := filepath.Rel(root, path)
		if !rtype.AcceptsEntityPath(rel) {
			return entryResult{skip: true}
		}
		if !entry.Type().IsRegular() {
			return entryResult{err: &fs.PathError{Op: "scan", Path: path, Err: fs.ErrInvalid}}
		}
	}
	raw, err := dir.ReadFile(inDir)
	if err != nil {
		return entryResult{err: rootRelative(err, root, path)}
	}
	res := parseEntry(raw, path, slug, rtype.Storage.Fmt)
	if rel, err := filepath.Rel(root, path); err == nil {
		res.pair.Rel = filepath.ToSlash(rel)
	}
	return res
}

// parseEntry parses one entity file. A parse failure marks the file malformed
// instead of failing the scan.
func parseEntry(raw []byte, path, slug, format string) entryResult {
	meta, body, err := canon.Parse(canon.NormalizeNewlines(string(raw)), format)
	if err != nil {
		return entryResult{malformed: path}
	}
	return entryResult{pair: Pair{Slug: slug, Meta: meta, Body: body, rev: canon.Revision(raw)}}
}

// each calls fn(0..n-1) on up to GOMAXPROCS goroutines and waits for all of
// them. fn must write only to state owned by its own index.
func each(n int, fn func(i int)) {
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(runtime.GOMAXPROCS(0), n) {
		wg.Go(func() {
			for i := int(next.Add(1) - 1); i < n; i = int(next.Add(1) - 1) {
				fn(i)
			}
		})
	}
	wg.Wait()
}

// rootRelative re-anchors a PathError from the type-directory Root to the
// workspace-relative path the workspace Root would have reported, so error
// text does not depend on which Root performed the read.
func rootRelative(err error, root, path string) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		if rel, rerr := filepath.Rel(root, path); rerr == nil {
			return &fs.PathError{Op: pe.Op, Path: rel, Err: pe.Err}
		}
	}
	return err
}

func scanCollection(root string, rtype *schema.ResolvedType, collections map[string]*omap.Map) ([]Pair, []string, error) {
	cpath := filepath.Join(root, rtype.CollectionRelpath())
	text, err := canon.ReadTextIn(root, cpath)
	if err != nil {
		return nil, nil, err
	}
	rows, err := canon.LoadCollection(text, rtype.Storage.Fmt)
	if err != nil {
		return nil, []string{cpath}, nil
	}
	if collections != nil {
		collections[rtype.Name] = rows
	}
	var out []Pair
	for _, slug := range rows.Keys() {
		rowAny, _ := rows.Get(slug)
		row, ok := rowAny.(*omap.Map)
		if !ok {
			return nil, []string{cpath}, nil
		}
		meta, body, err := canon.SplitRow(row, rtype.Storage.Fmt)
		if err != nil {
			return nil, []string{cpath}, nil
		}
		if _, has := meta.Get("type"); !has {
			meta.Set("type", rtype.Name)
		}
		out = append(out, Pair{Slug: slug, Meta: meta, Body: body})
	}
	return out, nil, nil
}

func resolveTarget(idx *Index, rel *schema.ResolvedRelation, target string) map[Node]bool {
	nodes, typesBySlug := idx.Nodes, idx.TypesBySlug
	out := map[Node]bool{}
	if strings.Contains(target, "/") {
		parts := strings.SplitN(target, "/", 2)
		t, s := parts[0], parts[1]
		if !nodes[Node{Type: t, Slug: s}] {
			canonSlug, ok := idx.CanonicalSlug(s)
			if !ok {
				return out
			}
			match := ""
			var candidates []string
			for ct := range typesBySlug[canonSlug] {
				candidates = append(candidates, ct)
			}
			sort.Strings(candidates)
			for _, ct := range candidates {
				if casefold(ct) == casefold(t) {
					match = ct
					break
				}
			}
			if match == "" {
				return out
			}
			t, s = match, canonSlug
		}
		if rel.Kind == "any" || contains(rel.Targets, t) {
			out[Node{Type: t, Slug: s}] = true
		}
		return out
	}
	if canonSlug, ok := idx.CanonicalSlug(target); ok {
		target = canonSlug
	}
	if rel.Kind == "any" {
		for t := range typesBySlug[target] {
			out[Node{Type: t, Slug: target}] = true
		}
		return out
	}
	for _, t := range rel.Targets {
		n := Node{Type: t, Slug: target}
		if nodes[n] {
			out[n] = true
		}
	}
	return out
}

// StrayNodes are scanned files whose internal `type` does not match their
// layout type — derived from the existing scan, no second walk.
func StrayNodes(idx *Index) map[Node]bool {
	out := map[Node]bool{}
	for node, meta := range idx.Meta {
		v, _ := meta.Get("type")
		s, _ := v.(string)
		if s != node.Type {
			out[node] = true
		}
	}
	return out
}

// Filter returns a view of idx with drop nodes removed; idx itself when
// nothing drops.
func Filter(idx *Index, drop map[Node]bool) *Index {
	if len(drop) == 0 {
		return idx
	}
	return filtered(idx, drop)
}

// Copy returns a fresh view of idx a caller may Add nodes to without
// touching idx. The entities' frontmatter maps are shared, not copied.
func Copy(idx *Index) *Index { return filtered(idx, nil) }

// Add puts n into idx after every scanned node, with meta as its frontmatter
// and path as its workspace-relative file, "" for one that has none of its
// own. The lookups idx builds on first use are built again, or take n in.
func (idx *Index) Add(n Node, meta *omap.Map, path string) {
	idx.Nodes[n] = true
	idx.Order = append(idx.Order, n)
	if idx.TypesBySlug[n.Slug] == nil {
		idx.TypesBySlug[n.Slug] = map[string]bool{}
	}
	idx.TypesBySlug[n.Slug][n.Type] = true
	idx.Meta[n] = meta
	if path != "" {
		idx.Paths[n] = path
	}
	idx.pathOnce, idx.foldOnce, idx.aliasOnce = sync.Once{}, sync.Once{}, sync.Once{}
	if idx.names != nil {
		idx.indexNames(n) // rebuilding per entry would make conform quadratic
	}
}

func filtered(idx *Index, drop map[Node]bool) *Index {
	out := &Index{
		Resolved:    idx.Resolved,
		Collections: idx.Collections,
		Nodes:       map[Node]bool{},
		TypesBySlug: map[string]map[string]bool{},
		Meta:        map[Node]*omap.Map{},
		Malformed:   idx.Malformed,
		Unread:      idx.Unread,
		Root:        idx.Root,
		Paths:       map[Node]string{},
		fileRevs:    idx.fileRevs,
		Duplicates:  idx.Duplicates,
	}
	if idx.Body != nil {
		out.Body = map[Node]string{}
	}
	for _, n := range idx.Order {
		if drop[n] {
			continue
		}
		out.Nodes[n] = true
		out.Order = append(out.Order, n)
		if out.TypesBySlug[n.Slug] == nil {
			out.TypesBySlug[n.Slug] = map[string]bool{}
		}
		out.TypesBySlug[n.Slug][n.Type] = true
		out.Meta[n] = idx.Meta[n]
		if p, ok := idx.Paths[n]; ok {
			out.Paths[n] = p
		}
		if idx.Body != nil {
			out.Body[n] = idx.Body[n]
		}
	}
	return out
}

// RejectMalformed refuses to derive a written projection from a scan that
// dropped files (reindex/viz would otherwise emit an artifact missing a whole
// type and exit 0).
func RejectMalformed(idx *Index, verb string) error {
	if len(idx.Malformed) == 0 {
		return nil
	}
	shown := idx.Malformed
	if len(shown) > 3 {
		shown = shown[:3]
	}
	more := ""
	if len(idx.Malformed) > 3 {
		more = fmt.Sprintf(" (+%d more)", len(idx.Malformed)-3)
	}
	return errs.New("malformed_projection", fmt.Sprintf(
		"Refusing to %s: %d file(s) could not be parsed, so the graph is incomplete — %s%s. "+
			"Run `khub check` for the list.", verb, len(idx.Malformed), strings.Join(shown, ", "), more))
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}
