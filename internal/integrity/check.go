// The `check` gate — src/khub/core/integrity.py:402-777.
//
// check is graph-wide over the active (not `status: draft`) subgraph. It
// computes required-completeness from the schema, never from the status
// (REQ-INT002-05), and finds the structural gaps that define it:
// active-but-incomplete entities, drafts that cannot satisfy a required
// relation, orphans, dangling edges, stray files, misplaced files, malformed
// files, and edge cycles.

package integrity

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/graph"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/project"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
	"github.com/endgame-build/khub/internal/trust"
)

// Incomplete is integrity.Incomplete: an active entity missing required fields
// and/or required relations.
type Incomplete struct {
	Type             string
	Slug             string
	MissingFields    []string
	MissingRelations []string
}

// ID is Incomplete.id.
func (i Incomplete) ID() string { return i.Type + "/" + i.Slug }

// Dangling is integrity.Dangling: a stored relation value that no longer
// resolves to an existing entity.
type Dangling struct {
	Type      string
	Slug      string
	Predicate string
	Target    string
}

// ID is Dangling.id.
func (d Dangling) ID() string { return d.Type + "/" + d.Slug }

// Expiry is one expired entity: its qualified id and project.ExpiredReason.
// The JSON `expired` bucket lists the ids alone.
type Expiry struct {
	ID     string
	Reason string
}

// Misplaced is integrity.Misplaced: a file that CLAIMS to be an entity but sits
// where no layout looks.
//
// The mirror of a stray: a stray is a non-entity inside a layout, this is an
// entity outside every layout. It is the only shape of breakage the scan cannot
// see by construction — the globs follow the schema, so a file the schema does
// not cover is not "absent", it is unscanned, and every gate passes over it.
type Misplaced struct {
	Path     string
	Type     string
	Expected string
}

// RetentionHit is one entity past its type's retention rule: its effective date
// (`updated`, else `created`) is more than the rule's days old and, under
// `no_outbound`, it has no outbound edge. A candidate for removal, reported and
// never acted on.
type RetentionHit struct {
	Type    string
	Slug    string
	Date    string // the effective date, YYYY-MM-DD
	AgeDays int
}

// ID is RetentionHit.id.
func (e RetentionHit) ID() string { return e.Type + "/" + e.Slug }

// AliasConflict is one alias that names more than one entity: two or more
// entities declare it, or it is some other entity's slug. Either way an ID
// lookup through it is ambiguous or silently lands on the slug's owner.
type AliasConflict struct {
	Alias     string
	Claimants []string // qualified ids, sorted
}

// SharedName is one name that two or more entities of a type hold as a name,
// title or alias, at least one of them as its name or title.
type SharedName struct {
	Type     string
	Name     string
	Entities []string // qualified ids, sorted
}

