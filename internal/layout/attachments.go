package layout

// Files beside the entities. A folder entity owns its directory, and khub
// parses one file of it: the contract next to `_index.md` is the user's, and
// no scan would miss it. So a move takes every file of an entity's folder
// along, and refuses when a file has no folder to go to. Nothing stays behind
// unnamed, save the leftInPlace names.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/workspace"
)

// Attachment is one file that is not an entity and moves with its entity's
// folder. From and To are workspace-relative slash paths.
type Attachment struct{ From, To string }

// leftInPlace names the files that carry nothing of their own: the Finder's
// view settings and the placeholder that keeps an empty directory in git. One
// that has no folder to move with stays where it is and refuses nothing.
var leftInPlace = map[string]bool{".DS_Store": true, ".gitkeep": true}

// beside is what sits next to a type's entities and how a move treats it.
type beside struct {
	files []Attachment
	dirs  []Attachment // the folders themselves, empty ones included
	stuck []string     // files with no folder to move to
}

// findBeside sorts the files in the type's storage that are not entities. A
// file stays where it is when the storage directory does, which is no loss,
// and is then in neither list.
func findBeside(root string, resolved *schema.ResolvedSchema, rtype *schema.ResolvedType, idx *index.Index, from, to Storage) (*beside, error) {
	out := &beside{}
	if from.Layout == schema.LayoutCollection {
		return out, nil
	}
	stays := func(dir string) bool {
		return to.Layout != schema.LayoutCollection && (dir == to.Path || strings.HasPrefix(dir, to.Path+"/"))
	}
	inPlace := !rtype.Templated() && to.Layout != schema.LayoutCollection && from.Path == to.Path
	if inPlace && (from.Layout != schema.LayoutFolder || to.Layout == schema.LayoutFolder) {
		return out, nil
	}
	entities := map[string]bool{}
	for _, rel := range idx.Paths {
		entities[rel] = true
	}
	folders := map[string]string{} // an entity's own folder -> its slug
	shared := map[string]bool{}    // directories no one entity owns -> all of it is asked about
	for node, rel := range idx.Paths {
		if node.Type != rtype.Name {
			continue
		}
		if dir := ownFolder(rtype, rel); dir != "" {
			folders[dir] = node.Slug
		} else if rtype.Templated() {
			shared[path.Dir(rel)] = false
		}
	}
	// A folder two types keep entities in belongs to neither.
	for node, rel := range idx.Paths {
		if node.Type == rtype.Name {
			continue
		}
		for d := path.Dir(rel); d != "."; d = path.Dir(d) {
			if _, own := folders[d]; own {
				delete(folders, d)
				shared[d] = true
			}
		}
	}
	foreign := foreignRoots(resolved, rtype)
	for node, rel := range idx.Paths {
		if other, ok := resolved.Types.Get(node.Type); ok && node.Type != rtype.Name && other.Templated() {
			dir := ownFolder(other, rel)
			_, mine := folders[dir]
			_, both := shared[dir]
			if dir != "" && dir != from.Path && !mine && !both {
				foreign[dir] = true
			}
		}
	}
	visit := func(start string, recurse bool) error {
		return walkFiles(root, start, recurse, foreign, func(rel string, d fs.DirEntry) error {
			folder, slug := owner(folders, rel)
			if d.IsDir() && d.Name() != ".git" {
				if folder != "" && to.Layout == schema.LayoutFolder {
					out.dirs = append(out.dirs, Attachment{rel, to.Path + "/" + slug + strings.TrimPrefix(rel, folder)})
				}
				return nil
			}
			if entities[rel] {
				return nil
			}
			switch {
			case folder == "" && (inPlace || stays(path.Dir(rel))):
			case d.Name() == ".git":
				out.stuck = append(out.stuck, rel+" (a git repository)")
			case d.Type()&fs.ModeSymlink != 0:
				out.stuck = append(out.stuck, rel+" (a symlink)")
			case !d.Type().IsRegular():
				out.stuck = append(out.stuck, rel+" (not a regular file)")
			case (folder == "" || to.Layout != schema.LayoutFolder) && leftInPlace[d.Name()]:
			case folder == "" || to.Layout != schema.LayoutFolder:
				out.stuck = append(out.stuck, rel)
			default:
				out.files = append(out.files, Attachment{rel, to.Path + "/" + slug + strings.TrimPrefix(rel, folder)})
			}
			return nil
		})
	}
	if !rtype.Templated() {
		if err := visit(from.Path, true); err != nil {
			return nil, err
		}
	} else {
		// A template's tree is shared by design, so only the directories its
		// entities leave are asked about, and all of a folder {slug} names.
		starts := map[string]bool{}
		for d := range folders {
			starts[d] = true
		}
		for d, recurse := range shared {
			starts[d] = recurse
		}
		ordered := make([]string, 0, len(starts))
		for d := range starts {
			ordered = append(ordered, d)
		}
		sort.Strings(ordered)
		for _, d := range ordered {
			if err := visit(d, starts[d]); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// ownFolder is the directory that belongs to the one entity at rel: the folder
// of a folder layout, or the directory a template names with {slug}. It is ""
// for a file in a directory entities share.
func ownFolder(rtype *schema.ResolvedType, rel string) string {
	if !rtype.Templated() {
		if rtype.Storage.Layout == schema.LayoutFolder {
			return path.Dir(rel)
		}
		return ""
	}
	tp, _, ok := rtype.MatchTemplate(rel)
	if !ok {
		return ""
	}
	parts := strings.Split(rel, "/")
	segs := strings.Split(tp.String(), "/")
	for i, seg := range segs[:len(segs)-1] {
		if seg == "{"+schema.SlugField+"}" {
			return strings.Join(parts[:i+1], "/")
		}
	}
	return ""
}

// owner is the entity folder rel is or lies in, and that entity's slug.
func owner(folders map[string]string, rel string) (folder, slug string) {
	for d := rel; d != "."; d = path.Dir(d) {
		if s, ok := folders[d]; ok {
			return d, s
		}
	}
	return "", ""
}

// foreignRoots is where the other types with plain storage keep theirs. What
// lies there, or in the folder of another type's entity, is not this type's to
// move or to name.
func foreignRoots(resolved *schema.ResolvedSchema, rtype *schema.ResolvedType) map[string]bool {
	out := map[string]bool{}
	for _, name := range resolved.Types.Keys() {
		if other, _ := resolved.Types.Get(name); name != rtype.Name && !other.Templated() {
			out[other.StorageRelpath()] = true
		}
	}
	return out
}

// walkFiles visits what lies under start in name order, start's subdirectories
// included when recurse is set. It enters neither a git repository nor another
// type's storage. A missing start is an empty type.
func walkFiles(root, start string, recurse bool, foreign map[string]bool, visit func(rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(filepath.Join(root, filepath.FromSlash(start)), func(p string, d fs.DirEntry, err error) error {
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		rel = filepath.ToSlash(rel)
		if err != nil {
			if rel == start && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if foreign[rel] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if rel != start && d.IsDir() && !recurse {
			return filepath.SkipDir
		}
		if err := visit(rel, d); err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		return nil
	})
}

// moveBeside stages the attachments of a move: the changes that write them,
// the ones that remove the originals, and the directories on both sides. taken
// holds the files the move writes already.
//
// ponytail: every attachment is read into memory and staged twice, like an
// entity. Stage by hard link if folders of large binaries make that felt.
func moveBeside(root string, rtype *schema.ResolvedType, b *beside, p *Plan, taken map[string]bool) (writes, removes []workspace.FileChange, err error) {
	if len(b.stuck) > 0 {
		return nil, nil, errs.New("migrate_unclean", fmt.Sprintf(
			"Refusing to migrate '%s': %d file(s) in its storage are not entities and have no entity folder to move with — %s. "+
				"Move or remove them first", rtype.Name, len(b.stuck), joinUpTo(b.stuck, 10)))
	}
	for _, a := range b.files {
		if a.From == a.To {
			continue
		}
		if leftInPlace[path.Base(a.From)] {
			if _, err := fsio.Stat(root, filepath.Join(root, filepath.FromSlash(a.To))); err == nil {
				continue
			}
		}
		before, err := workspace.ReadFileState(root, filepath.FromSlash(a.From))
		if err != nil {
			return nil, nil, err
		}
		if before == nil {
			return nil, nil, &fs.PathError{Op: "read", Path: filepath.Join(root, filepath.FromSlash(a.From)), Err: os.ErrNotExist}
		}
		if taken[a.To] {
			return nil, nil, errs.New("migrate_target_exists", fmt.Sprintf(
				"Refusing to migrate '%s': %s would land on %s, which the migration writes for the entity. "+
					"Rename it first", rtype.Name, a.From, a.To))
		}
		write, err := placed(root, rtype, a.To, before.Data, before.Mode, nil)
		if err != nil {
			return nil, nil, err
		}
		writes = append(writes, write)
		removes = append(removes, workspace.FileChange{Path: filepath.FromSlash(a.From), Before: before})
		p.Attachments = append(p.Attachments, a)
		p.relocated[a.From] = a.To
	}
	for _, d := range b.dirs {
		if d.From == d.To {
			continue
		}
		p.dirs = newDirs(root, p.dirs, filepath.FromSlash(d.To))
		p.emptied = append(p.emptied, d.From)
		p.relocated[d.From] = d.To
	}
	return writes, removes, nil
}

// folderMode is a directory a move creates in place of one that had these
// permissions.
type folderMode struct {
	path string
	mode fs.FileMode
}

// folderModes is the permissions of every directory the plan creates in place
// of another, deepest first: the entities' folders with what lies in them, and
// the storage directory. A directory that exists keeps its own.
func folderModes(root string, p *Plan) ([]folderMode, error) {
	created := map[string]bool{}
	for _, d := range p.dirs {
		created[filepath.ToSlash(d)] = true
	}
	var out []folderMode
	for from, to := range p.relocated {
		if !created[to] {
			continue
		}
		info, err := fsio.Stat(root, filepath.Join(root, filepath.FromSlash(from)))
		if errors.Is(err, fs.ErrNotExist) {
			continue // a type with no entities has no directory yet
		}
		if err != nil {
			return nil, err
		}
		if info.IsDir() {
			out = append(out, folderMode{filepath.FromSlash(to), info.Mode().Perm()})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].path > out[j].path })
	return out, nil
}

// setFolderModes runs once everything is published, since a directory that
// denies writes would refuse its own files. A bit the new directory inherited,
// such as setgid, stays.
func setFolderModes(root string, folders []folderMode) error {
	for _, f := range folders {
		at := filepath.Join(root, f.path)
		info, err := fsio.Stat(root, at)
		if err != nil {
			return err
		}
		if info.Mode().Perm() == f.mode {
			continue
		}
		if err := fsio.ChmodIn(root, at, info.Mode()&^fs.ModePerm|f.mode); err != nil {
			return err
		}
	}
	return nil
}
