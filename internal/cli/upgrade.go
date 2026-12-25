// upgrade.go is `khub upgrade`: bring an existing workspace up to the khub
// binary now on PATH. The library call replaces .khub/ from the shipped preset
// and provisions what the ontology gained; two tails follow — wire, index —
// each non-fatal for the same reason init's wire tail is: by the time they run
// the workspace is already upgraded, and aborting there would leave it
// half-done with its context files never re-wired.

package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/values"
	"github.com/endgame-build/khub/internal/wire"
	"github.com/endgame-build/khub/internal/workspace"
)

func registerUpgrade(root *cobra.Command) {
	var noSchema, noWire, dryRun bool
	var unlock, acceptLoss []string
	var format string
	cmd := newCmd("upgrade",
		"Refresh an existing workspace: the shipped schema and templates, new scaffolds, the wire block.",
		"", func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				// resolveRoot, not the cwd: an upgrade in an empty directory
				// must refuse (no_workspace), never quietly scaffold one there
				// and call it an upgrade.
				root, err := resolveRoot()
				if err != nil {
					return err
				}
				// The resolved root is absolute; every path from here on is
				// reported the way init reports the target it was given, so
				// hand the library and the tails the same relative form init
				// hands them ("." at the root).
				ws := displayRoot(root)
				var wireStep tail[wire.Result]
				var indexStep tail[string]
				// held: the library runs the tails inside its own lock after the
				// core commit, so they must not lock again (fsio.Locked is not
				// re-entrant). A dry run previews against a temporary candidate
				// with no lock held, and the DryRun flags below already skip it.
				runTails := func(target string, held bool) {
					wireFn, indexFn := wire.Wire, indexTail
					if held {
						wireFn, indexFn = wire.WireHeld, indexTailHeld
					}
					if !noWire {
						wireStep = tailOf(wireFn(target, wire.Options{Claude: true, Agents: true, DryRun: dryRun}))
					}
					indexStep = indexFn(target)
					if dryRun {
						if wireStep.Result != nil {
							for i := range wireStep.Result.Outcomes {
								outcome := &wireStep.Result.Outcomes[i]
								if rel, err := filepath.Rel(target, outcome.Path); err == nil {
									outcome.Path = filepath.Join(ws, rel)
								}
							}
						}
						// A message may carry the candidate in either form: an OS
						// error the native one, khub's own prose the slash one.
						for _, from := range []string{target, filepath.ToSlash(target)} {
							wireStep.Err = strings.ReplaceAll(wireStep.Err, from, filepath.ToSlash(ws))
							indexStep.Err = strings.ReplaceAll(indexStep.Err, from, filepath.ToSlash(ws))
						}
					}
				}
				opt := workspace.UpgradeOptions{NoSchema: noSchema, DryRun: dryRun, Unlock: unlock, AcceptLoss: acceptLoss}
				if dryRun {
					opt.Preview = func(candidate string) error { runTails(candidate, false); return nil }
				} else {
					opt.Tails = func(root string) { runTails(root, true) }
				}
				result, err := workspace.Upgrade(ws, opt)
				var refused *errs.Located
				if errors.As(err, &refused) && refused.Code == "upgrade_data_loss" {
					noteUnmatched("upgrade", workspace.UnmatchedLosses(acceptLoss, refused.Losses))
				}
				if err != nil {
					return err
				}

				if result.PresetMissing != "" {
					Note("the preset was not read, so `schema_drift` lists nothing: " + result.PresetMissing)
				}
				noteUnmatched("upgrade", result.Unmatched)
				noteUnjudged(result.Unjudged)
				if result.NotCompared != "" {
					Note("the schema before this upgrade could not be read, so what the upgrade removes from it was not compared: " + result.NotCompared)
				}
				payload := upgradePayload(result, wireStep, indexStep)
				return Emit(payload, format, func() {
					if dryRun {
						fmt.Println("dry run — planned outcomes; workspace unchanged")
					}
					wireChanges := 0
					if wireStep.Result != nil {
						for _, o := range wireStep.Result.Outcomes {
							if o.Action != "unchanged" {
								wireChanges++
							}
						}
					}
					idle := len(result.Config) == 0 && len(result.Carried) == 0 && len(result.Dropped) == 0 && len(result.SingletonsCreated) == 0 &&
						len(result.Migrated) == 0 && len(result.MigrationConflicts) == 0 &&
						len(result.SavedQueries) == 0 && len(result.Templates) == 0 &&
						wireChanges == 0 &&
						indexStep.Err == "" && *indexStep.Result == "unchanged"
					if idle {
						fmt.Println("nothing to do — already up to date")
					} else {
						for _, c := range result.Config {
							fmt.Printf("%s %s\n", c.Action, c.Name)
							switch {
							case c.Action == workspace.ActionRenamed:
								fmt.Printf("  status → %s on %s; the original is in %s\n",
									workspace.StatusRename, strings.Join(c.Types, ", "), c.Backup)
							case c.Backup == "":
							case c.Action == workspace.ActionConverted:
								fmt.Printf("  the original, in khub's vocabulary, is in %s\n", c.Backup)
							default:
								fmt.Printf("  your edits are in %s — khub replaced a file you had changed\n",
									c.Backup)
							}
						}
						for _, c := range result.Carried {
							fmt.Printf("kept %s %s.%s from your workspace\n", c.File, c.Type, c.Key)
						}
						for _, d := range result.Dropped {
							fmt.Printf("dropped %s %s.%s from your workspace: %s\n", d.File, d.Type, d.Key, d.Reason)
						}
						for _, l := range result.LocationsKept {
							fmt.Printf("%s stays at %s; the preset ships %s\n", l.Type, locationText(l.Kept), locationText(l.Shipped))
							if follow := followCommand(l); follow != "" {
								fmt.Println("  to follow the preset: " + follow)
							} else {
								fmt.Printf("  to follow the preset, move the files and edit storage.%s by hand\n", l.Type)
							}
						}
						if len(result.SingletonsCreated) > 0 {
							fmt.Println("created singletons: " + strings.Join(result.SingletonsCreated, ", "))
						}
						for _, e := range result.Migrated {
							fmt.Println(migrationLine(e))
						}
						for _, c := range result.MigrationConflicts {
							fmt.Println(conflictLine(c))
						}
						printReferences("saved query", result.SavedQueries)
						printReferences("template", result.Templates)
						if wireStep.Result != nil {
							for _, outcome := range wireStep.Result.Outcomes {
								// An untouched file is not news, and `idle` already
								// counts it as nothing.
								if outcome.Action != "unchanged" {
									fmt.Printf("%s %s\n", outcome.Action, filepath.Base(outcome.Path))
								}
							}
						}
						if indexStep.Err == "" {
							fmt.Printf("index.md %s\n", *indexStep.Result)
						}
					}
					for _, e := range result.Reread {
						fmt.Printf("reads differently %s (%s): %s\n", e.ID, e.Path, changeList(e.Changes))
					}
					if len(result.Reread) > 0 {
						fmt.Println("  the files stay as written: quote a value to keep it as text, " +
							"or write the old reading out to get it back")
					}
					if wireStep.Err != "" {
						fmt.Fprintf(os.Stderr, "wire skipped: %s\n", wireStep.Err)
					}
					if indexStep.Err != "" {
						fmt.Fprintf(os.Stderr, "index skipped: %s\n", indexStep.Err)
					}
					if len(result.RemovedTypes) > 0 {
						fmt.Println("removed types (entity files retained): " + strings.Join(result.RemovedTypes, ", "))
					}
					printSchemaChanges(result)
					if len(result.SchemaDrift) > 0 {
						fmt.Printf("\nthe shipped ontology declares types your .khub/ontology.yaml does not: %s\n",
							strings.Join(result.SchemaDrift, ", "))
						fmt.Println("drop --no-schema to take them, or merge by hand")
					}
				})
			})
		})
	cmd.Args = clickArity(0)
	cmd.Long = cmd.Short + "\n\nReplaces .khub/{ontology,policy,storage}.yaml and .khub/templates/*.yaml from " +
		"the preset recorded in .khub/config.yaml, copying an edited file to <name>.bak first; " +
		"keeps each type where this workspace stores it and names the ones the preset stores elsewhere; " +
		"converts an ontology written in khub's own vocabulary to an Ossie ontology; " +
		"migrates legacy entity fields (`draft`, bare `sources` entries, a retired `status`) in place; " +
		"preflights the candidate schema and scaffolds before publishing, then re-wires the agent " +
		"files and regenerates index.md. " +
		"Refuses, with nothing written, when entities hold a type, field or relation the new schema drops, " +
		"or when the current schema cannot be read to tell. " +
		"Refuses outside a workspace: ``khub init`` scaffolds, ``khub upgrade`` refreshes."
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Preview core and tail outcomes without changing the workspace.")
	cmd.Flags().BoolVar(&noSchema, "no-schema", false,
		"Keep this workspace's own schema and templates, converting only the ontology's language; "+
			"report what the shipped ontology has that they do not.")
	cmd.Flags().BoolVar(&noWire, "no-wire", false, "Skip re-wiring CLAUDE.md and AGENTS.md.")
	cmd.Flags().StringArrayVar(&unlock, "unlock", nil,
		"Let the upgrade remove a locked type, or a locked predicate as type.predicate; repeatable.")
	cmd.Flags().StringArrayVar(&acceptLoss, "accept-loss", nil,
		"Let the upgrade leave data unread in its files: a type, or a field or relation as type.name; "+
			errs.UnreadableSchema+" replaces a schema khub cannot read; repeatable.")
	cmd.Flags().StringVar(&format, "format", "text",
		"text confirmation (default); json emits every step's outcome.")
	root.AddCommand(cmd)
}

