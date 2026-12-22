package canon

// ReadDoc is formats.read_doc: the EDIT-altitude round-trip load, as opposed to
// Parse's scan altitude.
//
// The distinction is byte-visible. Parse mirrors python-frontmatter, which
// strips the body and reads a fenceless file as all body; read_doc
// fence-splits strictly and preserves the body exactly — including its
// trailing newline. Both resolve scalars by the same YAML 1.2 rules. Any
// caller that READS A DOCUMENT IN ORDER TO REWRITE IT must use this one, or it
// will silently reformat the parts it did not intend to touch.

import (
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
)

// ReadDoc parses an entity document of format fmt_ into frontmatter and body;
// non-md formats carry the body in the reserved `body` key.
func ReadDoc(text, fmt_ string) (*omap.Map, string, error) {
	if fmt_ != "md" {
		return Parse(text, fmt_)
	}
	yamlText, body, splitErr := SplitFrontmatter(text)
	if splitErr != nil {
		return nil, "", errs.New("malformed_entity", splitErr.Error())
	}
	meta, nonMap, loadErr := LoadDocMap(yamlText)
	if loadErr != nil {
		return nil, "", errs.New("malformed_entity", loadErr.Error())
	}
	if nonMap != nil {
		// Python would TypeError on the first `cmap[key] = value`.
		return nil, "", errs.New("malformed_entity", "A md entity must carry mapping frontmatter")
	}
	return meta, body, nil
}
