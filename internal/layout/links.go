package layout

// Relative links in bodies. A move rewrites no body, so the plan names every
// link it breaks and every link it silently points at another file.

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/integrity"
	"github.com/endgame-build/khub/internal/schema"
)

// DeadLink is one relative link in an entity's body that the move breaks. ID
// names the entity holding it, Link is the destination as written.
type DeadLink struct {
	ID   string
	Link string
}

// MovedLink is one relative link that names another file after the move: From
// is the path it names today, To the one it names afterwards.
type MovedLink struct {
	ID   string
	Link string
	From string
	To   string
}

// changedLinks compares every body link before and after the move. A link that
// named a file and names none is dead. One that names a path other than where
// its file went is moved, a path outside the workspace included; what lies
// there is never looked at. A link that is dead already is in neither list.
func (p *Plan) changedLinks(root string, before *schema.ResolvedSchema, live *index.Index, cand string, after *schema.ResolvedSchema, idx *index.Index) {
	was := map[DeadLink]integrity.BodyLink{}
	for _, l := range integrity.BodyLinks(root, before, index.Filter(live, index.StrayNodes(live))) {
		was[DeadLink{l.Node.ID(), l.Dest}] = l
	}
	for _, l := range integrity.BodyLinks(cand, after, index.Filter(idx, index.StrayNodes(idx))) {
		link := DeadLink{l.Node.ID(), l.Dest}
		old, known := was[link]
		if !known || old.Dead {
			continue
		}
		dead := l.Dead
		// The candidate leaves these trees out and the move never touches
		// them, so the live workspace answers.
		if dead && uncopied(l.Path) {
			_, err := fsio.Stat(root, filepath.Join(root, filepath.FromSlash(l.Path)))
			dead = err != nil
		}
		switch {
		case dead && !old.Outside:
			p.DeadLinks = append(p.DeadLinks, link)
		case l.Path != p.relocate(old.Path):
			p.MovedLinks = append(p.MovedLinks, MovedLink{link.ID, link.Link, old.Path, l.Path})
		}
	}
}

// relocate is where the move puts the file or folder at rel, or rel itself.
func (p *Plan) relocate(rel string) string {
	if to, ok := p.relocated[rel]; ok {
		return to
	}
	return rel
}

// uncopied reports a workspace path workspace.Candidate does not carry.
func uncopied(rel string) bool {
	if rel == ".khub/generated" || strings.HasPrefix(rel, ".khub/generated/") {
		return true
	}
	return slices.ContainsFunc(strings.Split(rel, "/"), func(part string) bool { return fsio.SkipDirs[part] })
}