// CheckReport is integrity.CheckReport: the graph-wide structural verdict —
// empty everywhere means pass.
//
// Deliberately NOT shared with ValidateReport: `check` is graph-wide and
// `validate` is per-entity, and collapsing them would make a missing required
// field block capture.
type CheckReport struct {
	Incomplete []Incomplete
	Orphans    []string
	Dangling   []Dangling
	Strays     []string
	// Template files no type claims — the mirror of a stray entity file: a
	// stray is a non-entity inside a type's layout, this is a template inside
	// .khub/templates/ that no type's effective template name (declared, or
	// the type's own name by convention) resolves to. The one it usually
	// catches is a renamed template, which would otherwise silently disable
	// both add's scaffolding and validate's body contract.
	StrayTemplates []string
	// A declared `template:` name resolving to no file — the renamed-template
	// hole seen from the claiming side. A `check` finding rather than a schema
	// load error: capture is never blocked, so a broken template link must not
	// take `add` down with it. Entries are "<type>: .khub/templates/<name>.yaml".
	MissingTemplates []string
	// A template that exists but does not parse — one finding against the
	// TYPE (slug "*", field "template"), never repeated per body it was meant
	// to judge. A contract that does not parse cannot judge a body, so that
	// type's shape and rule checks go quiet while every other finding lands.
	TemplateInvalid []FieldError
	// A body whose required headings are missing or out of order: not the
	// document it claims to be. Fails the gate.
	BodyShape []FieldError
	// A body whose prose does not satisfy a section rule: that document,
	// unfinished. Informational — never consulted by Passed, `--strict`
	// included. Every rule a template gained would otherwise turn a green
	// corpus red on upgrade, which is the one thing that would stop anyone
	// from declaring a rule at all.
	Thin      []FieldError
	Cycles    [][]string
	Malformed []string
	// Orphans are informational by default — a fully disconnected entity can be
	// legitimate (a dormant client whose engagements were archived). Strict makes
	// a fully connected graph a gate requirement.
	Strict bool
	// Dangling reports suppressed because their target type's collection file is
	// malformed — derivative noise rolled into the malformed finding.
	SuppressedDangling int
	// Singleton types declared required with no node on disk at all (absent, or
	// present-but-stray). A drafted one is reported by DraftSingletons instead —
	// it is right there on disk, and saying "missing" sent people hunting for a
	// file they had.
	MissingSingletons []string
	// ANY singleton present on disk but unpublished. Not restricted to required
	// types: a drafted optional singleton silently leaves the active subgraph,
	// and reporting it nowhere meant `check` passed while the workspace had
	// quietly lost a document.
	DraftSingletons []string
	// The subset of DraftSingletons whose type is required — the only drafts that
	// fail the gate, since an unpublished PRD must not turn the whole gate green.
	DraftRequiredSingletons []string
	// Files declaring a known type that live outside every declared layout — an
	// entity the scan never reaches. See Misplaced.
	Misplaced []Misplaced
	// Aliases that name more than one entity. Fails the gate.
	AliasConflicts []AliasConflict
	// Active entities whose authored `stale_after` has passed, or does not
	// parse (OKF §5.5: never fresh). Computed always; a gate only under
	// StaleGate (`check --stale`).
	Expired   []Expiry
	StaleGate bool
	// Active entities and their review tier (trust.Tier), every one of them;
	// TierGate ("machine" or "human", "" for off) turns those below it into a
	// failing finding (`check --require-verified`).
	BelowTier []TierFinding
	TierGate  string
	// Applicable lenses not in state pass, filled only under LensGate
	// (`check --require-lenses`), over the active entities or the changed
	// ones. Fails the gate when non-empty.
	Lenses   []LensFinding
	LensGate bool
	// The `--changed` paths that named no entity, in argument order. Not a
	// finding: the CLI notes them on stderr, since a path read from the wrong
	// directory judges nothing.
	LensSkipped []string
	// Review events whose recorded `rev` no longer matches the content: the
	// review saw an earlier version. Informational, like Thin.
	Superseded []SupersededVerification
	// Entities past their type's policy `retention` rule. Informational —
	// never consulted by Passed, `--strict` included: the clock alone moves an
	// entity into this bucket, and a gate that turns red with no change to the
	// workspace would fail every CI run on the day a meeting turns N days old.
	Retention []RetentionHit
	// Names two or more entities of one type hold. Informational — never
	// consulted by Passed, `--strict` included: a name is no lookup key, so a
	// shared one breaks nothing, and two meetings may carry one title.
	SharedNames []SharedName

	// Leftovers: keys no schema element declares, and files whose `type` the
	// schema does not know (see leftovers.go). Informational — a key may be an
	// extension, and a repository may hold Markdown of its own that has a type.
	UndeclaredKeys []UndeclaredKey
	UnknownTypes   []UnknownType
	// Schema fields that share a name with a write verb's own flag, so that
	// verb can never set them. The CLI fills it (it owns the flags); a schema
	// defect, so it fails the gate.
	FlagShadowed []FlagShadow
	// Body mentions with no edge behind them, filled only when the audit was
	// asked for (MentionsRun). Suggestions, never findings: never consulted
	// by Passed, `--strict` included.
	Mentions    []Mention
	MentionsRun bool
	// Findings a policy `waive` entry accepts, moved out of their bucket and
	// kept visible here with the reason. Never consulted by Passed.
	Waived []Waived
	// Waivers no finding matched — the finding was fixed, the entity renamed
	// or removed, or the waiver mistyped. Fails the gate, so a waiver cannot
	// rot into a standing exemption for whatever later reappears.
	StaleWaivers []StaleWaiver
}

// Waived is one finding a policy waiver accepts. Finding names the bucket it
// was moved out of; Detail is the finding itself, as that bucket holds it
// (Incomplete, Dangling, FieldError, or an orphan's qualified id).
type Waived struct {
	Type    string
	Slug    string
	Finding string
	Reason  string
	Detail  any
}

// ID is Waived.id.
func (w Waived) ID() string { return w.Type + "/" + w.Slug }

// StaleWaiver is a policy waiver that matched no finding. Cause says why:
// StaleNoMatch, or StaleOrphanExempt for an `orphans` waiver on a type that
// declares `orphan: true` and so never has one.
type StaleWaiver struct {
	Type    string
	Slug    string
	Finding string
	Reason  string
	Cause   string
}

// StaleWaiver causes.
const (
	StaleNoMatch      = "no_match"
	StaleOrphanExempt = "orphan_exempt"
)

// ID is StaleWaiver.id.
func (w StaleWaiver) ID() string { return w.Type + "/" + w.Slug }

// CheckOptions selects check's opt-in passes.
type CheckOptions struct {
	// Strict fails the gate on orphans too.
	Strict bool
	// Mentions runs the body-mention audit (see mentions.go).
	Mentions bool
	// Lenses fills the `lenses` bucket and makes it gate
	// (`check --require-lenses`). Changed, when not nil, limits it to the
	// entities stored at those paths, resolved as `get --path` resolves them
	// from Base; a path that names no entity lands in LensSkipped.
	Lenses  bool
	Changed []string
	Base    string
}

// FlagShadow is one field a write verb's flag shadows: Commands are the verbs
// (`add`, `edit`) whose own --<Field> flag wins over it.
type FlagShadow struct {
	Type, Field string
	Commands    []string
}

// SupersededVerification is one `verified` event (Event, its index in the
// list) whose `rev` no longer matches the entity's content.
type SupersededVerification struct {
	Type, Slug string
	Event      int
	By, Rev    string // Rev is "" for an event that recorded none
	Reason     string // trust.ReasonRev or trust.ReasonGenerated
}

// ID is SupersededVerification.id.
func (s SupersededVerification) ID() string { return s.Type + "/" + s.Slug }

