// The lens review: the state of every applicable lens of an entity, read from
// the lens verdicts `khub review --record` appends to its `x-khub-lenses` list.
//
// khub never answers a lens. It computes which lenses apply (exactly as
// `validate <type/slug>` lists them), what the current content and question
// are, and whether the last recorded verdict for each still holds; an agent,
// a person or a script answers the prompt. `check --require-lenses` gates on
// the result.

package integrity

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
	"github.com/endgame-build/khub/internal/trust"
)

// The lens states.
const (
	LensPass       = "pass"
	LensFail       = "fail"
	LensStale      = "stale"
	LensUnreviewed = "unreviewed"
)

// The verdicts a lens event may carry.
const (
	VerdictPass = "pass"
	VerdictFail = "fail"
)

// LensQ is a lens question's hash: the first 12 hex digits of a SHA-256 over
// the instruction text exactly as `validate` and `review` print it (the
// template's string with leading and trailing newlines trimmed). A verdict
// records it, so an edit of the question makes the verdict stale.
func LensQ(instruction string) string {
	sum := sha256.Sum256([]byte(instruction))
	return hex.EncodeToString(sum[:])[:12]
}

// LensState is one applicable lens and its state for one entity.
type LensState struct {
	template.LensView
	Q     string
	State string
}

// LensTarget is one entity a review covers: its file, its content revision
// (trust.Rev), its body, and every applicable lens with its state, in
// template order.
type LensTarget struct {
	Type, Slug, Path, Rev, Body string
	Lenses                      []LensState
}

// ID is the qualified id.
func (t LensTarget) ID() string { return t.Type + "/" + t.Slug }

// Open is the lenses not in state pass.
func (t LensTarget) Open() []LensState {
	out := []LensState{}
	for _, l := range t.Lenses {
		if l.State != LensPass {
			out = append(out, l)
		}
	}
	return out
}

// ReviewReport is `khub review`'s read: the targets, and the `--changed`
// paths that named no entity with an applicable lens.
type ReviewReport struct {
	Targets []LensTarget
	Skipped []string
}

// LensFinding is one applicable lens not in state pass on an active entity:
// the `lenses` bucket of `check --require-lenses`.
type LensFinding struct {
	Type, Slug, Lens, State string
}

// ID is the qualified id.
func (f LensFinding) ID() string { return f.Type + "/" + f.Slug }

// applicableLenses is the one definition of which lenses apply to an entity:
// the template's lenses whose `when` holds against the frontmatter with schema
// defaults resolved in, in template order. validate, review and check all
// call it. A nil template (none, or one that did not load) has none.
func applicableLenses(rtype *schema.ResolvedType, tpl *template.BodyTemplate, meta *omap.Map) []template.LensView {
	if tpl == nil {
		return []template.LensView{}
	}
	return tpl.ApplicableLenses(lensFront(rtype, meta))
}

// lensTemplates loads, per type that reads a template, the template — the
// load bodyFindings makes. A type whose template is absent, opted out or does
// not parse maps to nil: it has no lens to answer, and check reports the
// broken template on its own.
func lensTemplates(root string, resolved *schema.ResolvedSchema) map[string]*template.BodyTemplate {
	out := map[string]*template.BodyTemplate{}
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		if !rtype.ReadsTemplate() || rtype.TemplateName() == "" {
			continue
		}
		if tpl, err := template.LoadTemplate(root, rtype.TemplateName(), rtype.FieldNames()); err == nil {
			out[tname] = tpl
		}
	}
	return out
}

