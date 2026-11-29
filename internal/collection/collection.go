// Package collection reads and writes a collection file: the one document
// that holds the rows of a collection type. Every reader and writer of a
// collection goes through Doc, so a new file shape is one branch here.
package collection

import (
	"errors"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/schema"
)

// Doc is one collection file as loaded, and the rows a writer changes in it.
type Doc struct {
	text   string
	format string
	rows   *omap.Map
}

// Load reads text, a collection file's contents ("" for a file that does not
// exist yet), in the format rtype stores.
func Load(text string, rtype *schema.ResolvedType) (*Doc, error) {
	rows, err := canon.LoadCollection(text, rtype.Storage.Fmt)
	if err != nil {
		return nil, err
	}
	return &Doc{text: text, format: rtype.Storage.Fmt, rows: rows}, nil
}

// Rows is rtype's rows in the file, keyed by slug. Render writes the map as
// it stands, so a writer changes rows in place.
func (d *Doc) Rows(rtype *schema.ResolvedType) *omap.Map { return d.rows }

// Text is the file as it was loaded.
func (d *Doc) Text() string { return d.text }

// Render is the file with its rows as they now stand. The rows are spliced
// into the loaded text, so comments and layout survive; a change the splice
// cannot express re-emits the whole file, byte-correct but without comments,
// and reports reemitted.
func (d *Doc) Render(renames ...canon.Rename) (text string, reemitted bool, err error) {
	text, err = canon.SpliceCollection(d.text, d.rows, d.format, renames...)
	if errors.Is(err, canon.ErrNoSplice) {
		text, err = canon.DumpCollection(d.rows, d.format)
		return text, true, err
	}
	return text, false, err
}

// RenderRow is one row as `get --format raw` prints it: the row, never the
// file.
func RenderRow(rtype *schema.ResolvedType, slug string, row *omap.Map) (string, error) {
	return canon.RenderRow(slug, row, rtype.Storage.Fmt)
}