// Passed is CheckReport.passed.
func (r *CheckReport) Passed() bool {
	if r.Strict && len(r.Orphans) > 0 {
		return false
	}
	if r.StaleGate && len(r.Expired) > 0 {
		return false
	}
	if len(r.BelowGate()) > 0 {
		return false
	}
	if len(r.FlagShadowed) > 0 {
		return false
	}
	if r.LensGate && len(r.Lenses) > 0 {
		return false
	}
	return len(r.Incomplete) == 0 &&
		len(r.Dangling) == 0 &&
		len(r.Strays) == 0 &&
		len(r.StrayTemplates) == 0 &&
		len(r.MissingTemplates) == 0 &&
		len(r.TemplateInvalid) == 0 &&
		len(r.BodyShape) == 0 &&
		len(r.Cycles) == 0 &&
		len(r.Malformed) == 0 &&
		len(r.MissingSingletons) == 0 &&
		len(r.DraftRequiredSingletons) == 0 &&
		len(r.Misplaced) == 0 &&
		len(r.AliasConflicts) == 0 &&
		len(r.StaleWaivers) == 0
}

// Check is integrity.check: walk the active subgraph for completeness,
// orphans, dangling, strays, cycles.
//
// Strays are dropped from the working index up front, so every downstream check
// — edge resolution, degree, completeness — sees only real entities: an edge
// that points at a stray dangles instead of silently resolving to a non-entity.
// A file that could not be parsed is a malformed entry, not a node, and fails
// the check.
func Check(root string, strict bool, now time.Time) (*CheckReport, error) {
	return CheckWith(root, CheckOptions{Strict: strict}, now)
}

// CheckWith is Check with the opt-in passes selectable.
func CheckWith(root string, opts CheckOptions, now time.Time) (*CheckReport, error) {
	strict := opts.Strict
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	scanned, err := index.BuildWithBodies(root, resolved) // bodies feed trust.Rev
	if err != nil {
		return nil, err
	}
	strays := index.StrayNodes(scanned)
	valid := index.Filter(scanned, strays)
	g := graph.BuildGraph(valid)
	entityNodes := sortedNodes(valid)

	incomplete := incompleteEntities(resolved, valid, entityNodes)
	dangling := danglingEdges(resolved, valid, entityNodes)

	// A malformed COLLECTION file removes every row of its type at once, so each
	// edge into that type would dangle derivatively — suppress those and count
	// them: the actionable error is "fix the file", not N dangles burying it.
	// `check` still fails on the malformed entry itself.
	malformedSet := map[string]bool{}
	for _, p := range scanned.Malformed {
		malformedSet[p] = true
	}
	brokenTypes := map[string]bool{}
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		if rtype.Storage.Layout == schema.LayoutCollection && malformedSet[rtype.CollectionRelpath()] {
			brokenTypes[tname] = true
		}
	}
	suppressed := 0
	if len(brokenTypes) > 0 {
		kept := []Dangling{}
		for _, d := range dangling {
			if derivativeDangle(resolved, d, brokenTypes) {
				suppressed++
			} else {
				kept = append(kept, d)
			}
		}
		dangling = kept
	}

	// A type declaring `orphan: true` is exempt. The sweep asks "was this
	// captured and never wired in?", which presupposes an author who could have
	// wired it — false for a narrative root nothing points at by design. The
	// exemption is declared per type, never inferred from `layout: singleton`: a
	// singleton that DOES carry relations must still be swept. No signal is lost
	// either way — a missing required edge is required-completeness's finding,
	// and it names the field.
	orphans := []string{}
	for _, n := range entityNodes {
		rtype, _ := resolved.Types.Get(n.Type)
		if g.InDegree(n) == 0 && g.OutDegree(n) == 0 && !rtype.Orphan {
			orphans = append(orphans, n.ID())
		}
	}

	// Include self references in the cycle projection only; orphan degrees
	// and walks keep their existing self-edge-free graph.
	cycles := graphCycles(graph.BuildCycleGraph(valid), resolved)

	strayLocators := map[string]bool{}
	for n := range strays {
		strayLocators[strayLocator(root, scanned, n)] = true
	}
	strayPaths := sortedKeys(strayLocators)

	// A singleton gap is one the graph cannot express as incompleteness, so
	// report it directly. Two distinct conditions, deliberately not conflated:
	//   missing — no node on disk at all, and the type is required.
	//   draft   — present but unpublished. Swept for EVERY singleton.
	// Only a drafted REQUIRED singleton fails the gate: a draft is unpublished,
	// and the sibling rule already says a draft target never satisfies a required
	// relation, so it cannot satisfy its own type's requiredness either.
	var singletons []string
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		if rtype.Storage.Layout == schema.LayoutSingleton {
			singletons = append(singletons, tname)
		}
	}
	draftSingletons := []string{}
	missingSingletons := []string{}
	for _, tname := range singletons {
		rtype, _ := resolved.Types.Get(tname)
		node := index.Node{Type: tname, Slug: tname}
		if valid.Nodes[node] {
			if rtype.IsDraft(valid.Meta[node]) {
				draftSingletons = append(draftSingletons, tname)
			}
		} else if rtype.Required {
			missingSingletons = append(missingSingletons, tname)
		}
	}
	sort.Strings(draftSingletons)
	sort.Strings(missingSingletons)
	draftRequired := []string{}
	for _, tname := range draftSingletons {
		rtype, _ := resolved.Types.Get(tname)
		if rtype.Required {
			draftRequired = append(draftRequired, tname)
		}
	}

	misplaced, outside, err := misplacedFiles(root, resolved)
	if err != nil {
		return nil, err
	}
	if extra := templatedMisplaced(scanned); len(extra) > 0 {
		misplaced = append(misplaced, extra...)
		sort.SliceStable(misplaced, func(i, j int) bool { return misplaced[i].Path < misplaced[j].Path })
	}
	strayTemplates, missingTemplates, err := templateFindings(root, resolved)
	if err != nil {
		return nil, err
	}
	// Bodies, over every valid node of every templated type — the same pass
	// validate runs, whole-workspace.
	body := bodyFindings(root, resolved, valid, nil)
	var mentions []Mention
	if opts.Mentions {
		mentions = mentionSuggestions(resolved, valid, g, entityNodes, body.templates)
	}
	expired := expiredEntities(resolved, valid, entityNodes, now)
	report := &CheckReport{
		Mentions:                mentions,
		MentionsRun:             opts.Mentions,
		TemplateInvalid:         body.templateInvalid,
		BodyShape:               body.shape,
		Thin:                    body.gaps,
		Incomplete:              incomplete,
		Orphans:                 orphans,
		Dangling:                dangling,
		Strays:                  strayPaths,
		Cycles:                  cycles,
		Malformed:               append([]string{}, scanned.Malformed...),
		Strict:                  strict,
		SuppressedDangling:      suppressed,
		DraftRequiredSingletons: draftRequired,
		MissingSingletons:       missingSingletons,
		DraftSingletons:         draftSingletons,
		Misplaced:               misplaced,
		StrayTemplates:          strayTemplates,
		MissingTemplates:        missingTemplates,
		AliasConflicts:          aliasConflicts(valid, entityNodes),
		Expired:                 expired,
		BelowTier:               tiers(resolved, valid, entityNodes),
		Superseded:              supersededVerifications(resolved, valid, entityNodes),
		Retention:               retentionHits(resolved, valid, g, entityNodes, now),
		SharedNames:             sharedNames(valid),
		UndeclaredKeys:          undeclaredKeys(resolved, valid, entityNodes),
		UnknownTypes:            unknownTypes(root, resolved, scanned, strays, outside),
	}
	if opts.Lenses {
		report.LensGate = true
		report.Lenses, report.LensSkipped, err = lensFindings(root, opts.Base, resolved, scanned, valid, body.templates, opts.Changed)
		if err != nil {
			return nil, err
		}
	}
	applyWaivers(resolved, valid, report)
	return report, nil
}

