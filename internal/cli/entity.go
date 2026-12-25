// entity.go ports cli/entity_cmd.py: the authoring verbs (add/get/edit/link/
// unlink/remove) as thin adapters over internal/entity.
//
// add, edit and query take arbitrary per-type --<field> value pairs, so they
// parse their own flags (see splitDynamic) instead of letting cobra reject the
// unknown ones. A missing required argument is a usage error (exit 2) with a
// hand-written line — these commands opened a wizard for it until 0.9.0; khub
// no longer prompts anywhere.

package cli

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/endgame-build/khub/internal/entity"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/omap"
)

func registerAdd(root *cobra.Command) {
	var (
		id, bodyText, bodyFile, format, actor string
		draft, strict, noTemplate, dryRun     bool
	)
	cmd := newCmd("add [TYPE]",
		"Create an entity: khub add opportunity --client initech --owner noor --stage prospect.",
		"[TYPE]", nil)
	// The second docstring paragraph, which Typer prints under the usage line.
	cmd.Long = cmd.Short + "\n\nA missing TYPE is a usage error; every field is a flag."
	cmd.DisableFlagParsing = true
	cmd.Flags().StringVar(&id, "id", "", "Explicit slug (slugified). Without it the id is minted from name, then title, in the type's scheme (`khub schema show TYPE` names it); a type with neither refuses, so pass --id for a type you do not title.")
	cmd.Flags().BoolVar(&draft, "draft", false, "Mark the entity unpublished (default: active).")
	cmd.Flags().BoolVar(&strict, "strict", false, "Reject fields the schema does not declare.")
	cmd.Flags().StringVar(&bodyText, "body", "", "Body prose as a string.")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Read the body from a file ('-' for stdin).")
	cmd.Flags().BoolVar(&noTemplate, "no-template", false,
		"Start with an empty body. Refused on a type whose template has a required heading, "+
			"since the result would fail validate; use --body to supply your own sections.")
	cmd.Flags().StringVar(&actor, "by", "", actorHelp)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, dryRunHelp)
	cmd.Flags().StringVar(&format, "format", "text", "text or json (emits the written record).")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		positional, extra, err := splitDynamic(cmd, args, 1)
		if err != nil {
			return clickUsageErr(cmd.CommandPath(), "[TYPE]", clickFlagMessage(cmd, err))
		}
		if helpRequested(cmd) {
			return cmd.Help()
		}
		return Guard(format, func() error {
			ws, rerr := resolveRoot()
			if rerr != nil {
				return rerr
			}
			if serr := refuseAmbiguousFlag(cmd, ws, arg(positional, 0), ""); serr != nil {
				return serr
			}
			fields, ferr := fieldsOrUsage(cmd, extra, "[TYPE]")
			if ferr != nil {
				return ferr
			}
			body, berr := pickBody(cmd, bodyText, bodyFile)
			if berr != nil {
				if errors.Is(berr, errBothBodies) {
					return badParameter(cmd.CommandPath(), "[TYPE]", berr.Error())
				}
				return berr
			}
			text := ""
			if body != nil {
				text = *body
			}
			typeName := arg(positional, 0)
			if typeName == "" {
				fmt.Fprintln(os.Stderr, "Missing argument 'TYPE' (e.g. project).")
				return &ExitError{Code: 2}
			}
			result, cerr := entity.Create(ws, typeName, entity.CreateOpts{
				Fields: fields, ID: explicitID(cmd, id), Draft: draft, Body: text,
				Strict: strict, UseTemplate: !noTemplate, Actor: actor, DryRun: dryRun,
			})
			if cerr != nil {
				return emptyIDError(cmd, id, cerr)
			}
			if result.HeldBy != "" {
				Note(printable(fmt.Sprintf("'%s' already names %s; if they are the same thing, keep that entity and drop this one",
					result.HeldName, result.HeldBy)))
			}
			record := refRecord(ws, result.Type, result.Slug, result.Path, result.Draft, result.Locator, result.Revision)
			verb := "Created"
			if dryRun {
				record, verb = preview(record, true), "Would create" // a create always writes
			} else {
				warnAfterWrite(cmd, ws)
			}
			return Emit(record, format, func() {
				fmt.Println(relPath(ws, result.Path))
				state := "active"
				if result.Draft {
					state = "draft"
				}
				fmt.Printf("%s %s '%s' (%s)\n", verb, result.Type, result.Slug, state)
			})
		})
	}
	root.AddCommand(cmd)
}

