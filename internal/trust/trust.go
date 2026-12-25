// Package trust derives an entity's review state from its OKF `verified`
// events: the content revision a verification records, which events still
// hold, and the tier they add up to. Nothing here is ever written but `rev`,
// which `khub verify` records; the tier is computed on every read.
package trust

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// The review tiers.
const (
	Unverified = "unverified"
	Machine    = "machine"
	Human      = "human"
)

// Tiers lists the review tiers lowest first; every surface that prints or
// compares tiers takes its order from here.
var Tiers = []string{Unverified, Machine, Human}

// Rank is a tier's place in Tiers, -1 for a name that is no tier.
func Rank(tier string) int { return slices.Index(Tiers, tier) }

// bookkeeping are the declared fields that are not content: identity,
// provenance and housekeeping, which change without changing what the entity
// says. An edit to any of them leaves a verification standing and stamps no
// `generated`. `status` is content: a lifecycle change voids a review.
var bookkeeping = map[string]bool{
	"type": true, "author": true, "created": true, "updated": true,
	"generated": true, ReviewKey: true, "tags": true, "aliases": true, "stale_after": true,
}

// Bookkeeping reports whether a declared field is not content (see
// bookkeeping). Rev and the write verbs' `generated` stamp share it.
func Bookkeeping(name string) bool { return bookkeeping[name] }

// Rev is the content revision a verification records: the first 12 hex
// digits of a SHA-256 over the entity's declared content fields (attributes
// and relations, bookkeeping excluded), by name in sorted order, and its body
// with line endings normalized and trailing newlines dropped. An undeclared
// key is not content. Every reader hashes through here, so `get` and `query`
// agree on a CRLF file. It is not the token a guarded write takes: that is the
// `revision` of the stored bytes (entity.EntityView), which bookkeeping moves.
func Rev(rtype *schema.ResolvedType, meta *omap.Map, body string) string {
	names := slices.Concat(rtype.Attributes.Keys(), rtype.Relations.Keys())
	slices.Sort(names)
	content := omap.New()
	for _, name := range names {
		if bookkeeping[name] {
			continue
		}
		if v, _ := meta.Get(name); v != nil {
			content.Set(name, v)
		}
	}
	content.Set("body", strings.TrimRight(canon.NormalizeNewlines(body), "\n"))
	text, err := canon.EncodeCLI(content)
	if err != nil {
		panic(err) // loaded values always encode; a failure is a bug, not input
	}
	return canon.Revision([]byte(text))
}

// LensKey is the undeclared OKF extension key (§4.1) that holds an entity's
// lens verdicts (`khub review --record`). Undeclared, it is no content: Rev
// ignores it, so recording a verdict never voids a review.
const LensKey = "x-khub-lenses"

// ReviewKey is OKF's `verified` (§5.3): the reviews of the whole concept.
const ReviewKey = "verified"

// Events reads `verified` as a list of mappings: a bare mapping is one event
// (OKF), and an entry that is not a mapping is no event.
func Events(meta *omap.Map) []*omap.Map { return mappings(meta, ReviewKey) }

// LensEvents reads LensKey as a list of mappings, as Events reads `verified`.
func LensEvents(meta *omap.Map) []*omap.Map { return mappings(meta, LensKey) }

func mappings(meta *omap.Map, key string) []*omap.Map {
	raw, _ := meta.Get(key)
	list, isList := raw.([]any)
	if !isList {
		list = []any{raw}
	}
	var out []*omap.Map
	for _, e := range list {
		if m, isMap := e.(*omap.Map); isMap {
			out = append(out, m)
		}
	}
	return out
}

// IsLensEvent reports whether an event is a lens verdict: it carries a `lens`
// key. A lens verdict answers one review question about the body; it is not a
// review of the entity, so no tier, supersession or trust gate ever counts
// one. Verdicts live under LensKey; one still in `verified` was written
// before 0.38.0, and `khub upgrade` moves it.
func IsLensEvent(event *omap.Map) bool {
	_, has := event.Get("lens")
	return has
}

// AppendLenses is the LensKey value with lenses appended after the verdicts
// it already holds. A bare mapping or scalar is a one-entry list.
func AppendLenses(existing any, lenses []any) []any {
	switch v := existing.(type) {
	case nil:
		return slices.Clone(lenses)
	case []any:
		return slices.Concat(v, lenses)
	default:
		return slices.Concat([]any{v}, lenses)
	}
}

// SplitLegacyLenses splits a `verified` value into the entries that stay and
// the lens verdicts written there before 0.38.0, both in their order. A bare
// mapping is a one-entry list; any other value has no entries.
func SplitLegacyLenses(verified any) (keep, lenses []any) {
	var items []any
	switch v := verified.(type) {
	case []any:
		items = v
	case *omap.Map:
		items = []any{v}
	}
	for _, item := range items {
		if m, ok := item.(*omap.Map); ok && IsLensEvent(m) {
			lenses = append(lenses, item)
		} else {
			keep = append(keep, item)
		}
	}
	return keep, lenses
}