// IncompleteIn is check's `incomplete` bucket over an index the caller has
// already scanned and stripped of strays, as Check strips them: the same
// verdicts, in the same order, with the same waivers applied, and none of
// check's other passes. It exists so a reader that needs only completeness —
// the serve page marking rows incomplete — scans the tree once instead of
// twice; the definition stays here, in one place.
func IncompleteIn(resolved *schema.ResolvedSchema, valid *index.Index) []Incomplete {
	r := &CheckReport{Incomplete: incompleteEntities(resolved, valid, sortedNodes(valid))}
	applyWaivers(resolved, valid, r)
	return r.Incomplete
}

// applyWaivers moves every finding a policy `waive` entry names out of its
// bucket into Waived, and reports each waiver that matched nothing as stale.
//
// A waiver covers its whole bucket for that entity: every dangling edge it
// holds, every body finding. Matching runs regardless of --strict — an orphan
// is an orphan whether or not the gate counts it, so its waiver is never
// stale for want of the flag.
//
// An `incomplete` waiver on an entity that is present but a draft is dormant:
// neither matched nor stale. Drafts are exempt from required-completeness, so
// the finding cannot arise while the entity is unpublished — and a draft
// toggle alone must not move the gate, in either direction: drafting the
// entity would otherwise fail check on a stale waiver, and deleting the
// waiver to clear that would fail it again on re-publish. `incomplete` is the
// only waivable bucket that skips drafts; orphans, dangling edges and body
// findings are reported for drafts too.
func applyWaivers(resolved *schema.ResolvedSchema, valid *index.Index, r *CheckReport) {
	type key struct{ typ, slug, finding string }
	reasons := map[key]string{}
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		for _, w := range rtype.Waivers {
			reasons[key{tname, w.Slug, w.Finding}] = w.Reason
		}
	}
	r.Waived = []Waived{}
	r.StaleWaivers = []StaleWaiver{}
	if len(reasons) == 0 {
		return
	}
	matched := map[key]bool{}
	// waive reports whether the finding is waived, recording it if so.
	waive := func(finding, typ, slug string, detail any) bool {
		k := key{typ, slug, finding}
		reason, ok := reasons[k]
		if !ok {
			return false
		}
		matched[k] = true
		r.Waived = append(r.Waived, Waived{Type: typ, Slug: slug, Finding: finding, Reason: reason, Detail: detail})
		return true
	}
	// In the order check emits the buckets (schema.WaivableFindings).
	r.Incomplete = keep(r.Incomplete, func(i Incomplete) bool { return !waive("incomplete", i.Type, i.Slug, i) })
	r.Orphans = keep(r.Orphans, func(id string) bool {
		typ, slug, _ := strings.Cut(id, "/")
		return !waive("orphans", typ, slug, id)
	})
	r.Dangling = keep(r.Dangling, func(d Dangling) bool { return !waive("dangling", d.Type, d.Slug, d) })
	r.BodyShape = keep(r.BodyShape, func(e FieldError) bool { return !waive("body_shape", e.Type, e.Slug, e) })
	r.Thin = keep(r.Thin, func(e FieldError) bool { return !waive("thin", e.Type, e.Slug, e) })

	// Ontology declaration order, then the order the waivers were written.
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		for _, w := range rtype.Waivers {
			if matched[key{tname, w.Slug, w.Finding}] {
				continue
			}
			node := index.Node{Type: tname, Slug: w.Slug}
			if w.Finding == "incomplete" && valid.Nodes[node] && rtype.IsDraft(valid.Meta[node]) {
				continue // dormant while the entity is a draft
			}
			cause := StaleNoMatch
			if w.Finding == "orphans" && rtype.Orphan {
				cause = StaleOrphanExempt
			}
			r.StaleWaivers = append(r.StaleWaivers,
				StaleWaiver{Type: tname, Slug: w.Slug, Finding: w.Finding, Reason: w.Reason, Cause: cause})
		}
	}
}