// lensStates reads each lens's state from the entity's lens events (under
// trust.LensKey; a verdict still in `verified` counts for nothing until
// `khub upgrade` moves it). Of the
// events for a lens whose `rev` and `q` both match now, the last in the list
// decides: pass or fail. With none matching, stale when the lens has any
// event, unreviewed when it has none. An event whose verdict is neither pass
// nor fail, or that is not WellFormed (a bad `by` or `at`), is no verdict.
func lensStates(lenses []template.LensView, meta *omap.Map, rev string) []LensState {
	byLens := map[string][]*omap.Map{}
	for _, e := range trust.LensEvents(meta) {
		code, isStr := e.Value("lens").(string)
		verdict, _ := e.Value("verdict").(string)
		if isStr && (verdict == VerdictPass || verdict == VerdictFail) && trust.WellFormed(e) {
			byLens[code] = append(byLens[code], e)
		}
	}
	out := make([]LensState, 0, len(lenses))
	for _, l := range lenses {
		q := LensQ(l.Instruction)
		events := byLens[l.Code]
		state := LensUnreviewed
		if len(events) > 0 {
			state = LensStale
		}
		for i := len(events) - 1; i >= 0; i-- {
			e := events[i]
			if e.Value("rev") == rev && e.Value("q") == q {
				state, _ = e.Value("verdict").(string)
				break
			}
		}
		out = append(out, LensState{LensView: l, Q: q, State: state})
	}
	return out
}

// lensTarget is one node's review target over a scan with bodies.
func lensTarget(resolved *schema.ResolvedSchema, valid *index.Index,
	templates map[string]*template.BodyTemplate, node index.Node) LensTarget {
	rtype, _ := resolved.Types.Get(node.Type)
	meta, body := valid.Meta[node], valid.Body[node]
	rev := trust.Rev(rtype, meta, body)
	return LensTarget{
		Type: node.Type, Slug: node.Slug, Path: valid.Paths[node], Rev: rev, Body: body,
		Lenses: lensStates(applicableLenses(rtype, templates[node.Type], meta), meta, rev),
	}
}

// skippablePath reports whether a path refusal means "no entity here", which
// a changed-file list holds routinely (a deleted file, code beside the
// workspace, a collection file): those paths are skipped, never refused.
func skippablePath(err error) bool {
	var located *errs.Located
	if !errors.As(err, &located) {
		return false
	}
	switch located.Code {
	case "path_not_entity", "path_is_collection", "path_outside_workspace":
		return true
	}
	return false
}

// changedNodes resolves the `--changed` paths as `get --path` does, over the
// unfiltered scan, and keeps the entities among valid. Each path, in argument
// order, maps to its node, or to the zero Node when it names no entity (a
// stray is none). Any other refusal (`unsafe_path`, an OS error) is returned.
func changedNodes(root, base string, scanned, valid *index.Index, paths []string) ([]index.Node, error) {
	resolve := entity.PathResolver(root, base, scanned)
	out := make([]index.Node, len(paths))
	for i, p := range paths {
		node, err := resolve(p)
		if err != nil {
			if skippablePath(err) {
				continue
			}
			return nil, err
		}
		if valid.Nodes[node] {
			out[i] = node
		}
	}
	return out, nil
}

// uniqueNodes is the nodes of changedNodes' result in sorted order, each once.
func uniqueNodes(byPath []index.Node) []index.Node {
	seen := map[index.Node]bool{}
	var nodes []index.Node
	for _, n := range byPath {
		if n != (index.Node{}) && !seen[n] {
			seen[n] = true
			nodes = append(nodes, n)
		}
	}
	index.SortNodes(nodes)
	return nodes
}

// Review is `khub review`'s read. Without changed (nil), every active entity
// of a templated type with at least one applicable lens. With it, the
// entities stored at those paths (base is the caller's working directory, as
// for `get --path`), drafts included; a path naming no entity, or one with no
// applicable lens, lands in Skipped.
func Review(root, base string, changed []string) (*ReviewReport, error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	scanned, err := index.BuildWithBodies(root, resolved)
	if err != nil {
		return nil, err
	}
	valid := index.Filter(scanned, index.StrayNodes(scanned))
	templates := lensTemplates(root, resolved)
	report := &ReviewReport{Targets: []LensTarget{}, Skipped: []string{}}
	if changed == nil {
		for _, node := range sortedNodes(valid) {
			rtype, _ := resolved.Types.Get(node.Type)
			if rtype.IsDraft(valid.Meta[node]) {
				continue
			}
			if t := lensTarget(resolved, valid, templates, node); len(t.Lenses) > 0 {
				report.Targets = append(report.Targets, t)
			}
		}
		return report, nil
	}
	byPath, err := changedNodes(root, base, scanned, valid, changed)
	if err != nil {
		return nil, err
	}
	hasLens := map[index.Node]bool{}
	for _, node := range uniqueNodes(byPath) {
		if t := lensTarget(resolved, valid, templates, node); len(t.Lenses) > 0 {
			report.Targets = append(report.Targets, t)
			hasLens[node] = true
		}
	}
	for i, node := range byPath {
		if !hasLens[node] {
			report.Skipped = append(report.Skipped, changed[i])
		}
	}
	return report, nil
}

