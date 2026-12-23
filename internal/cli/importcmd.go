// importcmd.go is `khub import`: read an OKF bundle into the workspace as
// drafts (`--okf`), or merge an Apache Ossie semantic model into the
// workspace's (`--ossie`). (The file is not import.go: `import` is a Go keyword
// and reads badly as a file name beside it.)

package cli

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/okfimport"
	"github.com/endgame-build/khub/internal/omap"
)

func registerImport(root *cobra.Command) {
	var format, okf, model, typeMap, by string
	var dryRun bool
	cmd := newCmd("import", "Read an OKF bundle or an Ossie semantic model: khub import --okf DIR | --ossie FILE.",
		"", func(cmd *cobra.Command, args []string) error {
			switch {
			case okf == "" && model == "":
				return clickUsageErr(cmd.CommandPath(), "", "Missing option '--okf' or '--ossie'.")
			case okf != "" && model != "":
				return clickUsageErr(cmd.CommandPath(), "", "Pass '--okf' or '--ossie', not both.")
			case model != "" && typeMap != "":
				return clickUsageErr(cmd.CommandPath(), "", "Option '--type-map' maps OKF types; it does not apply to '--ossie'.")
			case model != "":
				return importModel(format, model, by, dryRun)
			}
			return Guard(format, func() error {
				ws, err := resolveRoot()
				if err != nil {
					return err
				}
				res, err := okfimport.Import(ws, okf, okfimport.Options{TypeMap: typeMap, Actor: by, DryRun: dryRun})
				if err != nil {
					return err
				}
				return Emit(importPayload(filepath.ToSlash(okf), res, dryRun), format, func() {
					verb := "Imported"
					if dryRun {
						fmt.Println(dryRunNote)
						verb = "Would import"
					}
					// Concept ids and parser messages come from the bundle, which
					// is untrusted: nothing in them reaches the terminal as a
					// control sequence.
					fmt.Printf("%s %d concepts from %s as drafts; skipped %d\n",
						verb, len(res.Imported), printable(filepath.ToSlash(okf)), len(res.Skipped))
					for _, s := range res.Skipped {
						fmt.Printf("  skipped %s (%s): %s\n", printable(s.Concept), s.Reason, printable(s.Message))
					}
					for _, u := range res.Unresolved {
						fmt.Printf("  unresolved %s %s: %s (kept in okf_unresolved)\n",
							printable(u.Concept), u.Field, printable(u.Value))
					}
					fmt.Printf("links: %d resolved, %d broken, %d external; %d references added\n",
						res.Links.Resolved, res.Links.Broken, res.Links.External, res.ReferencesAdded)
				})
			})
		})
	cmd.Args = clickArity(0)
	cmd.Long = cmd.Short + "\n\nEvery `.md` concept in the bundle except index.md and log.md lands as a draft in " +
		"the type its `type` names, matched by name or slug, or mapped with --type-map. Frontmatter is kept " +
		"as written, unknown keys included. The id is the type's scheme around the file's stem, as add mints " +
		"one, with the stem kept in `aliases` unless another entity already answers to it. The bundle's " +
		"`verified` is kept as `okf_verified` and never counted, and a relation value nothing answers to " +
		"is kept in `okf_unresolved`; a concept already carrying the key import writes is skipped. A link " +
		"to another imported concept becomes a `references` edge; export's `# Related` section is read back " +
		"into relations. A concept that cannot land is skipped and reported. The concepts that land are " +
		"written all or none, and nothing is written to the bundle.\n\n--ossie merges an Apache Ossie semantic model into the " +
		"workspace's, item by item and by name within each list. A new item lands as a draft; an existing " +
		"item takes the model's keys and keeps khub's fields; an item the model does not hold stays. A join " +
		"whose datasets are missing is skipped, and each metric's expression links the datasets it names. " +
		"The model is written all or none."
	cmd.Flags().StringVar(&okf, "okf", "", "The OKF bundle directory to read.")
	cmd.Flags().StringVar(&model, "ossie", "", "The Apache Ossie semantic model file to merge.")
	cmd.Flags().StringVar(&typeMap, "type-map", "", "A YAML file mapping OKF types to this workspace's types.")
	cmd.Flags().StringVar(&by, "by", "",
		"Who `generated.by` records on a concept or item that has no `generated`. Default: KHUB_ACTOR, then agent/claude-code under Claude Code, then khub/<version>.")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Plan the import and write nothing.")
	cmd.Flags().StringVar(&format, "format", "text", "text or json (every imported and skipped concept).")
	root.AddCommand(cmd)
}