// keep returns the items pred accepts, in order, never nil.
func keep[T any](items []T, pred func(T) bool) []T {
	out := make([]T, 0, len(items))
	for _, it := range items {
		if pred(it) {
			out = append(out, it)
		}
	}
	return out
}

// retentionHits sweeps every type declaring a policy `retention` rule. Drafts
// count, as they do for the orphan sweep: an abandoned draft is the likeliest
// end-of-life candidate of all. The date is `updated`, else `created`, the
// first that parses (project.Age); an entity with neither is never reported.
//
// What counts as outbound for `no_outbound` is the graph's out-degree: a
// stored edge that resolves, to any entity, a draft included, or a path
// reference to an entity's file. A derived inverse is not stored on this
// entity and does not count; a self-loop is dropped from the graph; a dangling
// value or a path reference to a non-entity file is no edge.
func retentionHits(resolved *schema.ResolvedSchema, valid *index.Index, g *graph.Graph,
	nodes []index.Node, now time.Time) []RetentionHit {
	out := []RetentionHit{}
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		rule := rtype.Retention
		if rule == nil {
			continue
		}
		date, age, ok := project.Age(valid.Meta[n], now)
		if !ok || age <= rule.Days {
			continue
		}
		if rule.NoOutbound && g.OutDegree(n) > 0 {
			continue
		}
		out = append(out, RetentionHit{Type: n.Type, Slug: n.Slug, Date: date.Format("2006-01-02"), AgeDays: age})
	}
	return out
}

// supersededVerifications lists every review event that saw an earlier
// version of its entity: one whose rev moved, or one older than the
// content's generated.at (OKF §5.3).
func supersededVerifications(resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node) []SupersededVerification {
	out := []SupersededVerification{}
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		events := trust.Events(idx.Meta[n])
		for _, s := range trust.Superseded(rtype, idx.Meta[n], idx.Body[n]) {
			by, _ := events[s.Index].Get("by")
			rev := ""
			if r, has := events[s.Index].Get("rev"); has && r != nil {
				rev = pyStr(r)
			}
			out = append(out, SupersededVerification{
				Type: n.Type, Slug: n.Slug, Event: s.Index, By: pyStr(by), Rev: rev, Reason: s.Reason,
			})
		}
	}
	return out
}

// TierFinding is one active entity and its review tier.
type TierFinding struct {
	Type, Slug, Trust string
}

// ID is TierFinding.id.
func (f TierFinding) ID() string { return f.Type + "/" + f.Slug }

// BelowGate is the tier gate's finding: the active entities below TierGate,
// none while the gate is off.
func (r *CheckReport) BelowGate() []TierFinding {
	out := []TierFinding{}
	if r.TierGate == "" {
		return out
	}
	for _, f := range r.BelowTier {
		if trust.Rank(f.Trust) < trust.Rank(r.TierGate) {
			out = append(out, f)
		}
	}
	return out
}

// tiers lists every active entity with its review tier.
func tiers(resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node) []TierFinding {
	out := []TierFinding{}
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		if !rtype.IsDraft(idx.Meta[n]) {
			out = append(out, TierFinding{n.Type, n.Slug, trust.Tier(rtype, idx.Meta[n], idx.Body[n])})
		}
	}
	return out
}

// expiredEntities lists the active entities whose `stale_after` has passed:
// an authored expiry, apart from the age staleness `khub stale` reports.
func expiredEntities(resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node, now time.Time) []Expiry {
	out := []Expiry{}
	for _, n := range nodes {
		rtype, _ := resolved.Types.Get(n.Type)
		if !rtype.IsDraft(idx.Meta[n]) && project.Expired(idx.Meta[n], now) {
			out = append(out, Expiry{n.ID(), project.ExpiredReason(idx.Meta[n])})
		}
	}
	return out
}

// aliasConflicts groups every declared alias case-insensitively, the way ID
// lookup matches it, and reports each one naming more than one entity: a
// second claimant, or another entity whose slug it is. An entity whose alias
// repeats its own slug conflicts with nothing. Drafts count: lookup resolves
// their aliases too, so a draft claimant makes the alias just as ambiguous.
func aliasConflicts(valid *index.Index, nodes []index.Node) []AliasConflict {
	spelling := map[string]string{}
	claimants := map[string]map[string]bool{}
	var keys []string
	for _, n := range nodes {
		for _, a := range index.AliasesOf(valid.Meta[n]) {
			k := index.Casefold(a)
			if claimants[k] == nil {
				claimants[k] = map[string]bool{}
				spelling[k] = a
				keys = append(keys, k)
			}
			claimants[k][n.ID()] = true
		}
	}
	sort.Strings(keys)
	out := []AliasConflict{}
	for _, k := range keys {
		ids := claimants[k]
		if slug, ok := valid.CanonicalSlug(spelling[k]); ok {
			for t := range valid.TypesBySlug[slug] {
				ids[t+"/"+slug] = true
			}
		}
		if len(ids) > 1 {
			out = append(out, AliasConflict{Alias: spelling[k], Claimants: sortedKeys(ids)})
		}
	}
	return out
}

