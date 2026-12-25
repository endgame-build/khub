// Package rename is `khub schema migrate`: it moves the entities of a workspace
// to the names its schema declares now, and what else spells those names.
//
// The shape is `khub layout migrate`'s. The run is planned and validated on a
// copy of the workspace, a dry run is the default, and the execution publishes
// under the workspace lock through one journal, so it writes everything or
// nothing. It works on the files as they are and never asks git about them, so
// an uncommitted change is migrated with the rest and stays uncommitted.
package rename

import (
	"fmt"
	"slices"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/integrity"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/trust"
	"github.com/endgame-build/khub/internal/workspace"
)

// Options controls a run. Old is the schema whose names are compared with the
// current ones, nil when there is none to compare with. AcceptLoss are the
// dropped names to leave unread, as `type` or `type.name`. Without Execute
// nothing is written or locked.
type Options struct {
	Execute    bool
	Old        *schema.ResolvedSchema
	AcceptLoss []string
}

// Plan is what a run will do, or did. Renames and Values count the entities
// that hold each former name and value, and Dropped those that hold a value the
// schema stopped allowing since Options.Old. Unjudged are the entities whose value
// may have gone away with an earlier rename. Lapsed are the ids whose review counted
// before the names changed and does not after. Undeclared are the keys the
// entities still hold that the schema does not declare, as `check` lists them,
// and Unread the entity files khub cannot read. Unmatched are the accepted
// names that are no loss.
type Plan struct {
	Renames    []migrate.RenameUse
	Values     []migrate.ValueUse
	Dropped    []migrate.DroppedValue
	Unjudged   migrate.Unjudged
	Migrated   []migrate.Entity
	Lapsed     []string
	Queries    []migrate.Reference
	Templates  []migrate.Reference
	Losses     []errs.Loss
	Undeclared []integrity.UndeclaredKey
	Unread     []string
	Unmatched  []string
	Executed   bool

	changes []workspace.FileChange
	dirs    []string
}

// Idle reports whether the run has nothing to write.
func (p *Plan) Idle() bool { return len(p.changes) == 0 }

// Migrate plans the move to the current names and, with opt.Execute, performs
// it. A real run plans again under the workspace lock.
func Migrate(root string, opt Options) (*Plan, error) {
	if !opt.Execute {
		return plan(root, opt)
	}
	return fsio.Locked(root, func() (*Plan, error) {
		p, err := plan(root, opt)
		if err != nil {
			return nil, err
		}
		if err := workspace.PublishChanges(root, p.changes, p.dirs, workspace.MigrateJournal); err != nil {
			return nil, err
		}
		p.Executed = true
		return p, nil
	})
}