func registerGet(root *cobra.Command) {
	var format string
	var edges, byPath bool
	cmd := newCmd("get [ID]...", "Read entities' frontmatter and body, optionally with derived edges.",
		"[ID]...", func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				ws, err := resolveRoot()
				if err != nil {
					return err
				}
				if len(args) == 0 {
					fmt.Fprintln(os.Stderr, "Missing argument 'ID'.")
					return &ExitError{Code: 2}
				}
				if len(args) > 1 && format == "raw" {
					return errs.New("batch_raw", "Raw output requires exactly one ID")
				}
				var views []*entity.EntityView
				if byPath {
					if slices.Contains(args, "") {
						return &errs.Usage{Message: "An empty string is not a file path"}
					}
					// A relative path reads from the working directory, as
					// --body-file does; -C picks the workspace, not the base.
					cwd, cerr := os.Getwd()
					if cerr != nil {
						return cerr
					}
					views, err = entity.GetManyByPath(ws, cwd, args, edges)
				} else {
					views, err = entity.GetMany(ws, args, edges)
				}
				if err != nil {
					return err
				}
				if format == "raw" {
					_, werr := fmt.Fprint(os.Stdout, views[0].Raw)
					return werr
				}
				if len(views) == 1 {
					return Emit(getRecord(ws, views[0]), format, func() { printEntityTable(views[0]) })
				}
				return Emit(getRecords(ws, views), format, func() {
					for _, view := range views {
						fmt.Println(view.Type + "/" + view.Slug)
						printEntityTable(view)
					}
				})
			})
		})
	cmd.Flags().BoolVar(&edges, "edges", false, "Include stored and derived edges.")
	cmd.Flags().BoolVar(&byPath, "path", false, "Read each ID as a file path, relative to the current directory or absolute, and get the entity in it.")
	cmd.Flags().StringVar(&format, "format", "text", "json, table, raw, or text (Rich on a TTY).")
	root.AddCommand(cmd)
}

func registerEdit(root *cobra.Command) {
	var bodyText, bodyFile, format, actor, ifRevision string
	var strict, dryRun bool
	cmd := newCmd("edit [ID]",
		"Edit an entity: khub edit initech-deal stage proposal-sent  (or --field value).",
		"[ID]", nil)
	cmd.Long = cmd.Short + "\n\nA missing ID is a usage error; the field and value are positional or flags."
	cmd.DisableFlagParsing = true
	cmd.Flags().BoolVar(&strict, "strict", false, "Reject fields the schema does not declare.")
	cmd.Flags().StringVar(&bodyText, "body", "", "Replace the body with this string ('' clears it).")
	cmd.Flags().StringVar(&bodyFile, "body-file", "", "Replace the body from a file ('-' for stdin).")
	cmd.Flags().StringVar(&actor, "by", "", actorHelp)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, dryRunHelp)
	cmd.Flags().StringVar(&ifRevision, ifRevisionFlag, "", ifRevisionHelp)
	cmd.Flags().StringVar(&format, "format", "text", "text or json (emits the updated record).")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		positional, extra, err := splitDynamic(cmd, args, 1)
		if err != nil {
			return clickUsageErr(cmd.CommandPath(), "[ID]", clickFlagMessage(cmd, err))
		}
		if helpRequested(cmd) {
			return cmd.Help()
		}
		return Guard(format, func() error {
			ws, rerr := resolveRoot()
			if rerr != nil {
				return rerr
			}
			if serr := refuseAmbiguousFlag(cmd, ws, "", arg(positional, 0)); serr != nil {
				return serr
			}
			fields, ferr := fieldsOrUsage(cmd, extra, "[ID]")
			if ferr != nil {
				return ferr
			}
			body, berr := pickBody(cmd, bodyText, bodyFile)
			if berr != nil {
				if errors.Is(berr, errBothBodies) {
					return badParameter(cmd.CommandPath(), "[ID]", berr.Error())
				}
				return berr
			}
			id := arg(positional, 0)
			if id == "" {
				fmt.Fprintln(os.Stderr, "Missing argument 'ID'.")
				return &ExitError{Code: 2}
			}
			result, uerr := entity.Update(ws, id, entity.UpdateOpts{
				Fields: fields, Body: body, Strict: strict, Actor: actor, DryRun: dryRun,
				IfRevision: optString(cmd, ifRevisionFlag, ifRevision),
			})
			if uerr != nil {
				return uerr
			}
			record := refRecord(ws, result.Type, result.Slug, result.Path, result.Draft, result.Locator, result.Revision)
			if !dryRun {
				warnAfterWrite(cmd, ws)
				return Emit(record, format, func() { fmt.Printf("Updated %s '%s'\n", result.Type, result.Slug) })
			}
			return Emit(preview(record, result.Changed), format, func() {
				if !result.Changed {
					fmt.Printf("No change to %s '%s'\n", result.Type, result.Slug)
					return
				}
				fmt.Printf("Would update %s '%s'\n", result.Type, result.Slug)
			})
		})
	}
	root.AddCommand(cmd)
}