// sharedNames lists the names two or more entities of one type hold, matched as
// add matches them (index.SharedNames).
func sharedNames(valid *index.Index) []SharedName {
	out := []SharedName{}
	for _, s := range valid.SharedNames() {
		ids := make([]string, len(s.Nodes))
		for i, n := range s.Nodes {
			ids[i] = n.ID()
		}
		out = append(out, SharedName{Type: s.Type, Name: s.Name, Entities: ids})
	}
	return out
}

// skipDir is integrity._SKIP_DIRS: the shared prune list plus khub's own
// control directory.
func skipDir(name string) bool { return name == ".khub" || fsio.SkipDirs[name] }

// templateFindings sweeps the template link both ways.
//
// Strays: .khub/templates/*.yaml no type claims. Claimed = some type's
// effective template name resolves to the file's stem — a declared `template:`
// name or, by convention, the type's own name. A type declaring `template:
// false` claims its conventional stem too: the opt-out deliberately leaves
// that file unused, and the documented way to keep a template around must not
// fail the gate.
//
// Missing: a declared `template:` name resolving to no file — the
// renamed-template hole seen from the claiming side. The convention stays
// soft (absence just means "not templated"), but an explicit name pointing at
// nothing would silently disable add's seeding and validate's body contract.
func templateFindings(root string, resolved *schema.ResolvedSchema) (strays, missing []string, err error) {
	// One directory listing answers both questions: the stems that exist.
	existing := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(template.TemplatesDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".yaml") {
			continue
		}
		existing[strings.TrimSuffix(name, ".yaml")] = true
	}
	claimed := map[string]bool{}
	for _, tname := range resolved.Types.Keys() {
		rt, _ := resolved.Types.Get(tname)
		// Only a type that reads a template may claim a stem. Claiming from
		// one that does not (a collection, or any non-md format) would shield
		// the file it names from the stray sweep while no verb ever consults
		// it — the renamed-template hole, seen from the claiming side.
		stem := rt.ClaimedTemplate()
		if stem == "" {
			continue
		}
		claimed[stem] = true
		// The resolver's storage matrix guarantees a DECLARED template sits on
		// a type that actually reads one (per-item/singleton md), so a missing
		// file here is always a live break.
		if rt.Template != nil && !existing[stem] {
			missing = append(missing, tname+": "+template.TemplatesDir+"/"+stem+".yaml")
		}
	}
	for stem := range existing {
		if !claimed[stem] {
			strays = append(strays, template.TemplatesDir+"/"+stem+".yaml")
		}
	}
	sort.Strings(strays)
	sort.Strings(missing)
	return strays, missing, nil
}

// misplacedFiles is integrity._misplaced: a file outside every layout whose
// frontmatter names a type the schema knows. Markdown is a candidate anywhere
// in the workspace; a `.json`/`.yaml` only inside a declared storage tree,
// because outside one it is a data file (`package.json`, a lockfile, a compose
// file) and parsing every such file on each `check` costs time and can
// misreport one whose top-level `type` happens to name a declared type.
//
// Deliberately narrow. A README carries no `type`, and a doc about something
// else carries an unknown one — neither fires. It takes a file that positively
// claims to be, say, a `component` while sitting where components are not kept,
// which is what a moved path or a swapped schema leaves behind.
//
// unknown maps each Markdown file it read that names a type the schema does not
// know to that type, for unknownTypes.
func misplacedFiles(root string, resolved *schema.ResolvedSchema) (_ []Misplaced, unknown map[string]string, _ error) {
	candidates, err := rglobMD(root, resolved)
	if err != nil {
		return nil, nil, err
	}
	unknown = map[string]string{}
	out := []Misplaced{}
	for _, path := range candidates {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel) // reported as Misplaced.Path
		if skipped(rel) || schema.ReservedEntityName(filepath.Base(rel)) {
			continue
		}
		accepted := false
		for _, name := range resolved.Types.Keys() {
			rt, _ := resolved.Types.Get(name)
			if !rt.Templated() && rt.AcceptsEntityPath(rel) {
				accepted = true
				break
			}
		}
		if accepted {
			continue
		}
		text, err := canon.ReadTextIn(root, path)
		if err != nil {
			return nil, nil, err
		}
		meta, _, err := canon.Parse(text, canon.FmtOf(path))
		if err != nil {
			continue
		}
		tnameAny, _ := meta.Get("type")
		tname, isStr := tnameAny.(string)
		if !isStr {
			continue
		}
		rtype, known := resolved.Types.Get(tname)
		if !known {
			if tname != "" && strings.HasSuffix(rel, ".md") {
				unknown[rel] = tname
			}
			continue
		}
		// A templated type claims what its templates place and its `type`
		// names; the scan holds it, or holds a duplicate templatedMisplaced
		// reports.
		if rtype.Templated() && rtype.AcceptsEntityPath(rel) {
			continue
		}
		// StorageRelpath, not CollectionRelpath: a path-less file or folder type
		// lives under `<name>/`, and the collection default is only right for
		// collection and singleton layouts. A templated type names its templates.
		out = append(out, Misplaced{Path: rel, Type: tname, Expected: rtype.StorageShape()})
	}
	return out, unknown, nil
}

