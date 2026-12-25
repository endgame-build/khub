// schema_migrate.go is `khub schema migrate`: a thin adapter over
// internal/rename, with zero per-type knowledge.

package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/gitlog"
	"github.com/endgame-build/khub/internal/migrate"
	"github.com/endgame-build/khub/internal/omap"
	"github.com/endgame-build/khub/internal/reindex"
	"github.com/endgame-build/khub/internal/rename"
	"github.com/endgame-build/khub/internal/workspace"
)

// defaultRef is the commit a migration compares with when none is named. It
// covers a schema edit that is not committed yet.
const defaultRef = "HEAD"

func registerSchemaMigrate(schemaCmd *cobra.Command) {
	var execute bool
	var against, format string
	var acceptLoss []string
	cmd := newCmd("migrate", "Move entities to the names the schema declares with renamed_from and renamed_values.", "",
		func(cmd *cobra.Command, args []string) error {
			return Guard(format, func() error {
				return schemaMigrate(against, cmd.Flags().Changed("against"), rename.Options{Execute: execute, AcceptLoss: acceptLoss}, format)
			})
		})
	cmd.Args = clickArity(0)
	cmd.Long = cmd.Short + "\n\nA dry run by default: the plan is printed and nothing is written. " +
		"--execute writes everything or nothing under the workspace lock, journaled like ``khub upgrade``. " +
		"It rewrites entities, the filters of saved queries that state their type, and the lens conditions of templates. " +
		"Refuses when entities hold a name the schema dropped since the compared commit with no rename declared, " +
		"hold two values for one field, or hold a value the schema stopped allowing in a field with a declared rename."
	cmd.Flags().BoolVar(&execute, "execute", false, "Perform the migration (default: dry run).")
	cmd.Flags().StringVar(&against, "against", "", "Find dropped names by comparing with the schema at this commit, branch or tag (default: HEAD).")
	cmd.Flags().StringArrayVar(&acceptLoss, "accept-loss", nil,
		"Leave a dropped name unread in its files: a type, or a field or relation as type.name; repeatable.")
	cmd.Flags().StringVar(&format, "format", "text", "text (default) or json (emits the plan and what ran).")
	schemaCmd.AddCommand(cmd)
}

func schemaMigrate(ref string, stated bool, opt rename.Options, format string) error {
	root, err := resolveRoot()
	if err != nil {
		return err
	}
	if !stated {
		ref = defaultRef
	}
	// Without a commit to compare with, the declared renames still apply, so
	// only a commit the caller names has to be there.
	old, commit, err := gitlog.SchemaAt(root, ref)
	var refused *errs.Located
	notCompared := ""
	switch {
	case err == nil:
		opt.Old = old
	case !stated && errors.As(err, &refused):
		notCompared = refused.Message
	default:
		return err
	}
	plan, err := rename.Migrate(root, opt)
	if errors.As(err, &refused) && refused.Code == "undeclared_rename" {
		noteUnmatched("migration", workspace.UnmatchedLosses(opt.AcceptLoss, refused.Losses))
	}
	if err != nil {
		return err
	}
	if notCompared != "" {
		Note("names the schema dropped were not checked: " + notCompared)
	}
	noteUnmatched("migration", plan.Unmatched)
	if len(plan.Unread) > 0 {
		Note("khub cannot read these files, so they were not migrated: " + strings.Join(plan.Unread, ", "))
	}
	if len(plan.Undeclared) > 0 {
		Note("entities hold keys the schema does not declare. If an earlier commit renamed one, " +
			"`khub schema migrate --against <ref>` compares with the schema before it")
	}
	if len(plan.Dropped) > 0 {
		Note("entities hold values the schema no longer allows. If one has a new name, " +
			"declare it in renamed_values and run `khub schema migrate` again")
	}
	noteUnjudged(plan.Unjudged)
	if plan.Executed && !plan.Idle() {
		noteStaleIndex(root)
	}
	return Emit(migratePayload(plan, ref, commit), format, func() { printPlan(plan) })
}

// noteStaleIndex says that index.md lags the migrated graph, since it names
// relations. The run leaves the file alone, because a hand edit in it that is
// not committed would be lost.
func noteStaleIndex(root string) {
	if index, err := reindex.Check(root); err == nil && index.Stale && !index.Missing {
		Note("index.md lags the graph: run `khub reindex` to regenerate it")
	}
}

