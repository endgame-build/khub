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
// old is nil when the schema did not resolve, for oldErr. What its ontology and
// storage declare is then compared alone. When that does not resolve either,
// nobody can say what the upgrade hides, so it refuses unless opt accepts
// errs.UnreadableSchema or keeps the schema. NotCompared then says why there
// is no answer.
func compareSchemas(candidate, root string, old *schema.ResolvedSchema, oldErr error, next *schema.ResolvedSchema, opt UpgradeOptions, result *UpgradeResult) error {
	result.RemovedTypes = []string{}
	result.SchemaChanges = []introspect.Change{}
	result.Losses = []errs.Loss{}
	declarations := old == nil
	if declarations {
		var cause, err error
		if old, cause, err = declaredSchema(root, candidate, oldErr); err != nil {
			return err
		}
		if old == nil {
			reason, _, _ := strings.Cut(cause.Error(), "\n")
			if !opt.NoSchema && !slices.Contains(opt.AcceptLoss, errs.UnreadableSchema) {
				return errs.UpgradeLossUnknown(reason)
			}
			result.NotCompared = reason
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
	if slices.ContainsFunc(losses, func(l errs.Loss) bool { return !slices.Contains(opt.AcceptLoss, l.ID()) }) {
		return errs.UpgradeDataLoss(losses)
	}
	result.Losses = append(result.Losses, losses...)
	return nil
}

// declaredSchema resolves what a schema that does not resolve still declares:
// its ontology and storage without the policy, which declares no type, field
// or relation. Any layer file may hold any of the three blocks. A type's own
// `status` (errs.IsStatusRedeclared) is renamed first, as upgrade renames it,
// and the renamed field is left out, because no entity holds it yet and the
// entity migration places its values. The schema is nil when nothing helps,
// and unread says why; oldErr is why the whole schema did not resolve.
func declaredSchema(root, candidate string, oldErr error) (resolved *schema.ResolvedSchema, unread, err error) {
	dir, err := os.MkdirTemp("", "khub-schema-")
	if err != nil {
		return nil, nil, err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, ".khub"), 0o777); err != nil {
		return nil, nil, err
	}
	placed := false
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		rel := filepath.Join(".khub", name)
		raw, err := fsio.ReadFile(root, filepath.Join(root, rel))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, oldErr, nil
		}
		text, err := withoutPolicy(rel, string(raw))
		if err != nil {
			return nil, oldErr, nil
		}
		if text == "" {
			continue
		}
		placed = placed || declaresStorage(rel, text)
		if err := os.WriteFile(filepath.Join(dir, rel), []byte(text), 0o666); err != nil {
			return nil, nil, err
		}
	}
	target := pyPath(filepath.ToSlash(dir))
	renames, err := renameStatus(target, pyJoin(target, ".khub"))
	if err != nil {
		return nil, oldErr, nil
	}
	resolved, err = introspect.LoadSchemaAnyVocabulary(dir)
	if err != nil {
		return nil, oldErr, nil
	}
	// Without its storage every type would be read in its default place. That
	// is where the entities are only when the preset places none either.
	if !placed {
		raw, err := fsio.ReadFile(candidate, filepath.Join(candidate, ".khub", presets.StorageFile))
		if err != nil {
			return nil, nil, err
		}
		if declaresStorage(presets.StorageFile, string(raw)) {
			return nil, errors.New("no file in .khub/ holds the `storage` block that says where the entities are"), nil
		}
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
	return resolved, nil, nil
}

// declaresStorage reports whether a layer file places at least one type.
func declaresStorage(rel, text string) bool {
	doc, err := schema.ParseDoc(rel, text)
	if err != nil {
		return false
	}
	storage, has := mapAt(doc, "storage")
	return has && storage.Len() > 0
}

// withoutPolicy is a layer file's text without its policy block, and "" when
// nothing else is in it. A file with no such block keeps its bytes. A
// policy.yaml that does not parse holds nothing else unless it names another
// block.
func withoutPolicy(rel, text string) (string, error) {
	doc, err := schema.ParseDoc(rel, text)
	if err != nil {
		if filepath.Base(rel) == presets.PolicyFile && !strings.Contains(text, "storage") && !strings.Contains(text, "ontology") {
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