// templatedMisplaced is what a templated type's scan holds but cannot place:
// a file whose slug an earlier file holds (Expected names the holder), and an
// entity whose directory disagrees with a field its template names (Expected
// is where that field puts it). A field the entity leaves unset places
// nothing, so it is never a finding.
func templatedMisplaced(idx *index.Index) []Misplaced {
	out := []Misplaced{}
	for _, d := range idx.Duplicates {
		out = append(out, Misplaced{Path: d.Path, Type: d.Type, Expected: d.Holder})
	}
	for _, node := range idx.Order {
		rtype, _ := idx.Resolved.Types.Get(node.Type)
		rel, has := idx.Paths[node]
		if !rtype.Templated() || !has {
			continue
		}
		tp, caps, ok := rtype.MatchTemplate(rel)
		if !ok {
			continue
		}
		meta := idx.Meta[node]
		moved := false
		want, _, err := tp.Fill(node.Slug, func(name string) (string, bool) {
			v := metaGet(meta, name)
			if _, isList := v.([]any); isList || !present(v) {
				return caps[name], true
			}
			s, _ := rtype.PathField(meta, name)
			moved = moved || s != caps[name]
			return s, true
		})
		if moved && err == nil {
			out = append(out, Misplaced{Path: rel, Type: node.Type, Expected: want})
		}
	}
	return out
}

