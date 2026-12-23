package layout

// What a move does to a file's bytes for good. The plan answers by making the
// return trip: it reads back what the migration writes, turns it into the
// source's storage the way the opposite migration would, and compares bytes.
// Anything a format, a layout or khub's own emitter does not carry shows up as
// a difference, so no list of causes has to be kept.

import (
	"sort"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/workspace"
)

// convert is one entity as `to` stores it.
func convert(rtype *schema.ResolvedType, slug string, meta *omap.Map, body string, from, to Storage, lossy *[]string) (*omap.Map, string) {
	if from.Format == "md" && to.Format != "md" {
		body = graphBody(body)
	}
	return reshape(rtype, slug, meta, from, to, lossy), body
}

// asRow is an entity as a collection holds it: its body under `body`.
func asRow(meta *omap.Map, body string) *omap.Map {
	if body != "" {
		meta.Set("body", body)
	}
	return meta
}

// source is one entity's file, or the collection file it is a row of.
type source struct {
	slug   string
	rel    string
	before *workspace.FileState
}

// notReproduced lists the source files the opposite migration would not give
// back byte for byte, in entity order. written holds each entity as the
// destination's own bytes read back; an entity missing from it counts as lost.
func notReproduced(rtype *schema.ResolvedType, sources []source, written map[string]entityDoc, from, to Storage) []string {
	out := []string{}
	if len(sources) == 0 {
		return out
	}
	returned := func(slug string) (*omap.Map, string, bool) {
		doc, ok := written[slug]
		if !ok {
			return nil, "", false
		}
		var lossy []string
		meta, body := convert(rtype, slug, doc.meta, doc.body, to, from, &lossy)
		return meta, body, len(lossy) == 0
	}
	if from.Layout != schema.LayoutCollection {
		for _, s := range sources {
			meta, body, ok := returned(s.slug)
			text, err := "", error(nil)
			if ok {
				text, err = canon.Render(meta, body, from.Format)
			}
			if !ok || err != nil || text != string(s.before.Data) {
				out = append(out, s.rel)
			}
		}
		return out
	}
	slugs := make([]string, len(sources))
	for i, s := range sources {
		slugs[i] = s.slug
	}
	if to.Layout != schema.LayoutCollection {
		// A directory gives its entities back in the order it lists them.
		name := func(slug string) string {
			if to.Layout == schema.LayoutFolder {
				return slug
			}
			return slug + "." + to.Format
		}
		sort.Slice(slugs, func(i, j int) bool { return name(slugs[i]) < name(slugs[j]) })
	}
	rows := omap.New()
	for _, slug := range slugs {
		meta, body, ok := returned(slug)
		if !ok {
			return append(out, sources[0].rel)
		}
		rows.Set(slug, asRow(meta, body))
	}
	if text, err := canon.DumpCollection(rows, from.Format); err != nil || text != string(sources[0].before.Data) {
		out = append(out, sources[0].rel)
	}
	return out
}

// entityDoc is one entity read back from the bytes a migration writes.
type entityDoc struct {
	meta *omap.Map
	body string
}

// readBackRows reads the entities of a collection file the plan writes.
func readBackRows(text, format string) (map[string]entityDoc, error) {
	rows, err := canon.LoadCollection(text, format)
	if err != nil {
		return nil, err
	}
	out := map[string]entityDoc{}
	for _, slug := range rows.Keys() {
		v, _ := rows.Get(slug)
		row, ok := v.(*omap.Map)
		if !ok {
			continue
		}
		meta, body, err := canon.SplitRow(row, format)
		if err != nil {
			return nil, err
		}
		out[slug] = entityDoc{meta, body}
	}
	return out, nil
}
