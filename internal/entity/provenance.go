package entity

import (
	"os"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/clock"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/trust"
	"github.com/endgame-build/khub/internal/values"
	"github.com/endgame-build/khub/internal/version"
)

// Actor is who a write is stamped as, the first of: the explicit --by,
// KHUB_ACTOR, `agent/claude-code` under Claude Code, and `khub/<version>`,
// the `<producer>/<version>` form OKF §7 gives a tool. It never reads a human
// out of git identity: an agent running in someone's shell would be stamped
// as them.
func Actor(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if v := os.Getenv("KHUB_ACTOR"); v != "" {
		return v
	}
	if os.Getenv("CLAUDECODE") != "" {
		return "agent/claude-code"
	}
	return "khub/" + version.Version
}

// snapshot is an entity's whole state as one comparable string: its
// frontmatter in the CLI JSON dialect, then its body.
func snapshot(meta *omap.Map, body string) string {
	text, err := canon.EncodeCLI(meta)
	if err != nil {
		panic(err) // loaded values always encode; a failure is a bug, not input
	}
	return text + "\x00" + body
}

// rowBody is a collection row's prose: its reserved `body` key.
func rowBody(row *omap.Map) string {
	v, _ := row.Get("body")
	s, _ := v.(string)
	return s
}

// stamp sets OKF `generated: {by, at}` on an entity whose content a write verb
// changed:
// the last writer and when, from the clock. A type whose schema has no
// `generated` gets nothing.
func stamp(rtype *schema.ResolvedType, meta *omap.Map, actor string) {
	if !rtype.Attributes.Has("generated") {
		return
	}
	g := omap.New()
	g.Set("by", Actor(actor))
	g.Set("at", canon.DateTime{ISO: clock.Stamp()})
	meta.Set("generated", g)
}

// appendEvent appends one event to m's list under key (`verified`, or
// trust.LensKey). A bare mapping becomes a list, and every key already on an
// event stays as written.
func appendEvent(m *omap.Map, key string, event *omap.Map) {
	existing, _ := m.Get(key)
	switch v := existing.(type) {
	case nil:
		m.Set(key, []any{event})
	case []any:
		m.Set(key, append(v, event))
	default:
		m.Set(key, []any{v, event})
	}
}

// VerifyResult is the event a verify recorded and where it landed.
type VerifyResult struct {
	Type, Slug, Path, Locator string
	By, At, Rev               string
	Revision                  string // the entity's revision after the event landed
}

// Verify appends a review event `{by, at, rev}` to id's `verified`. at ""
// is now. rev is trust.Rev over the content as the scan reads it, the same
// reading every later trust check uses. A bare `verified` mapping becomes a
// list. A review is not a write of content: it bumps no `updated` and stamps
// no `generated`. ifRevision, when not nil, refuses the event unless the entity
// is at that revision.
//
// publish, when not nil, runs on the written file while the workspace lock is
// still held (`--commit` makes its signed commit there). If it fails, the
// file's original bytes are restored, so a refused publish leaves nothing
// written.
func Verify(root, id, by, at string, ifRevision *string, publish func(path string) error) (*VerifyResult, error) {
	return fsio.Locked(root, func() (*VerifyResult, error) { return verify(root, id, by, at, ifRevision, publish) })
}

func verify(root, id, by, at string, ifRevision *string, publish func(path string) error) (*VerifyResult, error) {
	if !trust.ValidActor(by) {
		return nil, errs.InvalidActor(by)
	}
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	idx, err := index.BuildWithBodies(root, resolved)
	if err != nil {
		return nil, err
	}
	node, err := resolveID(idx, id)
	if err != nil {
		return nil, err
	}
	rtype, _ := resolved.Types.Get(node.Type)
	cur, err := readStored(root, idx, node, id, ifRevision)
	if err != nil {
		return nil, err
	}
	attr, ok := rtype.Attributes.Get(trust.ReviewKey)
	if !ok || attr.Items == nil || attr.Items.Fields == nil {
		return nil, errs.NoReviewList(node.Type)
	}
	if at == "" {
		at = clock.Stamp()
	} else if f, has := attr.Items.Fields.Get("at"); has && f.Pattern != nil && !f.MatchPattern(at) {
		return nil, errs.PatternViolation(at, "verified.at", *f.Pattern)
	} else if !values.IsOKFDateTime(at) {
		// A read accepts a date alone; khub writes a review as a date-time.
		return nil, errs.PatternViolation(at, "verified.at", values.DateTimePattern)
	} else if !values.IsDateish(at) {
		return nil, errs.DateViolation(at, "datetime", "verified.at")
	}
	rev := trust.Rev(rtype, idx.Meta[node], idx.Body[node])
	event := omap.New()
	event.Set("by", by)
	event.Set("at", canon.DateTime{ISO: at})
	event.Set("rev", rev)
	record := func(m *omap.Map) { appendEvent(m, trust.ReviewKey, event) }

	res := &VerifyResult{
		Type: node.Type, Slug: node.Slug, Path: cur.path, Locator: locator(rtype, node.Slug), By: by, At: at, Rev: rev,
	}
	if rtype.Storage.Layout == schema.LayoutCollection {
		_, res.Revision, err = cur.writeRow(root, rtype, node.Slug, sink{}, func(row *omap.Map) (bool, error) {
			record(row)
			return true, nil
		})
	} else {
		var meta *omap.Map
		var body string
		if meta, body, err = parseDoc(cur.path, cur.text); err == nil {
			record(meta)
			_, res.Revision, err = cur.writeDoc(root, sink{}, meta, body)
		}
	}
	if err != nil {
		return nil, err
	}
	if publish != nil {
		if perr := publish(cur.path); perr != nil {
			if rerr := fsio.AtomicWriteIn(root, cur.path, cur.raw); rerr != nil {
				return nil, rerr
			}
			return nil, perr
		}
	}
	return res, nil
}