// rglobMD is `sorted(root.rglob("*.md"))`: every regular file whose name ends
// in .md, anywhere below root, plus every .json/.yaml inside a declared storage
// tree (see misplacedFiles). Symlinked directories are not descended, matching
// pathlib's recursive selector.
//
// Divergence: sorted() over Path objects compares part lists on CPython 3.11
// and the whole string on 3.12+. khub supports both, so the two orders are
// already not a pinned contract; this uses the 3.12+ string order.
func rglobMD(root string, resolved *schema.ResolvedSchema) ([]string, error) {
	trees := storageTrees(resolved)
	var out []string
	err := index.WalkTree(root, resolved.Ignore, func(path string) error {
		name := filepath.Base(path)
		if strings.HasSuffix(name, ".md") {
			out = append(out, path)
		} else if strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".yaml") {
			if rel, err := filepath.Rel(root, path); err == nil && underStorageTree(rel, trees) {
				out = append(out, path)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Order by the slash form, so a Windows separator sorts as "/" does.
	sort.Slice(out, func(i, j int) bool { return filepath.ToSlash(out[i]) < filepath.ToSlash(out[j]) })
	return out, nil
}

// storageTrees is every workspace-relative directory a declared type keeps
// entities under: the storage path of a file or folder type, the parent
// directory of a collection or singleton file. The workspace root itself is
// never a tree, so a data file beside `.khub/` is never a candidate.
func storageTrees(resolved *schema.ResolvedSchema) []string {
	var trees []string
	for _, name := range resolved.Types.Keys() {
		rt, _ := resolved.Types.Get(name)
		for _, tree := range rt.StorageRoots() {
			if rt.Storage.Layout == schema.LayoutCollection || rt.Storage.Layout == schema.LayoutSingleton {
				tree = filepath.Dir(tree)
			}
			if tree = filepath.ToSlash(filepath.Clean(tree)); tree != "." {
				trees = append(trees, tree)
			}
		}
	}
	return trees
}

func underStorageTree(rel string, trees []string) bool {
	rel = filepath.ToSlash(rel)
	for _, tree := range trees {
		if strings.HasPrefix(rel, tree+"/") {
			return true
		}
	}
	return false
}

// skipped applies the _SKIP_DIRS / leading-dot filter to every part of the
// workspace-relative path, the file name included.
func skipped(rel string) bool {
	for _, part := range pathParts(rel) {
		if skipDir(part) || strings.HasPrefix(part, ".") {
			return true
		}
	}
	return false
}

// derivativeDangle is integrity._derivative_dangle: whether a dangle is
// derivative of a malformed collection (suppress) or real (keep).
//
// Suppress only when the target provably points into a broken type: a qualified
// "type/slug" naming it, or a bare slug whose EVERY declared home is broken. A
// union edge with a healthy alternative target type is kept — the dangle might
// be a genuinely missing entity of the healthy type, and hiding it until the
// collection is repaired would mislead. `any`-kind bare slugs are likewise kept
// (their home is unknowable while the file is down).
func derivativeDangle(resolved *schema.ResolvedSchema, d Dangling, broken map[string]bool) bool {
	rtype, _ := resolved.Types.Get(d.Type)
	rel, _ := rtype.Relations.Get(d.Predicate)
	if strings.Contains(d.Target, "/") {
		head, _, _ := strings.Cut(d.Target, "/")
		return broken[head]
	}
	if rel.Kind == schema.KindAny {
		return false
	}
	// `set(rel.targets) <= broken`: an empty target set is a subset of anything,
	// so it suppresses — unreachable today (typed has one target, union has one
	// or more), kept faithful rather than second-guessed.
	for _, t := range rel.Targets {
		if !broken[t] {
			return false
		}
	}
	return true
}

// strayLocator is integrity._stray_locator: a stray's address — its file path,
// or "path#slug" for a collection row (N stray rows in one file must not
// collapse into N copies of the same path).
func strayLocator(root string, idx *index.Index, node index.Node) string {
	rtype, _ := idx.Resolved.Types.Get(node.Type)
	path := entity.EntityPath(root, idx, node)
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	rel = filepath.ToSlash(rel)
	if rtype.Storage.Layout == schema.LayoutCollection {
		return rel + "#" + node.Slug
	}
	return rel
}

// incompleteEntities is integrity._incomplete: active entities missing a
// required field or required relation.
//
// Completeness is derived from the schema over the active subgraph only: a
// draft is exempt, and a draft target never satisfies another entity's required
// relation. A required relation whose value resolves to NOTHING is a dangling
// edge (reported separately), not counted here.
func incompleteEntities(
	resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node,
) []Incomplete {
	out := []Incomplete{}
	for _, node := range nodes {
		meta := idx.Meta[node]
		rtype, _ := resolved.Types.Get(node.Type)
		if rtype.IsDraft(meta) {
			continue // drafts are exempt from required-completeness
		}
		// Both lists stay non-nil: an Incomplete is emitted when EITHER is
		// non-empty, and the other must serialize as [] (Python's empty list),
		// never JSON null.
		missingFields := []string{}
		for _, name := range rtype.Attributes.Keys() {
			attr, _ := rtype.Attributes.Get(name)
			if attr.Required && !present(metaGet(meta, attr.Name)) {
				missingFields = append(missingFields, attr.Name)
			}
		}
		missingRelations := []string{}
		for _, predicate := range rtype.Relations.Keys() {
			rel, _ := rtype.Relations.Get(predicate)
			if !rel.Required {
				continue
			}
			value := metaGet(meta, predicate)
			if !present(value) {
				missingRelations = append(missingRelations, predicate)
				continue
			}
			resolvedTo := resolvedNodes(rel, value, idx)
			if len(resolvedTo) == 0 {
				continue // present but unresolvable → dangling, not incomplete
			}
			anyActive := false
			for t := range resolvedTo {
				if ttype, _ := resolved.Types.Get(t.Type); !ttype.IsDraft(idx.Meta[t]) {
					anyActive = true
					break
				}
			}
			if !anyActive {
				missingRelations = append(missingRelations, predicate) // all targets are drafts
			}
		}
		if len(missingFields) > 0 || len(missingRelations) > 0 {
			out = append(out, Incomplete{
				Type: node.Type, Slug: node.Slug,
				MissingFields: missingFields, MissingRelations: missingRelations,
			})
		}
	}
	return out
}

// danglingEdges is integrity._dangling: stored relation values that resolve to
// no existing entity.
func danglingEdges(
	resolved *schema.ResolvedSchema, idx *index.Index, nodes []index.Node,
) []Dangling {
	out := []Dangling{}
	for _, node := range nodes {
		meta := idx.Meta[node]
		rtype, _ := resolved.Types.Get(node.Type)
		for _, predicate := range rtype.Relations.Keys() {
			rel, _ := rtype.Relations.Get(predicate)
			value := metaGet(meta, predicate)
			if !present(value) {
				continue
			}
			for _, target := range asList(value) {
				if !present(target) {
					continue
				}
				text := pyStr(target)
				if !idx.Satisfies(rel, text) {
					out = append(out, Dangling{node.Type, node.Slug, predicate, text})
				}
			}
		}
	}
	return out
}

// alwaysAcyclic is integrity._ALWAYS_ACYCLIC.
//
// `depends_on` is acyclic by contract in every khub schema — it was hardcoded
// before the flag existed. Keep it built in: the base block declares
// `acyclic: true` on it, but a type that redeclares the predicate owns that
// declaration outright (relations whole-replace, never facet-merge), and
// keying purely off the schema would let a redeclaration silently switch
// cycle detection off.
var alwaysAcyclic = []string{"depends_on"}

// acyclicPredicates is integrity._acyclic_predicates: the built-in contract
// plus whatever the schema marks, sorted.
func acyclicPredicates(resolved *schema.ResolvedSchema) []string {
	declared := map[string]bool{}
	for _, tname := range resolved.Types.Keys() {
		rtype, _ := resolved.Types.Get(tname)
		for _, predicate := range rtype.Relations.Keys() {
			rel, _ := rtype.Relations.Get(predicate)
			if rel.Acyclic {
				declared[predicate] = true
			}
		}
	}
	for _, p := range alwaysAcyclic {
		declared[p] = true
	}
	return sortedKeys(declared)
}

// graphCycles reports one real witness per cyclic component and predicate.
func graphCycles(g *graph.Graph, resolved *schema.ResolvedSchema) [][]string {
	out := [][]string{}
	for _, predicate := range acyclicPredicates(resolved) {
		for _, cycle := range graph.Cycles(g, predicate) {
			ids := make([]string, len(cycle))
			for i, n := range cycle {
				ids[i] = n.ID()
			}
			out = append(out, ids)
		}
	}
	return out
}

// resolvedNodes is integrity._resolved_nodes.
func resolvedNodes(rel *schema.ResolvedRelation, value any, idx *index.Index) map[index.Node]bool {
	nodes := map[index.Node]bool{}
	for _, target := range asList(value) {
		for n := range idx.ResolveTarget(rel, pyStr(target)) {
			nodes[n] = true
		}
	}
	return nodes
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
