package workspace

import (
	"io/fs"
	"path"
	"strings"

	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

// ShippedTemplate is the body template the workspace's preset ships under stem.
// It is false when the preset ships none or cannot be read.
func ShippedTemplate(root, stem string) ([]byte, bool) {
	prov, err := Provenance(root)
	if err != nil {
		return nil, false
	}
	dir, err := PresetSource(root)
	if err != nil {
		return nil, false
	}
	source := presets.Source(dir)
	preset := presets.Canonical(configString(prov, "preset"), source)
	data, err := fs.ReadFile(source, path.Join(preset, presets.TemplatesDir, stem+".yaml"))
	return data, err == nil
}

// usableTemplates lists the preset's template files a type of the resolved
// schema claims. A type the workspace moved out of md reads no template, and
// `check` fails on a file no type claims, so init and upgrade leave that one
// out. It comes back with the next upgrade once the type is md again.
func usableTemplates(preset string, source fs.FS, resolved *schema.ResolvedSchema) []string {
	claimed := map[string]bool{}
	for _, name := range resolved.Types.Keys() {
		rt, _ := resolved.Types.Get(name)
		claimed[rt.ClaimedTemplate()] = true
	}
	var out []string
	for _, tpl := range presets.Templates(preset, source) {
		if claimed[strings.TrimSuffix(path.Base(tpl), ".yaml")] {
			out = append(out, tpl)
		}
	}
	return out
}