func plan(root string, opt Options) (p *Plan, err error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	if err := workspace.RefuseMigrateJournal(root); err != nil {
		return nil, err
	}
	candidate, before, dirs, cleanup, err := workspace.Candidate(root, resolved, "khub schema migrate")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	defer func() { err = workspace.RealPaths(err, candidate, root) }()

	was, err := index.BuildWithBodies(candidate, resolved)
	if err != nil {
		return nil, err
	}
	valid := index.Filter(was, index.StrayNodes(was))
	p = &Plan{Lapsed: []string{}, Losses: []errs.Loss{}, Unread: was.Malformed}
	p.Renames, p.Values = migrate.Uses(resolved, valid)
	if p.Queries, p.Templates, err = migrate.References(candidate, opt.Old, resolved, workspace.WriteCandidate); err != nil {
		return nil, err
	}
	moved, err := migrate.Renames(candidate, opt.Old, resolved, workspace.WriteCandidate)
	if err != nil {
		return nil, err
	}
	if stops := migrate.Blocking(moved.Conflicts); len(stops) > 0 {
		return nil, errs.MigrationStopped(stops)
	}
	p.Migrated = moved.Migrated
	if err := p.compare(candidate, root, resolved, opt); err != nil {
		return nil, err
	}
	is, err := index.BuildWithBodies(candidate, resolved)
	if err != nil {
		return nil, err
	}
	if !slices.Equal(was.Order, is.Order) || !slices.Equal(was.Malformed, is.Malformed) {
		return nil, errs.New("migrate_invalid", fmt.Sprintf(
			"Refusing to migrate: the copy khub rewrote reads back as %d entities where the workspace has %d", len(is.Order), len(was.Order)))
	}
	if err := p.placed(candidate, is, opt); err != nil {
		return nil, err
	}
	valid = index.Filter(is, index.StrayNodes(is))
	p.Undeclared = integrity.UndeclaredKeys(resolved, valid)
	p.Dropped, p.Unjudged = migrate.Unlisted(opt.Old, resolved, valid)
	p.lapsedReviews(resolved, was, is)
	if p.changes, p.dirs, err = workspace.CandidateChanges(candidate, before, dirs); err != nil {
		return nil, err
	}
	// A copy must not hide an unsafe link in the workspace, so a dry run looks
	// at the real paths too.
	for _, c := range p.changes {
		if _, err := workspace.ReadFileState(root, c.Path); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// compare fills Losses with what the schema dropped since opt.Old while
// entities hold it, and refuses while one is not accepted by name.
func (p *Plan) compare(candidate, root string, resolved *schema.ResolvedSchema, opt Options) error {
	if opt.Old == nil {
		return nil
	}
	losses, err := evolve.Losses(candidate, root, opt.Old, resolved)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(losses, func(l errs.Loss) bool { return !slices.Contains(opt.AcceptLoss, l.ID()) }) {
		for i := range losses {
			losses[i].Added = added(opt.Old, resolved, losses[i])
		}
		return errs.UndeclaredRename(losses)
	}
	p.Losses = append(p.Losses, losses...)
	return nil
}

// placed refuses while an entity opt.Old read is not in is, the scan after the
// renames, and its type is not given up.
func (p *Plan) placed(candidate string, is *index.Index, opt Options) error {
	if opt.Old == nil {
		return nil
	}
	unseen, err := evolve.Unseen(candidate, opt.Old, is)
	if err != nil {
		return err
	}
	accepted, stops := workspace.AcceptUnseen(opt.AcceptLoss, unseen)
	if len(stops) > 0 {
		return errs.MigrationUnseen(stops)
	}
	p.Losses = append(p.Losses, accepted...)
	p.Unmatched = workspace.UnmatchedLosses(opt.AcceptLoss, p.Losses)
	return nil
}

// added are the names of l's kind that the schema, or l's type, gained since
// old. A rename that is declared is not a gain. A key inside an object field
// has none, because khub renames no such key.
func added(old, cur *schema.ResolvedSchema, l errs.Loss) []string {
	out := []string{}
	if l.Kind == evolve.KindType {
		for _, name := range cur.Types.Keys() {
			if !old.Types.Has(name) {
				out = append(out, name)
			}
		}
		return out
	}
	was, _ := evolve.Renamed(old, cur).Types.Get(l.Type)
	is, _ := cur.Types.Get(l.Type)
	if was.Declares(l.Name) || len(was.FormerNames(l.Name)) > 0 {
		names := is.Attributes.Keys()
		if l.Kind == evolve.KindRelation {
			names = is.Relations.Keys()
		}
		for _, name := range names {
			if !was.Declares(name) {
				out = append(out, name)
			}
		}
	}
	return out
}

// lapsedReviews lists the migrated entities with a review that counted under
// the former names and does not under the current ones. The revision a review
// records covers the names of the fields.
func (p *Plan) lapsedReviews(resolved *schema.ResolvedSchema, was, is *index.Index) {
	former := map[string]*schema.ResolvedType{}
	for _, e := range p.Migrated {
		n, ok := nodeOf(was, e.ID)
		if !ok {
			continue
		}
		rtype, _ := resolved.Types.Get(n.Type)
		if former[n.Type] == nil {
			former[n.Type] = underFormerNames(rtype)
		}
		lapsed := map[int]bool{}
		for _, s := range trust.Superseded(rtype, is.Meta[n], is.Body[n]) {
			lapsed[s.Index] = true
		}
		for _, s := range trust.Superseded(former[n.Type], was.Meta[n], was.Body[n]) {
			delete(lapsed, s.Index)
		}
		if len(lapsed) > 0 {
			p.Lapsed = append(p.Lapsed, e.ID)
		}
	}
}

func nodeOf(idx *index.Index, id string) (index.Node, bool) {
	for i, r := range id {
		if r == '/' {
			n := index.Node{Type: id[:i], Slug: id[i+1:]}
			return n, idx.Nodes[n]
		}
	}
	return index.Node{}, false
}

// underFormerNames is t with every former name declared beside the current
// ones, which is how the content read before the rename.
func underFormerNames(t *schema.ResolvedType) *schema.ResolvedType {
	out := *t
	out.Attributes = schema.NewOrdered[*schema.ResolvedAttribute]()
	for _, name := range t.Attributes.Keys() {
		a, _ := t.Attributes.Get(name)
		out.Attributes.Set(name, a)
	}
	for _, name := range t.FieldNames() {
		for _, old := range t.FormerNames(name) {
			out.Attributes.Set(old, &schema.ResolvedAttribute{Name: old, BaseType: "text"})
		}
	}
	return &out
}