func migratePayload(plan *rename.Plan, ref, commit string) *omap.Map {
	payload := omap.New()
	var against any
	if commit != "" {
		rec := omap.New()
		rec.Set("ref", ref)
		rec.Set("commit", commit)
		against = rec
	}
	payload.Set("against", against)
	renames := make([]any, 0, len(plan.Renames))
	for _, r := range plan.Renames {
		rec := omap.New()
		rec.Set("kind", r.Kind)
		rec.Set("type", r.Type)
		rec.Set("from", r.From)
		rec.Set("to", r.To)
		rec.Set("entities", r.Entities)
		renames = append(renames, rec)
	}
	payload.Set("renames", renames)
	values := make([]any, 0, len(plan.Values))
	for _, v := range plan.Values {
		rec := omap.New()
		rec.Set("type", v.Type)
		rec.Set("field", v.Field)
		rec.Set("from", v.From)
		rec.Set("to", v.To)
		rec.Set("entities", v.Entities)
		values = append(values, rec)
	}
	payload.Set("values", values)
	payload.Set("migrated", migratedRecords(plan.Migrated))
	payload.Set("reviews_lapsed", strList(plan.Lapsed))
	payload.Set("saved_queries", referenceRecords("name", plan.Queries))
	payload.Set("templates", referenceRecords("path", plan.Templates))
	payload.Set("losses", lossRecords(plan.Losses))
	payload.Set("undeclared_keys", undeclaredKeyRecords(plan.Undeclared))
	payload.Set("dropped_values", droppedValueRecords(plan.Dropped))
	payload.Set("unreadable", strList(plan.Unread))
	payload.Set("dry_run", !plan.Executed)
	return payload
}

// referenceRecords are the saved queries or templates that use a former name.
func referenceRecords(key string, refs []migrate.Reference) []any {
	out := make([]any, 0, len(refs))
	for _, r := range refs {
		rec := omap.New()
		rec.Set(key, r.Name)
		rec.Set("type", nullable(r.Type))
		rec.Set("rewritten", r.Rewritten)
		rec.Set("changes", fieldChanges(r.Changes))
		out = append(out, rec)
	}
	return out
}

func printPlan(plan *rename.Plan) {
	for _, r := range plan.Renames {
		fmt.Printf("%s %s.%s → %s: %s\n", r.Kind, r.Type, r.From, r.To, entityCount(r.Entities))
	}
	for _, v := range plan.Values {
		fmt.Printf("value %s.%s %s → %s: %s\n", v.Type, v.Field, v.From, v.To, entityCount(v.Entities))
	}
	for _, e := range plan.Migrated {
		fmt.Println(migrationLine(e))
	}
	printReferences("saved query", plan.Queries)
	printReferences("template", plan.Templates)
	if len(plan.Lapsed) > 0 {
		fmt.Printf("reviews that lapse with the new names (%d): %s\n", len(plan.Lapsed), strings.Join(plan.Lapsed, ", "))
	}
	for _, l := range plan.Losses {
		fmt.Printf("left unread in its files: %s\n", l)
	}
	for _, k := range plan.Undeclared {
		fmt.Println(k.Line())
	}
	printDroppedValues(plan.Dropped)
	switch {
	case plan.Idle() && len(plan.Undeclared)+len(plan.Dropped)+plan.Unjudged.Entities+len(plan.Queries)+len(plan.Templates)+len(plan.Unread) > 0:
		fmt.Println("no declared rename left to apply")
	case plan.Idle():
		fmt.Println("nothing to do")
	case !plan.Executed:
		fmt.Println("dry run — nothing written; pass --execute to migrate")
	default:
		fmt.Printf("Migrated %s\n", entityCount(len(plan.Migrated)))
	}
}

// droppedValueRecords are the values an enum no longer lists, as JSON.
func droppedValueRecords(values []migrate.DroppedValue) []any {
	out := make([]any, 0, len(values))
	for _, d := range values {
		rec := omap.New()
		rec.Set("type", d.Type)
		rec.Set("field", d.Field)
		rec.Set("value", d.Value)
		rec.Set("entities", d.Entities)
		out = append(out, rec)
	}
	return out
}

func printDroppedValues(values []migrate.DroppedValue) {
	for _, d := range values {
		fmt.Printf("dropped value %s.%s '%s': %s\n", d.Type, d.Field, d.Value, entityCount(d.Entities))
	}
}

// noteUnjudged says how many entities hold a value that an earlier rename may
// have dropped.
func noteUnjudged(u migrate.Unjudged) {
	if u.Entities > 0 {
		Note(fmt.Sprintf("the enum of %s does not list the value of %s. The compared schema already had the rename, "+
			"so khub cannot tell whether that rename dropped the value. `khub validate` names the entities, and "+
			"`khub schema migrate --against <ref>` compares with the schema before the rename",
			strings.Join(u.Fields, ", "), entityCount(u.Entities)))
	}
}

func printReferences(noun string, refs []migrate.Reference) {
	for _, r := range refs {
		if r.Rewritten {
			fmt.Printf("%s %s: %s\n", noun, r.Name, changeList(r.Changes))
		} else {
			fmt.Printf("%s %s uses a former name and stays as written; edit it by hand: %s\n", noun, r.Name, changeList(r.Changes))
		}
	}
}

func entityCount(n int) string {
	if n == 1 {
		return "1 entity"
	}
	return fmt.Sprintf("%d entities", n)
}
