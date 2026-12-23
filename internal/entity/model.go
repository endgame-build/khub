package entity

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/collection"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/ossie"
	"github.com/endgame-build/khub/internal/schema"
	"github.com/endgame-build/khub/internal/values"
)

// ModelItem is one item of an imported model that landed, or would land:
// added as a draft, updated, or unchanged. Changed lists the keys of an
// existing item the model replaced, edits made in khub included. KhubIgnored
// reports that the input carried a khub entry, which import never reads.
type ModelItem struct {
	Kind, Name, ID, Action string
	Changed                []string
	KhubIgnored            bool
}

// ModelSkip is one item that did not land, with a code and the reason.
type ModelSkip struct {
	Kind, Name, Reason, Message string
}

// ModelImport is one `import --ossie`. Path is the workspace's model file.
// LinkRelation is the relation import fills from each metric's expression,
// "" when the schema names none or several, as LinkNote then says.
type ModelImport struct {
	Path                   string
	Items                  []ModelItem
	Skipped                []ModelSkip
	LinkRelation, LinkNote string
	LinksAdded             int
}

// ReadModel reads the semantic model at file for `import --ossie`. The file is
// untrusted input, so it loads within canon's limits and must pass
// ossie.CheckModel.
func ReadModel(file string) (*omap.Map, error) {
	text, err := canon.ReadText(file)
	if err != nil {
		return nil, errs.ImportModelUnreadable(file, "cannot be read: "+reason(err))
	}
	return loadModel(file, text)
}

func loadModel(file, text string) (*omap.Map, error) {
	doc, nonMap, err := canon.LoadDocMap(text)
	switch {
	case err != nil:
		return nil, errs.ImportModelUnreadable(file, "is not valid YAML: "+strings.SplitN(reason(err), "\n", 2)[0])
	case nonMap != nil:
		return nil, errs.ImportModelUnreadable(file, "is not a YAML mapping")
	}
	if err := ossie.CheckModel(doc); err != nil {
		return nil, errs.ImportModelUnreadable(file, "is not a model khub reads: "+err.Error())
	}
	return doc, nil
}

func reason(err error) string {
	var l *errs.Located
	if errors.As(err, &l) {
		return l.Message
	}
	return err.Error()
}

// ImportModel merges the semantic model at file into the workspace's model,
// item by item, matched by name within each list.
//
//   - A new item lands as a draft with a `generated` stamp, after the items
//     the list holds.
//   - An existing item takes every key of the input's and loses the keys the
//     input omits; its khub entry stays. The input's khub entries are never
//     read.
//   - An item the input does not hold stays as it is.
//   - A name that differs only in case from an item's, a join whose from or
//     to names no dataset, and a list no type stores are skipped.
//   - Each metric's expression adds the datasets it names to the one many
//     relation from the metrics type to the datasets type.
//
// The model is written once, all or none; a dry run writes nothing.
func ImportModel(root, file, actor string, dryRun bool) (*ModelImport, error) {
	model, err := ReadModel(file)
	if err != nil {
		return nil, err
	}
	out := sink{dry: dryRun}
	return locked(root, out, func() (*ModelImport, error) { return importModel(root, model, actor, out) })
}

func importModel(root string, model *omap.Map, actor string, out sink) (*ModelImport, error) {
	resolved, err := introspect.LoadSchema(root)
	if err != nil {
		return nil, err
	}
	res := &ModelImport{Items: []ModelItem{}, Skipped: []ModelSkip{}}
	types := map[string]*schema.ResolvedType{}
	var first *schema.ResolvedType
	for _, name := range resolved.Types.Keys() {
		if rt, _ := resolved.Types.Get(name); rt.Storage.Fmt == "ossie" {
			types[rt.Storage.Rows] = rt
			first = rt
		}
	}
	res.LinkRelation, res.LinkNote = linkRelation(types)
	if first == nil {
		for _, list := range ossie.Lists {
			for _, it := range itemsOf(model, list) {
				res.Skipped = append(res.Skipped, unmapped(list, it))
			}
		}
		return res, nil
	}
	idx, err := index.Build(root, resolved)
	if err != nil {
		return nil, err
	}
	idx = index.Filter(idx, index.StrayNodes(idx))
	path := collectionFile(root, first)
	res.Path = relSlash(root, path)
	text, err := canon.ReadTextIn(root, path)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		text = ""
	default:
		return nil, err
	}
	doc, err := collection.Load(text, first)
	if err != nil {
		return nil, errs.CannotRoundTrip(filepath.Base(path), err.Error())
	}
	doc.Adopt(model)

	for _, list := range ossie.Lists {
		rtype := types[list]
		for _, item := range itemsOf(model, list) {
			name, _ := item.Get("name")
			slug := name.(string) // CheckModel holds every name to a string
			if rtype == nil {
				res.Skipped = append(res.Skipped, unmapped(list, item))
				continue
			}
			skip := func(code, msg string) { res.Skipped = append(res.Skipped, ModelSkip{list, slug, code, msg}) }
			rows := doc.Rows(rtype)
			prior := doc.Item(rtype, slug)
			if prior == nil {
				if taken := foldedKey(rows, slug); taken != "" {
					skip("name_taken", fmt.Sprintf(
						"'%s' differs from '%s' only in case, which Ossie reads as one name", slug, taken))
					continue
				}
				if err := newName(root, resolved, idx, rtype, slug); err != nil {
					var l *errs.Located
					if !errors.As(err, &l) {
						return nil, err
					}
					skip(l.Code, l.Message)
					continue
				}
			}
			merged, ignored, err := ossie.Merge(list, prior, item)
			if err != nil {
				skip("key_clash", err.Error())
				continue
			}
			if missing := unresolvedRef(list, merged, doc, types[ossie.Datasets]); missing != "" {
				skip("unresolved_target", missing)
				continue
			}
			_, rec := ossie.Project(merged)
			added := 0
			if list == ossie.Metrics && res.LinkRelation != "" {
				expr, _ := merged.Get("expression")
				added = addLinks(rec, res.LinkRelation, ossie.QualifiedNames(expr), doc, types[ossie.Datasets])
				res.LinksAdded += added
			}
			action, changed := "added", []string{}
			if prior == nil {
				rec.Set("status", values.StatusDraft)
				stamp(rtype, rec, actor)
			} else {
				changed = append(changed, ossie.Changed(prior, merged)...)
				action = "updated"
				if len(changed) == 0 && added == 0 {
					action = "unchanged"
				}
			}
			rows.Set(slug, rec)
			doc.Template(rtype, slug, ossie.Template(prior, merged))
			res.Items = append(res.Items, ModelItem{list, slug, rtype.Name + "/" + slug, action, changed, ignored})
		}
	}

	if len(res.Items) == 0 {
		return res, nil // nothing lands, so the model stays as it is, or absent
	}
	dumped, _, err := doc.Render()
	if err != nil {
		return nil, err
	}
	if dumped == text {
		return res, nil
	}
	if err := out.mkdirAll(root, filepath.Dir(path)); err != nil {
		return nil, err
	}
	return res, out.publish(root, path, []byte(dumped), false)
}

