package layout

import (
	"bytes"
	"path/filepath"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/template"
	"github.com/endgame-build/khub/internal/workspace"
)

// Template is the body template a move out of md removes. Edited says its text
// is not the one the workspace's preset ships, so it exists nowhere else.
type Template struct {
	Path   string
	Edited bool
}

// removesTemplate is the change that takes the type's body template away when
// the destination reads none, or nil. Only md entities with a file of their own
// read a template, and `check` fails on one that no type claims. A template
// another type also claims stays.
func removesTemplate(root string, resolved *schema.ResolvedSchema, rtype *schema.ResolvedType, to Storage) (*Template, *workspace.FileChange, error) {
	stem := rtype.ClaimedTemplate()
	if stem == "" || readsTemplate(to) {
		return nil, nil, nil
	}
	for _, name := range resolved.Types.Keys() {
		if other, _ := resolved.Types.Get(name); name != rtype.Name && other.ClaimedTemplate() == stem {
			return nil, nil, nil
		}
	}
	rel := template.TemplatesDir + "/" + stem + ".yaml"
	before, err := workspace.ReadFileState(root, filepath.FromSlash(rel))
	if err != nil || before == nil {
		return nil, nil, err
	}
	shipped, ok := workspace.ShippedTemplate(root, stem)
	same := ok && bytes.Equal([]byte(canon.NormalizeNewlines(string(before.Data))), []byte(canon.NormalizeNewlines(string(shipped))))
	return &Template{Path: rel, Edited: !same}, &workspace.FileChange{Path: filepath.FromSlash(rel), Before: before}, nil
}

// readsTemplate reports whether a type stored this way reads a body template.
func readsTemplate(s Storage) bool {
	return s.Format == "md" && s.Layout != schema.LayoutCollection
}