// importPayload is the JSON contract: what landed, what did not and why, and
// what the links resolved to.
func importPayload(bundle string, res *okfimport.Result, dryRun bool) *omap.Map {
	payload := omap.New()
	payload.Set("bundle", bundle)
	imported := make([]any, 0, len(res.Imported))
	for _, c := range res.Imported {
		rec := omap.New()
		rec.Set("concept", c.Concept)
		rec.Set("id", c.ID)
		rec.Set("path", c.Path)
		rec.Set("okf_type", c.OKFType)
		rec.Set("alias", nullable(c.Alias))
		rec.Set("alias_dropped", nullable(c.AliasDropped))
		rec.Set("status_was", nullable(c.StatusWas))
		rec.Set("verified_quarantined", c.VerifiedQuarantined)
		imported = append(imported, rec)
	}
	payload.Set("imported", imported)
	skipped := make([]any, 0, len(res.Skipped))
	for _, s := range res.Skipped {
		rec := omap.New()
		rec.Set("concept", s.Concept)
		rec.Set("reason", s.Reason)
		rec.Set("message", s.Message)
		skipped = append(skipped, rec)
	}
	payload.Set("skipped", skipped)
	unresolved := make([]any, 0, len(res.Unresolved))
	for _, u := range res.Unresolved {
		rec := omap.New()
		rec.Set("concept", u.Concept)
		rec.Set("field", u.Field)
		rec.Set("value", u.Value)
		unresolved = append(unresolved, rec)
	}
	payload.Set("unresolved", unresolved)
	payload.Set("references_added", res.ReferencesAdded)
	links := omap.New()
	links.Set("resolved", res.Links.Resolved)
	links.Set("broken", res.Links.Broken)
	links.Set("external", res.Links.External)
	payload.Set("links", links)
	payload.Set("dry_run", dryRun)
	return payload
}

// importModel is `import --ossie FILE`.
func importModel(format, file, by string, dryRun bool) error {
	return Guard(format, func() error {
		ws, err := resolveRoot()
		if err != nil {
			return err
		}
		res, err := entity.ImportModel(ws, file, by, dryRun)
		if err != nil {
			return err
		}
		return Emit(modelPayload(filepath.ToSlash(file), res, dryRun), format, func() {
			verb := "Imported"
			if dryRun {
				fmt.Println(dryRunNote)
				verb = "Would import"
			}
			count := map[string]int{}
			for _, it := range res.Items {
				count[it.Action]++
			}
			// Names and messages come from the model, which is untrusted.
			fmt.Printf("%s %d items from %s: %d added as drafts, %d updated, %d unchanged; skipped %d\n",
				verb, len(res.Items), printable(filepath.ToSlash(file)),
				count["added"], count["updated"], count["unchanged"], len(res.Skipped))
			for _, s := range res.Skipped {
				fmt.Printf("  skipped %s %s (%s): %s\n", s.Kind, printable(s.Name), s.Reason, printable(s.Message))
			}
			for _, it := range res.Items {
				if len(it.Changed) > 0 {
					fmt.Printf("  replaced in %s: %s\n", printable(it.ID), printable(strings.Join(it.Changed, ", ")))
				}
				if it.KhubIgnored {
					fmt.Printf("  ignored the KHUB entry of %s\n", printable(it.ID))
				}
			}
			if res.LinkRelation == "" {
				fmt.Printf("metric links: none filled (%s)\n", res.LinkNote)
			} else {
				fmt.Printf("metric links: %d added to %s\n", res.LinksAdded, res.LinkRelation)
			}
		})
	})
}

// modelPayload is the JSON contract of `import --ossie`.
func modelPayload(file string, res *entity.ModelImport, dryRun bool) *omap.Map {
	payload := omap.New()
	payload.Set("model", file)
	payload.Set("path", nullable(res.Path))
	items := make([]any, 0, len(res.Items))
	for _, it := range res.Items {
		rec := omap.New()
		rec.Set("kind", it.Kind)
		rec.Set("name", it.Name)
		rec.Set("id", it.ID)
		rec.Set("action", it.Action)
		changed := make([]any, 0, len(it.Changed))
		for _, k := range it.Changed {
			changed = append(changed, k)
		}
		rec.Set("changed", changed)
		rec.Set("khub_ignored", it.KhubIgnored)
		items = append(items, rec)
	}
	payload.Set("imported", items)
	skipped := make([]any, 0, len(res.Skipped))
	for _, s := range res.Skipped {
		rec := omap.New()
		rec.Set("kind", s.Kind)
		rec.Set("name", s.Name)
		rec.Set("reason", s.Reason)
		rec.Set("message", s.Message)
		skipped = append(skipped, rec)
	}
	payload.Set("skipped", skipped)
	links := omap.New()
	links.Set("relation", nullable(res.LinkRelation))
	links.Set("added", res.LinksAdded)
	links.Set("note", nullable(res.LinkNote))
	payload.Set("links", links)
	payload.Set("dry_run", dryRun)
	return payload
}

// dryRunNote opens the human view of a write verb's --dry-run.
const dryRunNote = "dry run — planned outcomes; workspace unchanged"

// printable drops control characters, so text from an untrusted bundle cannot
// steer the terminal.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
}