// displayRoot renders the resolved workspace relative to the working
// directory — "." when upgrade runs at the root, ".." from a subdirectory,
// the -C argument's shape otherwise — never the absolute form. init passes
// the target as given ("." for `init build-lite .`) to the library, wire and
// index tails alike, and every path in its payload comes out relative
// because of it; upgrade has no argument to pass, so this is its stand-in.
func displayRoot(ws string) string {
	rel, err := filepath.Rel(resolvePath("."), ws)
	if err != nil {
		return ws
	}
	return rel
}

// upgradePayload is the JSON contract, in order: the library result, then one
// key per tail — null where the tail was skipped or failed, with a *_error
// beside it on failure.
func upgradePayload(
	result *workspace.UpgradeResult, wired tail[wire.Result], indexed tail[string],
) *omap.Map {
	payload := omap.New()
	payload.Set("path", result.Path)
	payload.Set("preset", result.Preset)
	payload.Set("version_from", result.VersionFrom)
	payload.Set("version_to", result.VersionTo)
	config := make([]any, 0, len(result.Config))
	for _, c := range result.Config {
		record := omap.New()
		record.Set("name", c.Name)
		record.Set("action", c.Action)
		record.Set("backup", nullable(c.Backup))
		// Only a rename names types, so every other record keeps its shape.
		if c.Action == workspace.ActionRenamed {
			record.Set("types", strList(c.Types))
		}
		config = append(config, record)
	}
	payload.Set("config", config)
	carried := make([]any, 0, len(result.Carried))
	for _, c := range result.Carried {
		record := omap.New()
		record.Set("file", c.File)
		record.Set("type", c.Type)
		record.Set("key", c.Key)
		carried = append(carried, record)
	}
	payload.Set("carried", carried)
	dropped := make([]any, 0, len(result.Dropped))
	for _, d := range result.Dropped {
		record := omap.New()
		record.Set("file", d.File)
		record.Set("type", d.Type)
		record.Set("key", d.Key)
		record.Set("reason", d.Reason)
		dropped = append(dropped, record)
	}
	payload.Set("dropped", dropped)
	payload.Set("singletons_created", strList(result.SingletonsCreated))
	payload.Set("schema_drift", strList(result.SchemaDrift))
	wired.set(payload, "wire", func(r *wire.Result) any { return wireOutcomes(r) }, true)
	indexed.set(payload, "index", func(action *string) any { return *action }, true)
	payload.Set("dry_run", result.DryRun)
	payload.Set("removed_types", strList(result.RemovedTypes))
	payload.Set("migrated", migratedRecords(result.Migrated))
	payload.Set("migration_conflicts", conflictRecords(result.MigrationConflicts))
	payload.Set("saved_queries", referenceRecords("name", result.SavedQueries))
	payload.Set("templates", referenceRecords("path", result.Templates))
	reread := make([]any, 0, len(result.Reread))
	for _, e := range result.Reread {
		reread = append(reread, changeRecord(e))
	}
	payload.Set("reread", reread)
	locations := make([]any, 0, len(result.LocationsKept))
	for _, l := range result.LocationsKept {
		record := omap.New()
		record.Set("type", l.Type)
		record.Set("kept", storageRecord(l.Kept))
		record.Set("shipped", storageRecord(l.Shipped))
		record.Set("command", nullable(followCommand(l)))
		locations = append(locations, record)
	}
	payload.Set("locations_kept", locations)
	payload.Set("schema_changes", changeRecords(result.SchemaChanges))
	payload.Set("losses", lossRecords(result.Losses))
	payload.Set("dropped_values", droppedValueRecords(result.DroppedValues))
	return payload
}