// actorHelp is the one --by help line the four write verbs share.
const actorHelp = "Who the write is stamped as in generated.by. Default: KHUB_ACTOR, " +
	"then agent/claude-code under Claude Code, then khub/<version>."

// ifRevisionFlag guards the verbs that change an existing entity: edit, link,
// unlink, remove and verify. It binds through optString, so an empty value (an
// unset shell variable) is a token that never matches, not a missing guard.
const (
	ifRevisionFlag = "if-revision"
	ifRevisionHelp = "Refuse (concurrent_modification) unless the entity is still at this revision, the one a read returned."
)

func registerLink(root *cobra.Command) {
	var format, actor, ifRevision string
	var dryRun bool
	cmd := newCmd("link [ID] [PREDICATE] [TARGET]", "Add a relation: khub link initech-pov partner northwind.",
		"[ID] [PREDICATE] [TARGET]", func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				ws, err := resolveRoot()
				if err != nil {
					return err
				}
				if len(args) < 3 {
					fmt.Fprintln(os.Stderr, "Provide ID PREDICATE TARGET.")
					return &ExitError{Code: 2}
				}
				result, err := entity.Link(ws, args[0], args[1], args[2], actor, dryRun, optString(cmd, ifRevisionFlag, ifRevision))
				if err != nil {
					return err
				}
				verb := "Linked"
				if dryRun {
					verb = "Would link"
				} else {
					warnAfterWrite(cmd, ws)
				}
				return Emit(edgeOutput(result, dryRun), format, func() {
					// An unchanged edge already existed — idempotent success (exit 0).
					if !result.Changed {
						fmt.Println("Edge already present")
						return
					}
					fmt.Printf("%s %s --%s--> %s\n", verb, result.Slug, result.Predicate, result.Target)
				})
			})
		})
	cmd.Args = clickArity(3)
	cmd.Flags().StringVar(&actor, "by", "", actorHelp)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, dryRunHelp)
	cmd.Flags().StringVar(&ifRevision, ifRevisionFlag, "", ifRevisionHelp)
	cmd.Flags().StringVar(&format, "format", "text", "text or json (emits the edge record).")
	root.AddCommand(cmd)
}

func registerUnlink(root *cobra.Command) {
	var format, actor, ifRevision string
	var dryRun bool
	cmd := newCmd("unlink [ID] [PREDICATE] [TARGET]", "Remove a relation: khub unlink initech-pov partner northwind.",
		"[ID] [PREDICATE] [TARGET]", func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				ws, err := resolveRoot()
				if err != nil {
					return err
				}
				if len(args) < 3 {
					fmt.Fprintln(os.Stderr, "Provide ID PREDICATE TARGET.")
					return &ExitError{Code: 2}
				}
				result, err := entity.Unlink(ws, args[0], args[1], args[2], actor, dryRun, optString(cmd, ifRevisionFlag, ifRevision))
				if err != nil {
					return err
				}
				verb := "Unlinked"
				if dryRun {
					verb = "Would unlink"
				} else {
					warnAfterWrite(cmd, ws)
				}
				return Emit(edgeOutput(result, dryRun), format, func() {
					// No such edge — idempotent no-op success (exit 0).
					if !result.Changed {
						fmt.Printf("No edge %s -> %s on %s\n", result.Predicate, result.Target, result.Slug)
						return
					}
					fmt.Printf("%s %s --%s--> %s\n", verb, result.Slug, result.Predicate, result.Target)
				})
			})
		})
	cmd.Args = clickArity(3)
	cmd.Flags().StringVar(&actor, "by", "", actorHelp)
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, dryRunHelp)
	cmd.Flags().StringVar(&ifRevision, ifRevisionFlag, "", ifRevisionHelp)
	cmd.Flags().StringVar(&format, "format", "text", "text or json (emits the edge record).")
	root.AddCommand(cmd)
}