// lensFindings is the `lenses` bucket: every applicable lens not in state
// pass, over the active entities, or only those stored at changed when it is
// not nil. skipped is the changed paths that name no entity, in argument
// order.
func lensFindings(root, base string, resolved *schema.ResolvedSchema, scanned, valid *index.Index,
	templates map[string]*template.BodyTemplate, changed []string) (out []LensFinding, skipped []string, err error) {
	nodes := sortedNodes(valid)
	skipped = []string{}
	if changed != nil {
		byPath, err := changedNodes(root, base, scanned, valid, changed)
		if err != nil {
			return nil, nil, err
		}
		nodes = uniqueNodes(byPath)
		for i, node := range byPath {
			if node == (index.Node{}) {
				skipped = append(skipped, changed[i])
			}
		}
	}
	out = []LensFinding{}
	for _, node := range nodes {
		rtype, _ := resolved.Types.Get(node.Type)
		if rtype.IsDraft(valid.Meta[node]) {
			continue
		}
		for _, l := range lensTarget(resolved, valid, templates, node).Lenses {
			if l.State != LensPass {
				out = append(out, LensFinding{Type: node.Type, Slug: node.Slug, Lens: l.Code, State: l.State})
			}
		}
	}
	return out, skipped, nil
}

// LensVerdict is one verdict of a reply, as `khub review --record` reads it.
// Index is its position in the reply's list; Rev and Q are the content
// revision and question hash the reviewer saw. PlanLensVerdicts fills Node.
type LensVerdict struct {
	Index                     int
	ID, Lens, Rev, Q, Verdict string
	Note                      string
	HasNote                   bool
	Node                      index.Node
}

// PlanLensVerdicts checks a reply against the workspace, all or nothing: each
// verdict's id must resolve, a fail must carry a note, its lens must apply
// to the entity now, its rev and q must be the current content revision and
// question hash, and no two verdicts may answer one lens of one entity. The
// first verdict that fails a check refuses the whole batch. On success each
// verdict carries its node. The caller holds the lock and scanned idx under
// it.
func PlanLensVerdicts(root string, resolved *schema.ResolvedSchema, idx *index.Index, verdicts []LensVerdict) error {
	valid := index.Filter(idx, index.StrayNodes(idx))
	templates := lensTemplates(root, resolved)
	type key struct {
		node index.Node
		lens string
	}
	first := map[key]int{}
	for i := range verdicts {
		v := &verdicts[i]
		node, err := entity.ResolveID(valid, v.ID)
		if err != nil {
			var located *errs.Located
			if errors.As(err, &located) {
				return errs.InVerdict(v.Index, located)
			}
			return err
		}
		id := node.Type + "/" + node.Slug
		if v.Verdict == VerdictFail && !v.HasNote {
			return errs.NoteRequired(v.Index, id, v.Lens)
		}
		rtype, _ := resolved.Types.Get(node.Type)
		meta, body := valid.Meta[node], valid.Body[node]
		lenses := applicableLenses(rtype, templates[node.Type], meta)
		at := slices.IndexFunc(lenses, func(l template.LensView) bool { return l.Code == v.Lens })
		if at < 0 {
			codes := make([]string, len(lenses))
			for j, l := range lenses {
				codes[j] = l.Code
			}
			return errs.LensNotApplicable(v.Index, v.Lens, id, codes)
		}
		if seen, dup := first[key{node, v.Lens}]; dup {
			return errs.DuplicateVerdict(v.Index, seen, id, v.Lens)
		}
		first[key{node, v.Lens}] = v.Index
		if rev := trust.Rev(rtype, meta, body); v.Rev != rev {
			return errs.StaleReply(v.Index, id, v.Rev, rev)
		}
		if q := LensQ(lenses[at].Instruction); v.Q != q {
			return errs.StaleQuestion(v.Index, id, v.Lens, v.Q, q)
		}
		v.Node = node
	}
	return nil
}