func itemsOf(model *omap.Map, list string) []*omap.Map {
	v, _ := model.Get(list)
	raw, _ := v.([]any)
	out := make([]*omap.Map, 0, len(raw))
	for _, it := range raw {
		out = append(out, it.(*omap.Map)) // CheckModel holds every item to a mapping
	}
	return out
}

func unmapped(list string, item *omap.Map) ModelSkip {
	name, _ := item.Get("name")
	return ModelSkip{list, values.Str(name), "unmapped_kind",
		fmt.Sprintf("No type of this workspace stores Ossie %s; declare one with `format: ossie` and `rows: %s`", list, list)}
}

// foldedKey is the row key that names slug in another case, or "".
func foldedKey(rows *omap.Map, slug string) string {
	for _, k := range rows.Keys() {
		if strings.EqualFold(k, slug) {
			return k
		}
	}
	return ""
}

// newName gates a new item's name as add gates an id: its characters and
// length, then the slugs and aliases of the workspace.
func newName(root string, resolved *schema.ResolvedSchema, idx *index.Index, rtype *schema.ResolvedType, slug string) error {
	if _, err := chooseSlug(rtype, nil, slug, errs.Imported); err != nil {
		return err
	}
	_, err := placeNew(root, resolved, idx, rtype, slug, omap.New(), errs.Imported)
	return err
}

// unresolvedRef says which reference of a relationship names no dataset, or
// "". A name matches as Ossie compares names, without case.
func unresolvedRef(list string, item *omap.Map, doc *collection.Doc, datasets *schema.ResolvedType) string {
	for _, k := range ossie.RefKeys(list) {
		v, _ := item.Get(k)
		name := values.Str(v)
		if datasets == nil || foldedKey(doc.Rows(datasets), name) == "" {
			return fmt.Sprintf("Its %s '%s' names no dataset of the model or the input", k, name)
		}
	}
	return ""
}

// linkRelation is the one many relation from the metrics type to the datasets
// type, or "" and why there is none to fill.
func linkRelation(types map[string]*schema.ResolvedType) (string, string) {
	metrics, datasets := types[ossie.Metrics], types[ossie.Datasets]
	if metrics == nil || datasets == nil {
		return "", "no types store both metrics and datasets"
	}
	var found []string
	for _, pred := range metrics.Relations.Keys() {
		rel, _ := metrics.Relations.Get(pred)
		if rel.Many && slices.Equal(rel.Targets, []string{datasets.Name}) {
			found = append(found, pred)
		}
	}
	if len(found) != 1 {
		return "", fmt.Sprintf("%s has %d many relations to %s, not one", metrics.Name, len(found), datasets.Name)
	}
	return found[0], ""
}

// addLinks adds to rec's relation each dataset the names match, and returns
// how many it added. Nothing is removed.
func addLinks(rec *omap.Map, rel string, names []ossie.Name, doc *collection.Doc, datasets *schema.ResolvedType) int {
	cur, _ := rec.Get(rel)
	list := slices.Clone(values.Items(cur))
	added := 0
	for _, n := range names {
		for _, slug := range doc.Rows(datasets).Keys() {
			if !n.Is(slug) || slices.ContainsFunc(list, func(v any) bool { return values.Str(v) == slug || values.Str(v) == datasets.Name+"/"+slug }) {
				continue
			}
			list = append(list, slug)
			added++
		}
	}
	if added > 0 {
		rec.Set(rel, list)
	}
	return added
}