func registerRemove(root *cobra.Command) {
	var format, ifRevision string
	var force, dryRun bool
	cmd := newCmd("remove [ID]", "Remove an entity, guarded by inbound edges: khub remove old-fragment [--force].",
		"[ID]", func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				ws, err := resolveRoot()
				if err != nil {
					return err
				}
				if len(args) == 0 {
					fmt.Fprintln(os.Stderr, "Missing argument 'ID'.")
					return &ExitError{Code: 2}
				}
				result, err := entity.Delete(ws, args[0], force, dryRun, optString(cmd, ifRevisionFlag, ifRevision))
				if err != nil {
					return err
				}
				if result.Removed {
					record := omap.New()
					record.Set("id", result.Type+"/"+result.Slug)
					record.Set("type", result.Type)
					record.Set("slug", result.Slug)
					record.Set("removed", true)
					if !dryRun {
						warnAfterWrite(cmd, ws)
						return Emit(record, format, func() {
							fmt.Printf("Removed %s '%s'\n", result.Type, result.Slug)
						})
					}
					// What --force would leave dangling: the edges the guard
					// would have refused on, empty without them.
					inbound := make([]any, 0, len(result.Inbound))
					for _, edge := range result.Inbound {
						row := omap.New()
						row.Set("id", edge.SourceType+"/"+edge.SourceSlug)
						row.Set("predicate", edge.Predicate)
						inbound = append(inbound, row)
					}
					record.Set("inbound", inbound)
					return Emit(preview(record, true), format, func() {
						fmt.Printf("Would remove %s '%s'\n", result.Type, result.Slug)
						if len(result.Inbound) == 0 {
							return
						}
						edges := "edges"
						if len(result.Inbound) == 1 {
							edges = "edge"
						}
						fmt.Printf("Would leave %d inbound %s dangling:\n", len(result.Inbound), edges)
						for _, edge := range result.Inbound {
							fmt.Printf("  %s/%s --%s-->\n", edge.SourceType, edge.SourceSlug, edge.Predicate)
						}
					})
				}
				refusal := errs.InboundEdgeRefusal(result.Type, result.Slug, len(result.Inbound))
				if WantJSON(format) {
					// A refusal is a failure: let Guard render the shared {"error": …}
					// envelope rather than a bespoke payload no other command emits.
					return refusal
				}
				fmt.Fprintln(os.Stderr, refusal.Message)
				for _, edge := range result.Inbound {
					fmt.Fprintf(os.Stderr, "  %s/%s --%s-->\n",
						edge.SourceType, edge.SourceSlug, edge.Predicate)
				}
				return &ExitError{Code: 2} // a refusal: nothing was removed
			})
		})
	cmd.Args = clickArity(1)
	cmd.Flags().BoolVar(&force, "force", false, "Delete despite inbound edges (leaves them dangling).")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, dryRunHelp)
	cmd.Flags().StringVar(&ifRevision, ifRevisionFlag, "", ifRevisionHelp)
	cmd.Flags().StringVar(&format, "format", "text", "text or json (emits the removed record).")
	root.AddCommand(cmd)
}

// emptyIDSentinel stands in for `--id ""`. Typer's Option(None) makes "an
// explicit empty --id" and "no --id at all" two different requests: the first
// is an invalid slug (or, on a singleton, an id that is not the type name), the
// second mints one. internal/entity spells "an id was given" as a non-empty
// string, so the CLI substitutes an all-symbol sentinel, which fails at exactly
// the gate Python's empty string does — after unknown_type, field validation
// and referential integrity, never before them — then restores ” in the
// message.
const emptyIDSentinel = "-"

// explicitID is Typer's Option(None) for --id.
func explicitID(cmd *cobra.Command, id string) string {
	if given := optString(cmd, "id", id); given != nil && *given == "" {
		return emptyIDSentinel
	}
	return id
}

