// Dead relative links in bodies — the remainder of the body-assertions port
// (issue #52). A body that links `../decisions/use-postgres.md` after that
// file was renamed is still the document it claims to be, with a broken
// pointer in it: a gap, like a thin section, reported and never gating.

package integrity

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/mdlink"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
)

// deadLinkGaps is the dead ones of bodyLinks as validate reports it: one `body` gap per link.
func deadLinkGaps(
	root string, resolved *schema.ResolvedSchema, valid *index.Index, target *string,
) []FieldError {
	gaps := []FieldError{}
	for _, l := range bodyLinks(root, resolved, valid, target) {
		if !l.Dead {
			continue
		}
		gaps = append(gaps, FieldError{
			Type: l.Node.Type, Slug: l.Node.Slug, Field: "body",
			Reason: fmt.Sprintf("dead link '%s' (no such file)", l.Dest),
		})
	}
	return gaps
}

// BodyLink is one relative link in an entity's body. Dest is the destination as
// written, Path what it resolves to from the entity's file. Dead says Path
// names nothing in the workspace; Outside says it leads out of the workspace,
// so khub does not look and gives no answer.
type BodyLink struct {
	Node    index.Node
	Dest    string
	Path    string
	Dead    bool
	Outside bool
}

// BodyLinks is every relative link validate considers, for an index built with
// bodies and without strays.
func BodyLinks(root string, resolved *schema.ResolvedSchema, valid *index.Index) []BodyLink {
	return bodyLinks(root, resolved, valid, nil)
}

// bodyLinks reads the body of every md entity with a file of its own (a
// collection row has none to be relative to) inside target, and lists each
// distinct relative link with whether its file exists. Nodes in sorted order,
// links in order of first appearance. Fenced and indented code,
// HTML comments and code spans are not read: a link written there is an
// example. The bodies come from the caller's index, built with them.
//
// Bodies are untrusted, so the answer must not say anything about the
// machine outside the workspace: a link that resolves outside the root, or
// through a symlink that leads out of it, is Outside — neither live nor dead
// — and nothing outside the root is ever touched.
func bodyLinks(
	root string, resolved *schema.ResolvedSchema, valid *index.Index, target *string,
) []BodyLink {
	var out []BodyLink
	ws, err := os.OpenRoot(root)
	if err != nil {
		return out
	}
	defer func() { _ = ws.Close() }()
	tree := linkTree{root: ws, names: map[string]map[string]bool{}}
	for _, node := range sortedNodes(valid) {
		if !inTarget(node, target) {
			continue
		}
		rtype, _ := resolved.Types.Get(node.Type)
		if !rtype.ReadsTemplate() { // md and not a collection: a body file
			continue
		}
		body := valid.Body[node]
		if !hasLinkSyntax(body) {
			continue // skip the masking passes
		}
		rel, err := filepath.Rel(root, entity.EntityPath(root, valid, node))
		if err != nil {
			continue
		}
		dir := path.Dir(filepath.ToSlash(rel))
		for _, link := range mdlink.RelativeLinks(template.Prose(body)) {
			to := path.Join(dir, link.Path)
			state := tree.state(to)
			out = append(out, BodyLink{Node: node, Dest: link.Dest, Path: to, Dead: state == linkDead, Outside: state == linkSkipped})
		}
	}
	return out
}

// hasLinkSyntax is the cheap pre-check: no `](` and no `]:` means no link.
func hasLinkSyntax(s string) bool {
	return strings.Contains(s, "](") || strings.Contains(s, "]:")
}

type linkState int

const (
	linkLive linkState = iota
	linkDead
	linkSkipped // outside the workspace: not khub's to answer
)

// linkTree answers for workspace-relative, `/`-separated, cleaned paths,
// through an os.Root so no symlink is followed out of the workspace, with
// directory listings cached for exact-name matching.
type linkTree struct {
	root  *os.Root
	names map[string]map[string]bool // dir → its entries; nil: unreadable
}

// state reports whether rel names a file or directory in the workspace.
// Every component must be spelled exactly as on disk: a case-insensitive
// filesystem (macOS, Windows) would otherwise call `Decision.md` live while
// the link is dead on Linux, in git and on every forge, and the same
// workspace would answer differently by platform. Each component is matched
// against its parent's listing before anything is opened, so a name the OS
// would read specially (a `\`, a drive) never reaches it: it is simply not
// in the listing. A path above the root, and a directory or file reached
// through a symlink that leaves it (os.Root refuses to follow), is skipped.
func (t linkTree) state(rel string) linkState {
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return linkSkipped
	}
	if rel == "." {
		return linkLive
	}
	dir := "."
	for _, part := range strings.Split(rel, "/") {
		names, ok := t.list(dir)
		if !ok {
			return linkSkipped
		}
		if !names[part] {
			return linkDead
		}
		dir = path.Join(dir, part)
	}
	if _, err := t.root.Stat(rel); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return linkDead // a broken symlink inside the workspace
		}
		return linkSkipped // a symlink out of the workspace
	}
	return linkLive
}

// list returns dir's entry names; ok is false when the directory cannot be
// read through the root (a symlink out of the workspace among them).
func (t linkTree) list(dir string) (map[string]bool, bool) {
	if set, cached := t.names[dir]; cached {
		return set, set != nil
	}
	var set map[string]bool
	if f, err := t.root.Open(dir); err == nil {
		if entries, err := f.ReadDir(-1); err == nil {
			set = make(map[string]bool, len(entries))
			for _, e := range entries {
				set[e.Name()] = true
			}
		}
		_ = f.Close()
	}
	t.names[dir] = set
	return set, set != nil
}
