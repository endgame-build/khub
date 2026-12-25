package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/evolve"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

// compareSchemas holds the schema the workspace had against next, the one the
// upgrade gives it. It fills RemovedTypes, SchemaChanges and Losses, and
// refuses while a loss is not accepted by name. The candidate's entities are
// counted, already migrated.
//
// old is nil when the schema did not resolve, for oldErr. What its ontology
// declares is then compared alone. When that does not resolve either, no
// command read an entity under it, so the upgrade goes on and NotCompared says
// why there is no answer.
func compareSchemas(candidate, root string, old *schema.ResolvedSchema, oldErr error, next *schema.ResolvedSchema, accept []string, result *UpgradeResult) error {
	result.RemovedTypes = []string{}
	result.SchemaChanges = []introspect.Change{}
	result.Losses = []errs.Loss{}
	declarations := old == nil
	if declarations {
		var err error
		if old, err = declaredSchema(root, oldErr); err != nil {
			result.NotCompared, _, _ = strings.Cut(err.Error(), "\n")
			return nil
		}
		old.Ignore = next.Ignore
	}
	for _, name := range old.Types.Keys() {
		if !next.Types.Has(name) {
			result.RemovedTypes = append(result.RemovedTypes, name)
		}
	}
	changes, err := CompareSchemas(old, next)
	if err != nil {
		return err
	}
	for _, c := range changes {
		// A removed type is in RemovedTypes. Without the policy a changed value
		// may be the policy's, so only a removal is certain.
		if (c.Op == "removed" && len(c.Path) > 2) || (c.Op == "changed" && !declarations) {
			result.SchemaChanges = append(result.SchemaChanges, c)
		}
	}
	losses, err := evolve.Losses(candidate, old, next)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(losses, func(l errs.Loss) bool { return !slices.Contains(accept, l.ID()) }) {
		return errs.UpgradeDataLoss(losses)
	}
	result.Losses = append(result.Losses, losses...)
	return nil
}

// declaredSchema resolves what a schema that does not resolve still declares:
// its ontology and storage without the policy, which declares no type, field
// or relation. Any layer file may hold any of the three blocks. A type's own `status` (errs.IsStatusRedeclared) is renamed first,
// as upgrade renames it, and the renamed field is left out, because no entity
// holds it yet and the entity migration places its values. cause is why the
// whole schema did not resolve, returned when nothing helps.
func declaredSchema(root string, cause error) (*schema.ResolvedSchema, error) {
	dir, err := os.MkdirTemp("", "khub-schema-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, ".khub"), 0o777); err != nil {
		return nil, err
	}
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		rel := filepath.Join(".khub", name)
		raw, err := fsio.ReadFile(root, filepath.Join(root, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, cause
		}
		text, err := withoutPolicy(rel, string(raw))
		if err != nil {
			return nil, cause
		}
		if text == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o666); err != nil {
			return nil, err
		}
	}
	target := pyPath(filepath.ToSlash(dir))
	renames, err := renameStatus(target, pyJoin(target, ".khub"))
	if err != nil {
		return nil, cause
	}
	resolved, err := introspect.LoadSchemaAnyVocabulary(dir)
	if err != nil {
		return nil, cause
	}
	for _, r := range renames {
		if r.Name != ".khub/"+presets.OntologyFile {
			continue
		}
		for _, name := range r.Types {
			t, _ := resolved.Types.Get(name)
			kept := schema.NewOrdered[*schema.ResolvedAttribute]()
			for _, k := range t.Attributes.Keys() {
				if a, _ := t.Attributes.Get(k); k != StatusRename {
					kept.Set(k, a)
				}
			}
			t.Attributes = kept
		}
	}
	return resolved, nil
}

// withoutPolicy is a layer file's text without its policy block, and "" when
// nothing else is in it. A file with no such block keeps its bytes. A
// policy.yaml that does not parse holds nothing else unless it says `storage`.
func withoutPolicy(rel, text string) (string, error) {
	doc, err := schema.ParseDoc(rel, text)
	if err != nil {
		if filepath.Base(rel) == presets.PolicyFile && !strings.Contains(text, "storage") {
			return "", nil
		}
		return "", err
	}
	if _, has := doc.Get("policy"); !has {
		return text, nil
	}
	doc.Delete("policy")
	if doc.Len() == 0 {
		return "", nil
	}
	return canon.DumpWide(doc)
}