// NewestReview is the index in Events of the newest event that is not a lens
// verdict, -1 when there is none.
func NewestReview(meta *omap.Map) int {
	events := Events(meta)
	for i := len(events) - 1; i >= 0; i-- {
		if !IsLensEvent(events[i]) {
			return i
		}
	}
	return -1
}

// generatedAt reads the content's `generated.at`. has is false when there is
// no `generated` or it carries no `at` (OKF §11.2: null, "" and an empty list
// read as absent); ok is false when one is present but is no OKF timestamp.
func generatedAt(meta *omap.Map) (at time.Time, has, ok bool) {
	g, _ := meta.Value("generated").(*omap.Map)
	if g == nil {
		return time.Time{}, false, true
	}
	raw, _ := g.Get("at")
	if !values.Present(raw) {
		return time.Time{}, false, true
	}
	at, ok = values.OKFInstant(raw)
	return at, true, ok
}

// current reports whether an event counts toward a tier (OKF §5.3). It must
// be WellFormed, a `rev` it carries (khub's extension) must match the
// content, and its `at` must be at or after `generated.at`: a review of the
// content before its last meaningful change saw other content. An event is
// current against a `generated` with no `at`; a `generated.at` that is no
// timestamp leaves none current, since nothing shows the review came after.
func current(event *omap.Map, rev string, genAt time.Time, hasGen, genOK bool) bool {
	if !WellFormed(event) {
		return false
	}
	if r, has := event.Get("rev"); has && r != nil {
		if s, _ := r.(string); s != rev {
			return false
		}
	}
	if !hasGen {
		return true
	}
	if !genOK {
		return false
	}
	at, _ := values.OKFInstant(event.Value("at"))
	return !at.Before(genAt)
}

// WellFormed reports whether an event can count at all: its `by` follows the
// actor convention and its `at` is an OKF datetime.
func WellFormed(event *omap.Map) bool {
	by, _ := event.Value("by").(string)
	_, ok := values.OKFInstant(event.Value("at"))
	return ValidActor(by) && ok
}

// actorConvention is OKF's actor shape (§7): `<scheme>:<id>` with a URI-style
// scheme and a non-empty id (`human:ana`, `team:fpa`, `process:ci`), or a
// producer token with an optional `/<version>` (`khub`, `agent/claude-code`).
// Only `human:` makes a reviewer a person; every other scheme is non-human.
var actorConvention = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9+.-]*:\S+|[A-Za-z0-9][A-Za-z0-9._-]*(?:/\S+)?)$`)

// ValidActor reports whether an actor string follows the convention. validate
// reports one that does not; a tier never counts it.
func ValidActor(s string) bool { return actorConvention.MatchString(s) }

// Tier is the entity's review tier from its current events (OKF §5.3): human
// when a current event's `by` is `human:…`, machine when any other event is
// current, else unverified. A lens verdict never counts (IsLensEvent).
func Tier(rtype *schema.ResolvedType, meta *omap.Map, body string) string {
	events := Events(meta)
	if len(events) == 0 {
		return Unverified
	}
	rev := Rev(rtype, meta, body)
	genAt, hasGen, genOK := generatedAt(meta)
	tier := Unverified
	for _, e := range events {
		if IsLensEvent(e) || !current(e, rev, genAt, hasGen, genOK) {
			continue
		}
		if by, _ := e.Value("by").(string); strings.HasPrefix(by, "human:") {
			return Human
		}
		tier = Machine
	}
	return tier
}

// Why a review no longer counts.
const (
	// ReasonRev: the `rev` it recorded no longer matches the content.
	ReasonRev = "rev"
	// ReasonGenerated: its `at` is before the content's `generated.at`.
	ReasonGenerated = "generated"
)

// Supersession is one review that saw an earlier version of the content:
// Index is into Events, Reason one of ReasonRev and ReasonGenerated.
type Supersession struct {
	Index  int
	Reason string
}

// Superseded lists the reviews that saw an earlier version of the content: a
// recorded `rev` that no longer matches, or else an `at` before
// `generated.at`. The indices are into Events, lens verdicts included, and a
// lens verdict is never one of them: its staleness is `khub review`'s state,
// not a superseded review. An event whose own `at`, or the content's
// `generated.at`, is no timestamp is not listed; validate reports the value.
func Superseded(rtype *schema.ResolvedType, meta *omap.Map, body string) []Supersession {
	events := Events(meta)
	if len(events) == 0 {
		return nil
	}
	rev := Rev(rtype, meta, body)
	genAt, hasGen, genOK := generatedAt(meta)
	var out []Supersession
	for i, e := range events {
		if IsLensEvent(e) {
			continue
		}
		if r, has := e.Get("rev"); has && r != nil && r != rev {
			out = append(out, Supersession{i, ReasonRev})
			continue
		}
		if at, ok := values.OKFInstant(e.Value("at")); ok && hasGen && genOK && at.Before(genAt) {
			out = append(out, Supersession{i, ReasonGenerated})
		}
	}
	return out
}

// SupersededAt reports whether the event at index i of Events is superseded.
func SupersededAt(rtype *schema.ResolvedType, meta *omap.Map, body string, i int) bool {
	for _, s := range Superseded(rtype, meta, body) {
		if s.Index == i {
			return true
		}
	}
	return false
}
