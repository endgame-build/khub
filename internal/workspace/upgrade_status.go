package workspace

import (
	"errors"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/fsio"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
	"github.com/endgame-build/khub/internal/presets"
)

// ActionRenamed is the ConfigChange action for an ontology in which upgrade
// renamed a type's own `status` to StatusRename.
const ActionRenamed = "renamed"

// StatusRename is the name a type's own `status` attribute takes when upgrade
// keeps the workspace's ontology. The base `status` holds the OKF lifecycle
// only (§5.4); the migration then moves each value the base enum lacks into
// the renamed field, whose enum holds it.
const StatusRename = "state"

// renameStatus renames every `status` the resolver refuses as a type's own
// (errs.IsStatusRedeclared) to StatusRename in the workspace ontology, in
// either vocabulary, and reports the change, the renamed types in Types. It asks the resolver
// which type to rename, so the rule keys on the attribute's facets and never
// on a type name. The original is kept as the ontology's .bak. A type that
// already declares StatusRename is refused: which name it should take is the
// author's call. An ontology the resolver accepts, or refuses for any other
// reason, is left alone.
func renameStatus(target, khubDir string) (ConfigChange, bool, error) {
	path := pyJoin(khubDir, presets.OntologyFile)
	original, err := fsio.ReadFile(osPath(target), osPath(path))
	if err != nil {
		return ConfigChange{}, false, nil // the resolver reports a missing ontology
	}
	text := string(original)
	var renamed []string
	for {
		_, rerr := introspect.LoadSchemaAnyVocabulary(osPath(target))
		if !errs.IsStatusRedeclared(rerr) {
			break
		}
		var refused *errs.Located
		errors.As(rerr, &refused)
		tn := refused.Type
		doc, nonMap, err := canon.LoadDocMap(text, canon.Mode12)
		if err != nil || nonMap != nil || doc == nil {
			return ConfigChange{}, false, rerr
		}
		renames, ok, taken := renameIn(doc, tn)
		if taken {
			return ConfigChange{}, false, errs.StatusStateTaken(tn)
		}
		if !ok {
			return ConfigChange{}, false, rerr // a type the document does not spell as the resolver read it
		}
		out, err := canon.SpliceMapping([]byte(text), doc, canon.Mode12, renames...)
		if errors.Is(err, canon.ErrNoSplice) {
			dumped, derr := canon.DumpWide(doc)
			if derr != nil {
				return ConfigChange{}, false, derr
			}
			out = []byte(dumped)
		} else if err != nil {
			return ConfigChange{}, false, err
		}
		text = string(out)
		if err := fsio.AtomicWriteIn(osPath(target), osPath(path), out); err != nil {
			return ConfigChange{}, false, err
		}
		renamed = append(renamed, tn)
	}
	if len(renamed) == 0 {
		return ConfigChange{}, false, nil
	}
	backup := path + ".bak"
	if err := fsio.AtomicWriteIn(osPath(target), osPath(backup), original); err != nil {
		return ConfigChange{}, false, err
	}
	return ConfigChange{Name: relTo(target, path), Action: ActionRenamed, Backup: relTo(target, backup), Types: renamed}, true, nil
}

// renameIn renames type tn's `status` in doc, khub's vocabulary or Ossie, and
// returns the key renames a splice needs. ok is false when doc declares no
// such attribute; taken is true when tn already declares StatusRename.
func renameIn(doc *omap.Map, tn string) (renames []canon.Rename, ok, taken bool) {
	switch ontology := doc.Value("ontology").(type) {
	case *omap.Map:
		attrs, found := mapAt(ontology, "entities", tn, "attributes")
		if !found {
			return nil, false, false
		}
		if _, has := attrs.Get("status"); !has {
			return nil, false, false
		}
		if _, has := attrs.Get(StatusRename); has {
			return nil, false, true
		}
		next := omap.New()
		for _, k := range attrs.Keys() {
			v, _ := attrs.Get(k)
			if k == "status" {
				k = StatusRename
			}
			next.Set(k, v)
		}
		entity, _ := mapAt(ontology, "entities", tn)
		entity.Set("attributes", next)
		return []canon.Rename{{Path: []string{"ontology", "entities", tn, "attributes", "status"}, To: StatusRename}}, true, false
	case []any:
		for _, item := range ontology {
			m, isMap := item.(*omap.Map)
			if !isMap || m.Value("type") != "EntityType" || m.Value("concept") != tn {
				continue
			}
			rels, _ := m.Value("relationships").([]any)
			var status *omap.Map
			for _, r := range rels {
				rm, isMap := r.(*omap.Map)
				if !isMap {
					continue
				}
				switch rm.Value("name") {
				case StatusRename:
					return nil, false, true
				case "status":
					status = rm
				}
			}
			if status == nil {
				return nil, false, false
			}
			status.Set("name", StatusRename)
			if verbs, isList := status.Value("verbalizes").([]any); isList {
				for i, v := range verbs {
					if s, isStr := v.(string); isStr {
						verbs[i] = strings.ReplaceAll(s, " status ", " "+StatusRename+" ")
					}
				}
			}
			if rules, isList := m.Value("requires").([]any); isList {
				for i, v := range rules {
					s, isStr := v.(string)
					if cl := ossie.Classify(s); isStr && cl.Kind == ossie.Presence && cl.Subject.Is(tn) && cl.Member.Is("status") {
						rules[i] = tn + "." + StatusRename
					}
				}
			}
			if khub, found := mapAt(m, "annotations", "khub"); found {
				if opt, isList := khub.Value("optional").([]any); isList {
					for i, v := range opt {
						if v == "status" {
							opt[i] = StatusRename
						}
					}
				}
			}
			return nil, true, false
		}
	}
	return nil, false, false
}
