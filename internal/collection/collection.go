// Package collection reads and writes a collection file: the one document
// that holds the rows of a collection type. Every reader and writer of a
// collection goes through Doc, so a new file shape is one branch here.
//
// Two shapes exist. A json, jsonl or yaml collection is one type's rows keyed
// by slug. An Ossie semantic model (`format: ossie`) is one document whose
// lists (datasets, metrics, relationships) each hold one type's rows, an item
// per row, projected to and from a khub record by internal/ossie.
package collection

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
	"github.com/endgame-build/khub/internal/schema"
)

// Doc is one collection file as loaded, and the rows a writer changes in it.
type Doc struct {
	text   string
	format string
	rows   *omap.Map // a slug-keyed collection's rows

	// An Ossie model: the document (nil when the file does not exist yet),
	// its file's name, and each list read so far.
	model *omap.Map
	name  string
	lists map[string]*list
	seed  *omap.Map // the root a new model takes, set by Adopt
}

// list is one list of an Ossie model as rows, with the items they came from.
type list struct {
	rows  *omap.Map
	prior map[string]*omap.Map
}

// Load reads text, a collection file's contents ("" for a file that does not
// exist yet), in the format rtype stores.
func Load(text string, rtype *schema.ResolvedType) (*Doc, error) {
	if rtype.Storage.Fmt == "ossie" {
		rel := rtype.CollectionRelpath()
		d := &Doc{text: text, format: "ossie", name: strings.TrimSuffix(path.Base(rel), path.Ext(rel)), lists: map[string]*list{}}
		if strings.TrimSpace(text) == "" {
			return d, nil
		}
		doc, nonMap, err := canon.LoadDocMap(text)
		if err != nil {
			return nil, err
		}
		if nonMap != nil {
			return nil, errors.New("the model is not a mapping")
		}
		if err := ossie.CheckModel(doc); err != nil {
			return nil, err
		}
		d.model = doc
		return d, nil
	}
	rows, err := canon.LoadCollection(text, rtype.Storage.Fmt)
	if err != nil {
		return nil, err
	}
	return &Doc{text: text, format: rtype.Storage.Fmt, rows: rows}, nil
}

// Rows is rtype's rows in the file, keyed by slug. Render writes the map as
// it stands, so a writer changes rows in place.
func (d *Doc) Rows(rtype *schema.ResolvedType) *omap.Map {
	if d.format != "ossie" {
		return d.rows
	}
	name := rtype.Storage.Rows
	if l, ok := d.lists[name]; ok {
		return l.rows
	}
	l := &list{rows: omap.New(), prior: map[string]*omap.Map{}}
	if d.model != nil {
		v, _ := d.model.Get(name)
		items, _ := v.([]any)
		for _, it := range items {
			item := it.(*omap.Map)
			slug, rec := ossie.Project(item)
			l.rows.Set(slug, rec)
			l.prior[slug] = item
		}
	}
	d.lists[name] = l
	return l.rows
}

// Item is the item named slug in rtype's list as the file holds it, or as
// Template set it, or nil.
func (d *Doc) Item(rtype *schema.ResolvedType, slug string) *omap.Map {
	d.Rows(rtype)
	return d.lists[rtype.Storage.Rows].prior[slug]
}

// Template sets the item the row named slug is written against, in place of
// the item the file holds: where its keys go, and which are the item's own.
func (d *Doc) Template(rtype *schema.ResolvedType, slug string, item *omap.Map) {
	d.Rows(rtype)
	d.lists[rtype.Storage.Rows].prior[slug] = item
}

// Adopt gives a model the file does not hold yet the root of from: its name,
// description, ai_context and extensions. A model the file holds keeps its own.
func (d *Doc) Adopt(from *omap.Map) {
	if d.format == "ossie" && d.model == nil {
		d.seed = from
	}
}

// Text is the file as it was loaded.
func (d *Doc) Text() string { return d.text }

