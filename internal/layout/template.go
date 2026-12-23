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
// is not the one the workspace's preset ships, so it exists nowhere else: the
// move keeps it at Backup, which is empty for a template that is not edited.
type Template struct {
	Path   string
	Edited bool
	Backup string
}

// removesTemplate is the changes that take the type's body template away when
// the destination reads none, or nil. Only md entities with a file of their own
// read a template, and `check` fails on one that no type claims. A template
// another type also claims stays. An edited one is kept as <name>.bak, which
// replaces an earlier .bak as every upgrade backup does.
func removesTemplate(root string, resolved *schema.ResolvedSchema, rtype *schema.ResolvedType, to Storage) (*Template, []workspace.FileChange, error) {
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
	removal := workspace.FileChange{Path: filepath.FromSlash(rel), Before: before}
	if same {
		return &Template{Path: rel}, []workspace.FileChange{removal}, nil
	}
	backup := workspace.FileChange{Path: filepath.FromSlash(rel + ".bak"), After: &workspace.FileState{Data: before.Data, Mode: before.Mode}}
	if backup.Before, err = workspace.ReadFileState(root, backup.Path); err != nil {
		return nil, nil, err
	}
	if backup.Before != nil {
		backup.After.Mode = backup.Before.Mode
	}
	return &Template{Path: rel, Edited: true, Backup: rel + ".bak"}, []workspace.FileChange{backup, removal}, nil
}

// readsTemplate reports whether a type stored this way reads a body template.
func readsTemplate(s Storage) bool {
	return s.Format == "md" && s.Layout != schema.LayoutCollection
}