// migratedRecords are the entities a migration rewrites, as JSON.
func migratedRecords(migrated []migrate.Entity) []any {
	out := make([]any, 0, len(migrated))
	for _, e := range migrated {
		record := changeRecord(e)
		record.Set("reemitted", e.Reemitted)
		out = append(out, record)
	}
	return out
}

// conflictRecords are the entities and files a migration left as written.
func conflictRecords(conflicts []migrate.Conflict) []any {
	out := make([]any, 0, len(conflicts))
	for _, c := range conflicts {
		record := omap.New()
		record.Set("id", nullable(c.ID))
		record.Set("path", c.Path)
		record.Set("field", nullable(c.Field))
		record.Set("reason", c.Reason)
		out = append(out, record)
	}
	return out
}

// noteUnmatched says which --accept-loss names matched no loss.
func noteUnmatched(verb string, names []string) {
	if len(names) > 0 {
		Note("--accept-loss matches nothing this " + verb + " would lose: " + strings.Join(names, ", "))
	}
}

// lossRecords are the schema elements an upgrade leaves unread, as JSON.
func lossRecords(losses []errs.Loss) []any {
	out := make([]any, 0, len(losses))
	for _, l := range losses {
		record := omap.New()
		record.Set("kind", l.Kind)
		record.Set("type", l.Type)
		record.Set("name", nullable(l.Name))
		record.Set("entities", l.Entities)
		record.Set("unreadable", strList(l.Unreadable))
		out = append(out, record)
	}
	return out
}