// emptyIDError re-labels the sentinel's slug error as the one Python raises for
// an explicitly empty --id.
func emptyIDError(cmd *cobra.Command, id string, err error) error {
	if given := optString(cmd, "id", id); given == nil || *given != "" {
		return err
	}
	var located *errs.Located
	if errors.As(err, &located) && located.Code == "invalid_slug" {
		return errs.InvalidSlug("")
	}
	return err
}

// --- records / tables ---------------------------------------------------------

// refRecord is entity_cmd._ref_record: the type/slug reference add and edit
// emit. locator lands only on a collection row, and revision only when there is
// a stored entity to name (an add's dry run leaves none).
func refRecord(ws, typeName, slug, path string, draft bool, locator, revision string) *omap.Map {
	record := omap.New()
	record.Set("id", typeName+"/"+slug)
	record.Set("type", typeName)
	record.Set("slug", slug)
	record.Set("path", relPath(ws, path))
	record.Set("draft", draft)
	if locator != "" {
		record.Set("locator", locator)
	}
	if revision != "" {
		record.Set("revision", revision)
	}
	return record
}

// dryRunHelp is the one --dry-run line the five write verbs share.
const dryRunHelp = "Run every check the write runs and print what it would emit; write nothing."

// preview is the one shape every write verb's --dry-run prints: the record the
// write would emit, then `changed` (whether the write would move a byte on
// disk; link and unlink already carry it in place) and `dry_run: true`. The
// refusals are the write's own, on the same exit codes.
func preview(record *omap.Map, changed bool) *omap.Map {
	if _, has := record.Get("changed"); !has {
		record.Set("changed", changed)
	}
	record.Set("dry_run", true)
	return record
}

// edgeOutput is link's and unlink's record, as a preview on a dry run.
func edgeOutput(result *entity.LinkResult, dryRun bool) *omap.Map {
	record := edgeRecord(result)
	if dryRun {
		return preview(record, result.Changed)
	}
	return record
}

// edgeRecord is entity_cmd._edge_record. `changed` is the whole point: both
// verbs are idempotent and exit 0 either way, so prose alone left an agent
// unable to tell a created edge from one that was already there.
func edgeRecord(result *entity.LinkResult) *omap.Map {
	record := omap.New()
	record.Set("id", result.Type+"/"+result.Slug)
	record.Set("type", result.Type)
	record.Set("slug", result.Slug)
	record.Set("predicate", result.Predicate)
	record.Set("target", result.Target)
	record.Set("changed", result.Changed)
	record.Set("revision", result.Revision)
	return record
}

// getRecords builds one record per entity, however often it is named.
func getRecords(ws string, views []*entity.EntityView) []any {
	records := make([]any, len(views))
	built := map[*entity.EntityView]*omap.Map{}
	for i, view := range views {
		if built[view] == nil {
			built[view] = getRecord(ws, view)
		}
		records[i] = built[view]
	}
	return records
}

func getRecord(ws string, view *entity.EntityView) *omap.Map {
	record := omap.New()
	record.Set("id", view.Type+"/"+view.Slug)
	record.Set("type", view.Type)
	record.Set("slug", view.Slug)
	record.Set("path", relPath(ws, view.Path))
	record.Set("frontmatter", view.Meta)
	record.Set("body", view.Body)
	if view.Locator != "" {
		record.Set("locator", view.Locator)
	}
	if view.Edges != nil {
		edges := make([]any, 0, len(view.Edges))
		for _, e := range view.Edges {
			edge := omap.New()
			edge.Set("predicate", e.Predicate)
			edge.Set("target", e.Target)
			edge.Set("derived", e.Derived)
			edges = append(edges, edge)
		}
		record.Set("edges", edges)
	}
	record.Set("revision", view.Revision)
	record.Set("trust", view.Trust)
	return record
}

func printEntityTable(view *entity.EntityView) {
	rows := [][]string{}
	for _, key := range view.Meta.Keys() {
		value, _ := view.Meta.Get(key)
		rows = append(rows, []string{key, pyStr(value)})
	}
	for _, edge := range view.Edges {
		kind := "stored"
		if edge.Derived {
			kind = "derived"
		}
		rows = append(rows, []string{fmt.Sprintf("%s (%s)", edge.Predicate, kind), edge.Target})
	}
	if body := strings.TrimSpace(view.Body); body != "" {
		rows = append(rows, []string{"body", body})
	}
	printTable(view.Type+"/"+view.Slug, []string{"field", "value"}, rows)
}
