// upgrade_convert.go moves a workspace's ontology from khub's own vocabulary
// to the Ossie document that resolves to the same schema.

package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

// ActionConverted is the ConfigChange action for an ontology whose language
// changed and whose schema did not.
const ActionConverted = "converted"

// workspaceAsOssie translates the workspace ontology when it is written in
// khub's vocabulary. inKhubVocabulary is false for an Ossie file, a missing
// file and one that does not parse. An error with inKhubVocabulary set means
// the file has no Ossie form. Any other error is the read's.
func workspaceAsOssie(target, khubDir, name string) (doc *omap.Map, inKhubVocabulary bool, err error) {
	authored, err := layerDocument(target, khubDir, presets.OntologyFile)
	if err != nil || authored == nil || !schema.InKhubVocabulary(authored) {
		return nil, false, err
	}
	base, err := introspect.EmbeddedBase()
	if err != nil {
		return nil, true, err
	}
	doc, err = schema.OssieOntology(base, authored, name)
	return doc, true, err
}

// layerDocument parses one layer file. A missing file and one that does not
// parse answer nil, which leaves them to the resolver.
func layerDocument(target, khubDir, file string) (*omap.Map, error) {
	path := pyJoin(khubDir, file)
	raw, err := fsio.ReadFile(osPath(target), osPath(path))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	doc, perr := schema.ParseDoc(relTo(target, path), string(raw))
	if perr != nil {
		return nil, nil
	}
	return doc, nil
}

// convertOntology rewrites a khub-vocabulary ontology in place as Ossie and
// keeps the original as a .bak. It is the whole of what `--no-schema` does to
// the schema, where the workspace keeps its own types. The schema is read
// before and after, and a difference refuses the upgrade, which then publishes
// nothing. backedUp says an earlier step already kept the original as the
// .bak, which this write must not replace.
func convertOntology(target, khubDir, preset, version string, backedUp bool) (ConfigChange, bool, error) {
	doc, inKhubVocabulary, err := workspaceAsOssie(target, khubDir, preset)
	if err != nil || !inKhubVocabulary {
		return ConfigChange{}, false, err
	}
	// An Ossie document holds the ontology alone, so types declared in a second
	// layer file would be left in a vocabulary the ontology no longer uses.
	for _, file := range []string{presets.PolicyFile, presets.StorageFile} {
		other, err := layerDocument(target, khubDir, file)
		if err != nil {
			return ConfigChange{}, false, err
		}
		if other == nil {
			continue
		}
		if _, has := other.Get("ontology"); has {
			return ConfigChange{}, false, errs.New("invalid_schema", fmt.Sprintf(
				"Invalid schema at .khub/%s: an `ontology:` block here cannot stay beside an Ossie ontology; "+
					"move its types into .khub/%s, then upgrade", file, presets.OntologyFile))
		}
	}
	before, err := schemaText(target)
	if err != nil {
		return ConfigChange{}, false, err
	}
	incoming, err := layerBytes(preset, version, doc)
	if err != nil {
		return ConfigChange{}, false, err
	}
	change, _, err := replaceFile(target, pyJoin(khubDir, presets.OntologyFile), incoming, true, backedUp)
	if err != nil {
		return ConfigChange{}, false, err
	}
	after, err := schemaText(target)
	if err != nil {
		return ConfigChange{}, false, err
	}
	if after != before {
		return ConfigChange{}, false, errs.New("upgrade_conversion_mismatch",
			"Converting .khub/ontology.yaml to Ossie would change the schema, so nothing was written. "+
				"Report this khub defect with the file")
	}
	change.Action = ActionConverted
	return change, true, nil
}

// schemaText is the resolved schema as `khub schema --format json` prints its
// types, which is what a conversion must leave as it was. The text before the
// conversion is read from khub's own vocabulary.
func schemaText(target string) (string, error) {
	resolved, err := introspect.LoadSchemaAnyVocabulary(osPath(target))
	if err != nil {
		return "", err
	}
	return canon.EncodeCLI(introspect.SchemaView(resolved, omap.New()))
}

// declareOneSchema reports whether two ontology documents resolve to the same
// schema. A document that does not resolve is the same as nothing.
func declareOneSchema(a, b *omap.Map) bool {
	var texts [2]string
	for i, doc := range []*omap.Map{a, b} {
		dir, err := os.MkdirTemp("", "khub-convert-")
		if err != nil {
			return false
		}
		defer os.RemoveAll(dir)
		body, err := canon.DumpWide(doc)
		if err != nil {
			return false
		}
		path := filepath.Join(dir, ".khub", presets.OntologyFile)
		if os.MkdirAll(filepath.Dir(path), 0o755) != nil || os.WriteFile(path, []byte(body), 0o644) != nil {
			return false
		}
		if texts[i], err = schemaText(pyPath(filepath.ToSlash(dir))); err != nil {
			return false
		}
	}
	return texts[0] == texts[1]
}