// printSchemaChanges names what the upgrade removed from the workspace's
// schema or changed in it, then what it left unread.
func printSchemaChanges(result *workspace.UpgradeResult) {
	if len(result.SchemaChanges) > 0 {
		fmt.Println("removed from your schema, renamed or changed in it:")
	}
	for _, c := range result.SchemaChanges {
		fmt.Println("  " + schemaChangeLine(c))
	}
	for _, l := range result.Losses {
		fmt.Printf("left unread in its files: %s\n", l)
	}
	printDroppedValues(result.DroppedValues)
}

// locationText is a location as the text report prints it, the way `khub
// layout migrate` prints its own.
func locationText(l workspace.Location) string {
	return fmt.Sprintf("%s (%s/%s)", l.Path, l.Layout, l.Format)
}

// followCommand is the call that moves a kept type to the shipped location, as
// a line to paste, or "" where the migration cannot. It is a dry run: the plan
// comes first.
func followCommand(l workspace.KeptLocation) string {
	flags := workspace.MigrateFlags(l.Kept, l.Shipped)
	if flags == nil {
		return ""
	}
	words := append([]string{"khub", "layout", "migrate", l.Type}, flags...)
	for i, w := range words {
		if !strings.HasPrefix(w, "--") {
			words[i] = shellQuote(w)
		}
	}
	return strings.Join(words, " ")
}

// changeRecord is one entity's `id`, `path` and `changes`.
func changeRecord(e migrate.Entity) *omap.Map {
	record := omap.New()
	record.Set("id", e.ID)
	record.Set("path", e.Path)
	record.Set("changes", fieldChanges(e.Changes))
	return record
}

func fieldChanges(changes []migrate.Change) []any {
	out := make([]any, 0, len(changes))
	for _, c := range changes {
		change := omap.New()
		change.Set("op", string(c.Op))
		change.Set("field", c.Field)
		change.Set("from", c.From)
		change.Set("to", c.To)
		out = append(out, change)
	}
	return out
}

// conflictLine is one entity or file the migration left as written.
func conflictLine(c migrate.Conflict) string {
	if c.ID == "" {
		return fmt.Sprintf("not migrated %s: %s", c.Path, c.Reason)
	}
	return fmt.Sprintf("not migrated %s (%s): %s", c.ID, c.Path, c.Reason)
}

// migrationLine is one migrated entity in the text report:
// `migrated note/a (notes/a.md): draft → status, status true → draft`.
func migrationLine(e migrate.Entity) string {
	line := fmt.Sprintf("migrated %s (%s): %s", e.ID, e.Path, changeList(e.Changes))
	if e.Reemitted {
		line += " — comments not kept"
	}
	return line
}

// shown is a value or a name in a report line. One holding a tab is quoted,
// so the tab can be seen.
func shown(v any) string {
	if s, isText := v.(string); isText && strings.Contains(s, "\t") {
		return strconv.Quote(s)
	}
	return fmt.Sprint(v)
}

func commaList(v any) string {
	items := values.Items(v)
	names := make([]string, len(items))
	for i, item := range items {
		names[i] = shown(item)
	}
	return strings.Join(names, ", ")
}

func changeList(changes []migrate.Change) string {
	parts := make([]string, 0, len(changes))
	for _, c := range changes {
		switch c.Op {
		case migrate.OpRenameKey:
			parts = append(parts, fmt.Sprintf("%s → %s", shown(c.From), shown(c.To)))
		case migrate.OpMapValue:
			parts = append(parts, fmt.Sprintf("%s %s → %s", c.Field, shown(c.From), shown(c.To)))
		case migrate.OpDeleteKey:
			parts = append(parts, "dropped "+c.Field)
		case migrate.OpMoveEntries:
			parts = append(parts, fmt.Sprintf("%s → %v", c.Field, c.To))
		case migrate.OpReorderKeys:
			parts = append(parts, fmt.Sprintf("%s keys %s → %s", c.Field, commaList(c.From), commaList(c.To)))
		}
	}
	return strings.Join(parts, ", ")
}