// Render is the file with its rows as they now stand. The rows are spliced
// into the loaded text, so comments and layout survive; a change the splice
// cannot express re-emits the whole file, byte-correct but without comments,
// and reports reemitted.
func (d *Doc) Render(renames ...canon.Rename) (text string, reemitted bool, err error) {
	if d.format == "ossie" {
		return d.renderModel()
	}
	text, err = canon.SpliceCollection(d.text, d.rows, d.format, renames...)
	if errors.Is(err, canon.ErrNoSplice) {
		text, err = canon.DumpCollection(d.rows, d.format)
		return text, true, err
	}
	return text, false, err
}

// renderModel is the model's text: spliced into the loaded one, or written new.
func (d *Doc) renderModel() (string, bool, error) {
	out, err := d.written()
	if err != nil {
		return "", false, err
	}
	if d.model == nil {
		text, err := canon.DumpRT(out)
		return text, false, err
	}
	text, err := canon.SpliceMapping([]byte(d.text), out)
	if errors.Is(err, canon.ErrNoSplice) {
		dumped, derr := canon.DumpRT(out)
		return dumped, true, derr
	}
	return string(text), false, err
}

// Check is the refusal Render would raise for the rows as they stand, for a
// caller that writes nothing. Only a model has rules its rows meet together.
func (d *Doc) Check() error {
	if d.format != "ossie" {
		return nil
	}
	_, err := d.written()
	return err
}

// written is the model with each list read put back, items in row order.
// A new file opens with the version and the file's name, then the root Adopt
// gave it. A model holds a dataset before anything else: a join or a metric
// names datasets.
func (d *Doc) written() (*omap.Map, error) {
	out := omap.New()
	if d.model == nil {
		out.Set("version", ossie.Version)
		out.Set("name", d.name)
		if d.seed != nil {
			for _, k := range d.seed.Keys() {
				if _, read := d.lists[k]; k != "version" && (read || !slices.Contains(ossie.Lists, k)) {
					v, _ := d.seed.Get(k)
					out.Set(k, v)
				}
			}
		}
	} else {
		for _, k := range d.model.Keys() {
			v, _ := d.model.Get(k)
			out.Set(k, v)
		}
	}
	for _, name := range ossie.ModelKeys {
		l, read := d.lists[name]
		if !read {
			continue
		}
		var items []any
		for _, slug := range l.rows.Keys() {
			v, _ := l.rows.Get(slug)
			item, err := ossie.Unproject(name, slug, v.(*omap.Map), l.prior[slug])
			if err != nil {
				return nil, errs.New("invalid_value", fmt.Sprintf("Cannot write '%s' in %s: %s", slug, name, err.Error()))
			}
			items = append(items, item)
		}
		if len(items) == 0 {
			out.Delete(name)
			continue
		}
		out.Set(name, items)
	}
	if !holds(out, "datasets") && (holds(out, "metrics") || holds(out, "relationships") || d.model != nil) {
		return nil, errs.New("ossie_needs_dataset",
			"An Ossie semantic model always holds at least one dataset. Add a dataset before "+
				"the first join or metric; the last dataset cannot be removed")
	}
	// khub never writes a model it would then refuse to read: two names Ossie
	// reads as one, say, would hide every item of the file.
	if err := ossie.CheckModel(out); err != nil {
		return nil, errs.New("invalid_value", "Refusing to write the semantic model: "+err.Error())
	}
	return out, nil
}

func holds(m *omap.Map, k string) bool {
	v, _ := m.Get(k)
	l, ok := v.([]any)
	return ok && len(l) > 0
}

// RenderRow is one row as `get --format raw` prints it: the row, never the
// file. An Ossie item prints as the one-item list the model holds, read from
// text, the model file.
func RenderRow(rtype *schema.ResolvedType, slug string, row *omap.Map, text string) (string, error) {
	if rtype.Storage.Fmt != "ossie" {
		return canon.RenderRow(slug, row, rtype.Storage.Fmt)
	}
	d, err := Load(text, rtype)
	if err != nil {
		return "", err
	}
	item := d.Item(rtype, slug)
	if item == nil {
		return "", errs.New("malformed_entity", fmt.Sprintf(
			"The model holds no %s item named '%s'", rtype.Storage.Rows, slug))
	}
	one := omap.New()
	one.Set(rtype.Storage.Rows, []any{item})
	return canon.DumpRT(one)
}
