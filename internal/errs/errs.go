// Package errs ports core/errors.py: the located error taxonomy with
// byte-exact message templates. Factories build code + message together so
// the two can never drift.
package errs

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Located is core.errors.LocatedError: a schema error that names where it
// occurred. Error() is the message alone, exactly like __str__.
//
// Field, Expected and Suggestion are the machine half of the error DTO
// (docs/cli-output-contract.md): the CLI's JSON envelope carries each one only
// when it is set, so an agent can correct a call without parsing the message.
// Field is the schema attribute or relation at fault; Expected the closed set
// of values the call could have used, in the order the factory documents
// (declaration order for enum members and a type's relations, sorted for the
// type, field, preset and id lists); Suggestion the single nearest of those
// (or of the workspace's ids), chosen by Nearest — empty when nothing is close
// enough, or when two candidates are equally close.
type Located struct {
	Code       string
	Message    string
	Type       string
	Relation   string
	Target     string
	Field      string
	Expected   []string
	Suggestion string
	// Losses is set by UpgradeDataLoss and UndeclaredRename alone, and
	// Conflicts by RenameStopped.
	Losses    []Loss
	Conflicts []Conflict
}

// Conflict is one entity or file a migration cannot settle by itself. ID is
// empty for a file whose entities could not be told apart, and Code for a
// conflict that is reported without stopping the run.
type Conflict struct {
	Code, ID, Path, Field, Reason string
}

// Loss is one schema element an upgrade would drop while entities hold it.
// Kind is type, field or relation; Name is empty for a type, and dotted for a
// key inside an object field. Unreadable names what khub could not read in a
// removed type's storage, by workspace-relative path. Added, which
// UndeclaredRename alone sets, holds the names of that kind the type gained.
type Loss struct {
	Kind       string
	Type       string
	Name       string
	Entities   int
	Unreadable []string
	Added      []string
}

// ID is the name --accept-loss takes: `type`, or `type.name`.
func (l Loss) ID() string {
	if l.Name == "" {
		return l.Type
	}
	return l.Type + "." + l.Name
}

// String is the loss as a report prints it.
func (l Loss) String() string {
	noun := "entities"
	if l.Entities == 1 {
		noun = "entity"
	}
	held := fmt.Sprintf("%d %s", l.Entities, noun)
	if len(l.Unreadable) > 0 {
		held += ", and " + UnreadablePaths(l.Unreadable)
	}
	return fmt.Sprintf("%s %s (%s)", l.Kind, visible(l.ID()), held)
}

// visible is s as a message prints it: quoted when it holds a control
// character, because a terminal would act on that.
func visible(s string) string {
	if strings.ContainsFunc(s, unicode.IsControl) {
		return strconv.Quote(s)
	}
	return s
}

// shellPlain matches text that is one word to any shell, with no quoting.
var shellPlain = regexp.MustCompile(`^[A-Za-z0-9_./:-]+$`)

// shellWord is s as one word of a command to paste. An entity's own key can be
// in it, so nothing there may reach the shell as syntax. One with a control
// character takes the $'…' form, where an escape stands for each of its bytes.
func shellWord(s string) string {
	if shellPlain.MatchString(s) {
		return s
	}
	if strings.ContainsFunc(s, unicode.IsControl) {
		var b strings.Builder
		for _, r := range s {
			switch {
			case unicode.IsControl(r):
				for _, c := range []byte(string(r)) {
					fmt.Fprintf(&b, `\x%02x`, c)
				}
			case r == '\'' || r == '\\':
				b.WriteString(`\` + string(r))
			default:
				b.WriteRune(r)
			}
		}
		return "$'" + b.String() + "'"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// UnreadablePaths counts paths and names ten of them at most.
func UnreadablePaths(paths []string) string {
	n, noun := len(paths), "paths"
	if n == 1 {
		noun = "path"
	}
	named := slices.Clone(paths[:min(n, 10)])
	for i, p := range named {
		named[i] = visible(p)
	}
	out := fmt.Sprintf("%d %s khub cannot read: %s", n, noun, strings.Join(named, ", "))
	if n > 10 {
		out += fmt.Sprintf(" and %d more", n-10)
	}
	return out
}

// Error returns the message alone, never the code or the location fields.
func (e *Located) Error() string { return e.Message }

// Usage is the Click usage-error analog: plain text on stderr, exit 2.
type Usage struct{ Message string }

// Error returns the usage message as it is printed to stderr.
func (e *Usage) Error() string { return e.Message }

// New builds a located error from a code and a finished message. The named
// factories below are preferred: they keep code and message together.
func New(code, message string) *Located { return &Located{Code: code, Message: message} }

// --- resolver ----------------------------------------------------------------

// UnknownTarget is `unknown_relation_target`: a relation whose `to` names a
// type the schema does not declare.
func UnknownTarget(type_, relation, target string) *Located {
	return &Located{
		Code:     "unknown_relation_target",
		Message:  fmt.Sprintf("Type '%s' relation '%s' targets unknown type '%s'", type_, relation, target),
		Type:     type_,
		Relation: relation,
		Target:   target,
	}
}

// RawLinkMLSmuggled is `raw_linkml_smuggled`: a construct outside khub's own
// schema vocabulary, refused rather than passed through.
func RawLinkMLSmuggled(type_, construct, location string) *Located {
	where := ""
	if location != "" {
		where = " at " + location
	}
	return &Located{
		Code:    "raw_linkml_smuggled",
		Message: fmt.Sprintf("Unknown construct '%s' (not khub vocabulary)%s", construct, where),
		Type:    type_,
		Target:  construct,
	}
}

// UnknownOssieConstruct is `raw_linkml_smuggled` for an Ossie document. It
// names a key the specification version khub reads does not define there.
func UnknownOssieConstruct(type_, construct, version, location string) *Located {
	return &Located{
		Code:    "raw_linkml_smuggled",
		Message: fmt.Sprintf("Unknown construct '%s' (not Ossie %s) at %s", construct, version, location),
		Type:    type_,
		Target:  construct,
	}
}

// SchemaVersionUnsupported is `schema_version_unsupported`. An Ossie document
// states a specification version this khub does not read.
//
// got is "" when the document states none.
func SchemaVersionUnsupported(file, got, want string) *Located {
	message := fmt.Sprintf("Schema file %s is Ossie version '%s', and this khub reads %s. "+
		"Use the khub version that reads '%s'", file, got, want, got)
	if got == "" {
		message = fmt.Sprintf("Schema file %s states no Ossie version; add `version: %s`", file, want)
	}
	return &Located{Code: "schema_version_unsupported", Message: message, Target: got}
}

// SchemaNeedsUpgrade is `schema_needs_upgrade`. The workspace ontology is in
// khub's own vocabulary, which khub reads only so `khub upgrade` can convert it.
func SchemaNeedsUpgrade(file string) *Located {
	return &Located{Code: "schema_needs_upgrade", Message: fmt.Sprintf(
		"Schema file %s is in khub's own vocabulary, which this khub reads only to convert it. "+
			"Run `khub upgrade` to convert it to an Ossie ontology "+
			"(`khub upgrade --no-schema` where the workspace declares types of its own)", file)}
}

// DuplicateType is `duplicate_type`: a type declared more than once.
func DuplicateType(type_ string) *Located {
	return &Located{Code: "duplicate_type", Message: fmt.Sprintf("Duplicate type '%s'", type_), Type: type_}
}

// CollectionPathCollision is two collection types resolving to one inventory
// file. Accepting it broke three things at once: each type's `query` claimed
// the other's rows, `check` saw both, and the write lock is keyed per TYPE
// (.khub/generated/locks/<type>.lock) while the file is shared — so two
// writers took different locks and could interleave on the same bytes. That
// last one is why this is rejected at resolve time rather than reported by
// `check`: by the time a report exists the file may already be torn.
func CollectionPathCollision(relpath string, types []string) *Located {
	return &Located{
		Code: "collection_path_collision",
		Message: fmt.Sprintf(
			"Collection types %s all store at '%s'. Give each collection type its own "+
				"path: rows are claimed by every type pointing at the file, and the write "+
				"lock is keyed per type, so concurrent writes are not serialized.",
			strings.Join(quoteAll(types), ", "), relpath),
		Type: types[0],
	}
}

func quoteAll(ss []string) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = "'" + s + "'"
	}
	return out
}

// FacetMisplaced is `invalid_schema`: an attribute declares `fields` (or
// `items`) without the type that reads it, at loc.
func FacetMisplaced(loc, facet, wantType string) *Located {
	return &Located{
		Code: "invalid_schema",
		Message: fmt.Sprintf("Invalid schema at %s.%s: Value error, '%s' applies only to type: %s; "+
			"declare type: %s or drop the key", loc, facet, facet, wantType, wantType),
	}
}

// AttributeIsRelation is `invalid_schema`: one name declared on a type as both
// an attribute and a relation, which a key on disk cannot be at once.
func AttributeIsRelation(type_, name string) *Located {
	return &Located{
		Code: "invalid_schema",
		Message: fmt.Sprintf("Invalid schema at ontology.entities.%s: '%s' is declared as both an attribute "+
			"and a relation; rename one", type_, name),
		Type: type_,
	}
}

// statusFix is the way out of a `status` redeclaration. `--no-schema` keeps
// the workspace's ontology, where the rename lands; a plain upgrade replaces
// it with the preset's.
const statusFix = "Run `khub upgrade --no-schema`, which renames the type's attribute to `state` and moves " +
	"each value there, or rename it in the ontology yourself first to choose the name"

// IsStatusRedeclared reports whether err is the refusal of a type's own
// `status` (StatusVocabulary or StatusShape), which upgrade fixes by renaming.
func IsStatusRedeclared(err error) bool {
	var l *Located
	return errors.As(err, &l) && l.Code == "schema_error" && l.Field == "status" && l.Type != ""
}

// StatusRenameRefused is `schema_error`: upgrade cannot rename a type's own
// `status` to `state` in file without guessing, as when a lens `when` mixes
// lifecycle values with the type's own, or the edit cannot be placed in the
// file's tokens.
func StatusRenameRefused(type_, file string) *Located {
	return &Located{
		Code: "schema_error",
		Message: fmt.Sprintf("Upgrade cannot rename the own status of type '%s' to state in %s without guessing. "+
			"Rename the type's own status attribute in the ontology and everywhere %s names it by hand, then run "+
			"`khub upgrade --no-schema`, which moves each value to the field whose enum holds it", type_, file, file),
		Type: type_,
	}
}

// StatusStateTaken is `schema_error`: upgrade would rename a type's own
// `status` to `state`, and the type already declares `state`.
func StatusStateTaken(type_ string) *Located {
	return &Located{
		Code: "schema_error",
		Message: fmt.Sprintf("Type '%s' redeclares status and already declares state, so upgrade cannot "+
			"rename status to state. Rename the type's own status attribute in the ontology by hand, then run "+
			"`khub upgrade --no-schema`, which moves each value to the field whose enum holds it", type_),
		Type: type_,
	}
}

// StatusVocabulary is `schema_error`: a type redeclares `status` with values
// outside the OKF lifecycle, the only vocabulary `status` takes.
func StatusVocabulary(type_ string, foreign, lifecycle []string) *Located {
	return &Located{
		Code: "schema_error",
		Message: fmt.Sprintf("Type '%s' redeclares status with %s, outside the lifecycle values %s. %s",
			type_, strings.Join(quoteAll(foreign), ", "), strings.Join(lifecycle, ", "), statusFix),
		Type:  type_,
		Field: "status",
	}
}

// StatusShape is `schema_error`: a type redeclares `status` as another type,
// a list or an object, or with a default outside the OKF lifecycle. A type
// may only narrow the enum or make `status` required.
func StatusShape(type_, change string, lifecycle []string) *Located {
	return &Located{
		Code: "schema_error",
		Message: fmt.Sprintf("Type '%s' redeclares status %s, but status holds one of the lifecycle values %s. %s",
			type_, change, strings.Join(lifecycle, ", "), statusFix),
		Type:  type_,
		Field: "status",
	}
}

// --- workspace ---------------------------------------------------------------

// UnknownPreset is `unknown_preset`: `init` named a preset the binary does
// not ship; the message lists the ones it does.
func UnknownPreset(name string, known []string) *Located {
	return &Located{
		Code:       "unknown_preset",
		Message:    fmt.Sprintf("Unknown preset '%s'. Known presets: %s", name, strings.Join(known, ", ")),
		Target:     name,
		Expected:   known,
		Suggestion: Nearest(name, known),
	}
}

// TargetNotEmpty is `target_not_empty`: `init` into a directory that already
// holds files; the message names --force as the way through.
func TargetNotEmpty(path string) *Located {
	path = filepath.ToSlash(path) // printed: khub shows every path with '/'
	return &Located{
		Code: "target_not_empty",
		Message: fmt.Sprintf("Target %s is not empty. Pass --force to scaffold alongside the "+
			"existing files; no file already there is modified", path),
		Target: path,
	}
}

// NoSample is `no_sample`: `init --sample` for a preset that ships no sample
// workspace; the message lists the presets that do.
func NoSample(name string, withSample []string) *Located {
	offer := "No preset ships one"
	if len(withSample) > 0 {
		offer = "Presets with a sample: " + strings.Join(withSample, ", ")
	}
	return &Located{
		Code:    "no_sample",
		Message: fmt.Sprintf("Preset '%s' ships no sample workspace. %s", name, offer),
		Target:  name,
	}
}

// SampleNeedsEmptyTarget is `sample_needs_empty_target`: `init --sample` into
// a directory that holds anything but a `.git`. --force does not lift it: the
// sample plants check findings and is never mixed into existing data.
func SampleNeedsEmptyTarget(path, preset string) *Located {
	path = filepath.ToSlash(path)
	return &Located{
		Code: "sample_needs_empty_target",
		Message: fmt.Sprintf("Target %s is not empty. --sample plants check findings, so it only "+
			"scaffolds into a new or empty directory: khub init %s <new-dir> --sample", path, preset),
		Target: path,
	}
}

// UnknownType is `unknown_type`: a type the resolved schema does not declare.
func UnknownType(name, preset string, known []string) *Located {
	return &Located{
		Code:       "unknown_type",
		Message:    fmt.Sprintf("No type '%s' in the %s schema. Known types: %s", name, preset, strings.Join(known, ", ")),
		Type:       name,
		Expected:   known,
		Suggestion: Nearest(name, known),
	}
}

// NoWorkspace is `no_workspace`: no .khub directory at or above the working
// directory.
func NoWorkspace() *Located {
	return &Located{Code: "no_workspace", Message: "No .khub workspace found. Run khub init <preset>"}
}

// CopyUnreadable is `os_error`: command copies the whole workspace into a
// candidate before changing anything, and one file could not be read.
func CopyUnreadable(command, path string) *Located {
	return &Located{
		Code: "os_error",
		Message: fmt.Sprintf("%s cannot read %s, and it copies the whole workspace before changing anything; "+
			"nothing was written. Make the file readable (or move it out of the workspace) and run %s again", command, path, command),
	}
}

// ConfigMissing is a workspace whose .khub/config.yaml is gone: khub cannot
// read its preset or thresholds, and re-running init recreates only missing
// files.
func ConfigMissing() *Located {
	return &Located{
		Code: "config_missing",
		Message: ".khub/config.yaml is missing, so khub cannot read this workspace's preset or settings. " +
			"Run khub init <preset> . --force here: it recreates only missing files and keeps the schema and entities",
	}
}

// LockedRemoved is `locked_removed`: an upgrade whose new schema drops a type
// or predicate the current schema locks. blocked are the elements still locked
// after --unlock, `type` or `type.predicate`; all is every locked element the
// upgrade removes, so the flags the message spells are the whole run's, not
// only the ones still missing. Expected is all: the --unlock values the run
// takes.
func LockedRemoved(blocked, all []string) *Located {
	flags := make([]string, len(all))
	for i, n := range all {
		flags[i] = "--unlock " + n
	}
	return &Located{
		Code: "locked_removed",
		Message: fmt.Sprintf("Upgrade would remove locked schema elements: %s. The upgrade was not applied; "+
			"rerun it with %s to allow the removal", strings.Join(blocked, ", "), strings.Join(flags, " ")),
		Target:   blocked[0],
		Expected: append([]string(nil), all...),
	}
}

// UpgradeDataLoss is `upgrade_data_loss`: an upgrade whose new schema drops
// types, fields or relations that entities hold. losses is every one of them,
// accepted or not, so the flags the message spells are the whole run's.
// Expected is their names, the --accept-loss values the run takes.
func UpgradeDataLoss(losses []Loss) *Located {
	held := make([]string, len(losses))
	flags := make([]string, len(losses))
	names := make([]string, len(losses))
	for i, l := range losses {
		held[i], names[i] = l.String(), l.ID()
		flags[i] = "--accept-loss " + shellWord(names[i])
	}
	return &Located{
		Code: "upgrade_data_loss",
		Message: fmt.Sprintf("Upgrade would leave data unread, because the new schema does not declare it: %s. "+
			"The upgrade was not applied. Keep this workspace's schema with `khub upgrade --no-schema`, "+
			"or move the data to what the new schema declares and rerun, "+
			"or leave it unread in its files with %s", strings.Join(held, ", "), strings.Join(flags, " ")),
		Target:   names[0],
		Expected: names,
		Losses:   losses,
	}
}

// UndeclaredRename is `undeclared_rename`: a migration that finds names the
// schema dropped since a commit while entities hold them. losses is every one
// of them, accepted or not, each with the names its type gained in Added.
func UndeclaredRename(losses []Loss) *Located {
	held := make([]string, len(losses))
	flags := make([]string, len(losses))
	names := make([]string, len(losses))
	for i, l := range losses {
		held[i], names[i] = l.String(), l.ID()
		if len(l.Added) > 0 {
			held[i] += ", where the type gained " + strings.Join(l.Added, ", ")
		}
		flags[i] = "--accept-loss " + shellWord(names[i])
	}
	return &Located{
		Code: "undeclared_rename",
		Message: fmt.Sprintf("The schema dropped names that entities still hold: %s. Nothing was written. "+
			"If a name was renamed, list it under `renamed_from` on the field or relation that replaced it and rerun. "+
			"Otherwise leave the data unread in its files with %s", strings.Join(held, "; "), strings.Join(flags, " ")),
		Target:   names[0],
		Expected: names,
		Losses:   losses,
	}
}

// maxConflictsShown bounds the conflicts a message spells. Conflicts holds
// every one.
const maxConflictsShown = 10

// MigrationStopped is the refusal of `schema migrate` over data a declared
// rename cannot settle. Its code is the first conflict's.
func MigrationStopped(conflicts []Conflict) *Located {
	return renameStopped("The migration", "Settle each one, then rerun. "+
		"`khub edit <id> <field> <value>` keeps one value and drops the former name", conflicts)
}

// UpgradeStopped is MigrationStopped for `upgrade`. The workspace still has the
// schema before the rename, so its `edit` does not know the new names.
func UpgradeStopped(conflicts []Conflict) *Located {
	return renameStopped("The upgrade", "In each file keep one of the two names, or write a value the new schema allows, then rerun", conflicts)
}

func renameStopped(verb, wayOut string, conflicts []Conflict) *Located {
	shown := make([]string, 0, maxConflictsShown)
	for _, c := range conflicts[:min(len(conflicts), maxConflictsShown)] {
		at := c.ID
		if at == "" {
			at = c.Path
		}
		shown = append(shown, visible(at)+": "+c.Reason)
	}
	text := strings.Join(shown, "; ")
	if more := len(conflicts) - len(shown); more > 0 {
		text += fmt.Sprintf("; and %d more", more)
	}
	return &Located{
		Code: conflicts[0].Code,
		Message: fmt.Sprintf("%s stopped, because a declared rename cannot settle this data by itself: %s. "+
			"Nothing was written. %s", verb, text, wayOut),
		Target:    conflicts[0].ID,
		Field:     conflicts[0].Field,
		Conflicts: conflicts,
	}
}

// UnreadableSchema is the --accept-loss value that lets an upgrade replace a
// schema khub cannot read. It is compared with no type name, since a schema
// that does not load names none.
const UnreadableSchema = "schema:unreadable"

// UpgradeLossUnknown is `upgrade_loss_unknown`: an upgrade that would replace a
// schema khub cannot read, so what it would leave unread is not known. reason
// is why the schema does not load, and interrupted describes an earlier run that
// stopped part way, "" when there is none.
func UpgradeLossUnknown(reason, interrupted string) *Located {
	wayOut := "If a newer khub wrote the schema, install that khub. Otherwise repair the file, "
	if interrupted != "" {
		wayOut = interrupted + ", then rerun. If that run is not the cause, repair the file, "
	}
	return &Located{
		Code: "upgrade_loss_unknown",
		Message: "Upgrade would replace this workspace's schema, and khub cannot read that schema to tell which data " +
			"would become unread: " + reason + ". The upgrade was not applied. " + wayOut +
			"or replace the schema with the preset's anyway with --accept-loss " + UnreadableSchema,
		Expected: []string{UnreadableSchema},
	}
}

// NoGitRepository is `no_git_repository`: a comparison with a commit, in a
// workspace no repository holds.
func NoGitRepository() *Located {
	return New("no_git_repository", "This workspace is not in a git repository, so there is no commit to compare with. "+
		"`khub schema diff` without --against compares with the recorded snapshot")
}

// UnknownRef is `unknown_ref`: a name git resolves to no commit.
func UnknownRef(ref string) *Located {
	return New("unknown_ref", fmt.Sprintf("No commit named %q in this repository. Name a branch, a tag or a commit", ref))
}

// RefNotFetched is `ref_not_fetched`: this clone lacks what the ref names. why
// says what is missing and how to get it.
func RefNotFetched(ref, why string) *Located {
	return New("ref_not_fetched", fmt.Sprintf("Cannot read %q here: %s", ref, why))
}

// NoSchemaAtRef is `no_schema_at_ref`: the commit holds no ontology for this
// workspace.
func NoSchemaAtRef(ref string) *Located {
	return New("no_schema_at_ref", fmt.Sprintf("%q holds no .khub/ontology.yaml at this workspace's place in the repository. "+
		"Name a commit made after `khub init`", ref))
}

// SchemaAtRefUnreadable is `schema_at_ref_unreadable`: the commit holds a
// schema this khub does not resolve. cause is the loader's message, whose advice
// to rename a type's own `status` cannot change a commit.
func SchemaAtRefUnreadable(ref, cause string) *Located {
	cause = strings.Replace(cause, statusFix, "Name a commit made after `khub upgrade` renamed it", 1)
	return New("schema_at_ref_unreadable", fmt.Sprintf("This khub cannot read the schema at %q: %s", ref, cause))
}

// LocationConflict is `location_conflict`: the new schema cannot hold a type
// where the workspace stores it, so upgrading would hide its entities. cause is
// the resolver's message, which names the type and the path.
func LocationConflict(cause string) *Located {
	return New("location_conflict", "Upgrade would lose sight of entities, because the new schema cannot hold them "+
		"where this workspace stores them. "+cause+". The upgrade was not applied; move the type with "+
		"`khub layout migrate`, or by hand when its path is a template, or keep this workspace's schema with `khub upgrade --no-schema`")
}

// Unseen is an entity khub read before a schema change and does not after it,
// though its type is still declared.
type Unseen struct{ Type, ID, Path string }

// UpgradeUnseen is `location_conflict` with the entities named, where the
// schema resolves and does not find them.
func UpgradeUnseen(unseen []Unseen) *Located {
	return namingUnseen(LocationConflict("It does not place "+unseenList(unseen)), unseen)
}

// MigrationUnseen is UpgradeUnseen for `schema migrate`, where the schema that
// moved the place is already in the workspace.
func MigrationUnseen(unseen []Unseen) *Located {
	flags := []string{}
	for _, name := range unseenTypes(unseen) {
		flags = append(flags, "--accept-loss "+shellWord(name))
	}
	return namingUnseen(New("location_conflict", fmt.Sprintf("khub no longer reads entities where their files are, because the path of "+
		"their type changed since the compared schema: %s. Nothing was written. Move each file to where the schema places it, "+
		"or correct the path in .khub/storage.yaml, and rerun. Otherwise leave them unread with %s",
		unseenList(unseen), strings.Join(flags, " "))), unseen)
}

func namingUnseen(e *Located, unseen []Unseen) *Located {
	e.Target, e.Expected = unseen[0].ID, unseenTypes(unseen)
	return e
}

func unseenTypes(unseen []Unseen) []string {
	var out []string
	for _, u := range unseen {
		if !slices.Contains(out, u.Type) {
			out = append(out, u.Type)
		}
	}
	return out
}

func unseenList(unseen []Unseen) string {
	shown := []string{}
	for _, u := range unseen[:min(len(unseen), maxConflictsShown)] {
		shown = append(shown, fmt.Sprintf("%s (%s)", visible(u.ID), visible(u.Path)))
	}
	text := strings.Join(shown, ", ")
	if more := len(unseen) - len(shown); more > 0 {
		text += fmt.Sprintf(", and %d more", more)
	}
	return text
}

// SchemaFirst is refused with the reason its advice does not work yet: part of
// the workspace's schema, "policy" or "schema", does not resolve, and the
// commands it names need one that does.
func SchemaFirst(refused *Located, part, reason string) *Located {
	commands := "`khub upgrade --no-schema` runs"
	if refused.Code == "location_conflict" {
		commands = "`khub layout migrate` and `khub upgrade --no-schema` run"
	}
	e := *refused
	e.Message += fmt.Sprintf(". Repair this workspace's %s first, because %s only once it resolves: %s", part, commands, reason)
	return &e
}

// LocksUnreadable is `locks_unreadable`: the current schema does not parse
// and the file that failed mentions a lock, so upgrade cannot tell what the
// new schema would remove. Replacing the file would drop exactly what the
// lock protects, so the call is refused until the file parses. cause is the
// parse error, which already names the file.
func LocksUnreadable(path, cause string) *Located {
	path = filepath.ToSlash(path) // printed: khub shows every path with '/'
	return &Located{
		Code: "locks_unreadable",
		Message: fmt.Sprintf("Cannot read the schema locks in %s, so the upgrade was not applied; "+
			"fix the file so upgrade can tell which locked elements it would remove. %s", path, cause),
		Target: path,
	}
}

// NoPreset is the upgrade guard: a workspace whose config.yaml records no
// preset has nothing to refresh from. Without it an upgrade would have to
// guess which shipped preset to lay over the workspace's own schema.
func NoPreset(path string) *Located {
	path = filepath.ToSlash(path) // printed: khub shows every path with '/'
	return &Located{
		Code: "no_preset",
		Message: fmt.Sprintf("Workspace %s records no preset in .khub/config.yaml; "+
			"run khub init <preset> first", path),
		Target: path,
	}
}

// wireTargets is the closed set `wire --target` accepts, in the message's order.
var wireTargets = []string{"claude", "agents", "both"}

// BadTarget is `bad_target`: a `wire --target` other than claude, agents or
// both.
func BadTarget(value string) *Located {
	return &Located{
		Code:       "bad_target",
		Message:    fmt.Sprintf("Unknown --target '%s'. Choose claude, agents, or both", value),
		Target:     value,
		Expected:   wireTargets,
		Suggestion: Nearest(value, wireTargets),
	}
}

// --- authoring ---------------------------------------------------------------

// ReferentialIntegrity is `referential_integrity`: a relation names a target
// entity that does not exist. noun defaults to "relation". The caller, which
// holds the index, sets the suggestion with Near.
func ReferentialIntegrity(targetType, target, predicate, noun string) *Located {
	if noun == "" {
		noun = "relation"
	}
	return &Located{
		Code:     "referential_integrity",
		Message:  fmt.Sprintf("No %s '%s' to satisfy %s '%s'", targetType, target, noun, predicate),
		Type:     targetType,
		Relation: predicate,
		Target:   target,
		Field:    predicate,
	}
}

// InvalidSlug is `invalid_slug`: the slug source leaves nothing to mint from
// once slugified.
func InvalidSlug(source string) *Located {
	return &Located{
		Code:    "invalid_slug",
		Message: fmt.Sprintf("Cannot mint a slug from '%s'", source),
		Target:  source,
	}
}

// NoSlugSource is a type with neither `name` nor `title` set and no --id: there
// is nothing to mint from. The type-name fallback went with the ordinal —
// without one it would mint a single id per type.
func NoSlugSource(type_ string, naming Naming) *Located {
	advice := "pass --name or --title, or name it with --id <slug>"
	if naming == Extracted {
		advice = "give the entry a name or a title"
	}
	return &Located{
		Code:    "no_slug_source",
		Message: fmt.Sprintf("Type '%s' has no name or title to mint an id from; %s", type_, advice),
		Type:    type_,
	}
}

// IDPrefixUndecided is a by-value id_prefix whose deciding attribute is unset
// at mint. Capture is never blocked, but an id has to come from something, and
// the bare `NNN-slug` that used to stand in for the missing prefix is gone.
func IDPrefixUndecided(type_, by string, members []string, naming Naming) *Located {
	values := strings.Join(members, "|")
	message := fmt.Sprintf("Type '%s' needs --%s <%s> to mint an id; "+
		"pass it, or name the entity with --id <slug>", type_, by, values)
	if naming == Extracted {
		message = fmt.Sprintf("Type '%s' needs the field '%s' (%s) to mint an id", type_, by, values)
	}
	return &Located{
		Code:     "id_prefix_undecided",
		Message:  message,
		Type:     type_,
		Relation: by,
		Field:    by,
		Expected: members,
	}
}

// StrictUnknownField is `strict_unknown_field`: a field the type does not
// declare, refused because --strict was passed. declared is the type's
// fields, attributes then relations, each in declaration order.
func StrictUnknownField(field string, declared []string) *Located {
	return &Located{
		Code:       "strict_unknown_field",
		Message:    fmt.Sprintf("Unknown field '%s' rejected under --strict", field),
		Target:     field,
		Field:      field,
		Expected:   declared,
		Suggestion: Nearest(field, declared),
	}
}

// FieldRenamed is `field_renamed`: a write that names a field or relation by a
// name the schema declares as former. Accepted as an undeclared key, it would
// bring the old name back.
func FieldRenamed(old, current, type_ string) *Located {
	return &Located{
		Code:       "field_renamed",
		Message:    fmt.Sprintf("'%s' is now '%s' on type '%s'", old, current, type_),
		Type:       type_,
		Target:     old,
		Field:      old,
		Suggestion: current,
	}
}

// ValueRenamed is EnumViolation for a value the schema declares as former.
func ValueRenamed(value, current, field string, allowed []string) *Located {
	e := EnumViolation(value, field, allowed)
	e.Message += fmt.Sprintf("; it is now '%s'", current)
	e.Suggestion = current
	return e
}

// EnumViolation is `enum_violation`: a value outside the attribute's enum.
func EnumViolation(value, field string, allowed []string) *Located {
	return &Located{
		Code:       "enum_violation",
		Message:    fmt.Sprintf("'%s' is not a valid %s (%s)", value, field, strings.Join(allowed, ", ")),
		Relation:   field,
		Target:     value,
		Field:      field,
		Expected:   allowed,
		Suggestion: Nearest(value, allowed),
	}
}

// PatternViolation is `pattern_violation`: a value the attribute's pattern
// does not match.
func PatternViolation(value, field, pattern string) *Located {
	return &Located{
		Code:     "pattern_violation",
		Message:  fmt.Sprintf("'%s' does not match the pattern for %s (%s)", value, field, pattern),
		Relation: field,
		Target:   value,
		Field:    field,
	}
}

// NumberViolation is `number_violation`: a value that does not parse as a
// number.
func NumberViolation(value, field string) *Located {
	return &Located{
		Code:     "number_violation",
		Message:  fmt.Sprintf("'%s' is not a valid number for %s", value, field),
		Relation: field,
		Target:   value,
		Field:    field,
	}
}

// ValueShape is `value_shape`: a command-line value for a field whose value is
// an object (a mapping) or a list of them. One string cannot spell a mapping,
// and storing it would replace the object with text.
func ValueShape(value, field string, list bool) *Located {
	shape := "an object"
	if list {
		shape = "a list of objects"
	}
	return &Located{
		Code: "value_shape",
		Message: fmt.Sprintf("Field '%s' holds %s, which a command-line value cannot express; "+
			"write it in the entity file", field, shape),
		Relation: field,
		Target:   value,
		Field:    field,
	}
}

// DraftRetired is `draft_retired`: a write naming the `draft` field, which
// `status` replaced as the publish flag.
func DraftRetired() *Located {
	return &Located{
		Code: "draft_retired",
		Message: "The 'draft' field is retired; status carries the publish state. " +
			"Run `khub edit <id> status draft|stable`, or pass --draft to add",
		Target: "draft",
		Field:  "draft",
	}
}

// ClockPinInvalid is `clock_pin_invalid`: KHUB_PARITY_NOW holds neither form
// the clock reads, so no command runs rather than one that reads the real
// clock while the caller believes it pinned.
func ClockPinInvalid(value string) *Located {
	return &Located{
		Code: "clock_pin_invalid",
		Message: fmt.Sprintf("KHUB_PARITY_NOW '%s' is neither a date (2026-01-15) nor an offset "+
			"datetime (2026-01-15T10:00:00Z); fix or unset it", value),
		Target: value,
	}
}

// FieldShadowsFlag is `flag_shadowed`: the caller passed --<field> to a write
// verb, and the type being written declares a field of that name. The verb
// reads its own flag first, so the value would silently miss the field. Only
// the flag form is ambiguous: `khub edit <id> <field> <value>` sets the field.
// hint says how to do without the flag until the field is renamed.
func FieldShadowsFlag(type_, field, command, hint string) *Located {
	return &Located{
		Code: "flag_shadowed",
		Message: fmt.Sprintf("--%s is ambiguous for type '%s': it is both a `khub %s` flag and the "+
			"type's field '%s'. Rename the field in the schema; until then, leave --%s out (%s) "+
			"and set the field with `khub edit <id> %s <value>`",
			field, type_, command, field, field, hint, field),
		Type:   type_,
		Target: field,
		Field:  field,
	}
}

// CommitRefused is `commit_refused`: `verify --commit` could not make the
// signed commit it promises. khub never commits unsigned; the reason says what
// to fix.
func CommitRefused(reason string) *Located {
	return &Located{Code: "commit_refused", Message: "Refusing to commit: " + reason}
}

// UnknownTier is `filter_error`: a review tier khub does not know, with the
// tiers the option takes.
func UnknownTier(value string, tiers []string) *Located {
	return &Located{
		Code:       "filter_error",
		Message:    fmt.Sprintf("No trust tier '%s'. Tiers: %s", value, strings.Join(tiers, ", ")),
		Target:     value,
		Expected:   tiers,
		Suggestion: Nearest(value, tiers),
	}
}

// NoReviewList is `invalid_schema`: `verify` on a type whose schema does not
// declare `verified` as a list of objects, so it has nowhere to record one.
func NoReviewList(type_ string) *Located {
	return &Located{
		Code:    "invalid_schema",
		Message: fmt.Sprintf("Type '%s' does not declare verified as a list of objects, so it records no review", type_),
		Type:    type_,
	}
}

// NoLensRecord is `invalid_schema`: `review --record` on a collection type.
// Lens verdicts live in an md entity's frontmatter, and a collection type
// reads no lens template.
func NoLensRecord(type_ string) *Located {
	return &Located{
		Code: "invalid_schema",
		Message: fmt.Sprintf("Type '%s' is stored as a collection, so it records no lens verdict: "+
			"verdicts are recorded on md entities, and a collection type reads no lens template", type_),
		Type: type_,
	}
}

// MultipleDocuments is `malformed_entity`: a write would have to re-emit a
// YAML file that holds more than one document. khub reads the first document
// only, and a re-emit would drop the others.
func MultipleDocuments() *Located {
	return New("malformed_entity", "The file holds more than one YAML document; khub reads the first one only, "+
		"and this change would rewrite it without the rest, so nothing was written. Keep one document per file")
}

// IsMultipleDocuments reports whether err is the MultipleDocuments refusal.
func IsMultipleDocuments(err error) bool {
	var l *Located
	return errors.As(err, &l) && l.Code == "malformed_entity" && l.Message == MultipleDocuments().Message
}

// IndexFrontmatterMalformed is `malformed_index`: the root index.md has
// frontmatter reindex cannot read. OKF keeps that frontmatter (bundle metadata,
// §8.1) across a regeneration, so reindex refuses rather than drop it.
func IndexFrontmatterMalformed(reason string) *Located {
	return &Located{
		Code: "malformed_index",
		Message: fmt.Sprintf("The frontmatter of index.md does not parse: %s. Fix it, or delete the block, "+
			"and run `khub reindex` again: reindex keeps that frontmatter, as OKF asks", reason),
		Target: "index.md",
	}
}

// InvalidActor is `invalid_actor`: a reviewer that follows no actor convention,
// so the review would never count toward trust.
func InvalidActor(value string) *Located {
	return &Located{
		Code: "invalid_actor",
		Message: fmt.Sprintf("'%s' names no reviewer trust counts. Use <scheme>:<id>, such as human:<name> or process:<name>, "+
			"with no space in the id, or <producer>[/<version>]", value),
		Target: value,
		Field:  "verified.by",
	}
}

// DateViolation is `date_violation`: a value that is not a valid date or
// datetime (kind) for field.
func DateViolation(value, kind, field string) *Located {
	return &Located{
		Code:     "date_violation",
		Message:  fmt.Sprintf("'%s' is not a valid %s for %s", value, kind, field),
		Relation: field,
		Target:   value,
		Field:    field,
	}
}

// LookupError is `lookup_error`: no entity resolves to the id. The caller,
// which holds the index, sets the nearest id with Near — that is
// what lets an agent retry a misspelt id instead of abandoning the lookup.
func LookupError(id string) *Located {
	return &Located{Code: "lookup_error", Message: fmt.Sprintf("No entity '%s' found", id), Target: id}
}

// Near sets the error's suggestion, or, when several candidates are equally
// near, lists them as expected instead, and returns the error. It serves a
// factory whose candidates only the caller can see (the workspace's ids). The
// message is untouched: it is pinned prose, and these are the machine fields.
func (e *Located) Near(suggestion string, tied []string) *Located {
	e.Suggestion = suggestion
	if len(tied) > 0 {
		e.Expected = tied
	}
	return e
}

// PathOutsideWorkspace is `path_outside_workspace`: `get --path` was handed a
// path that does not lie inside the workspace.
func PathOutsideWorkspace(path, root string) *Located {
	return &Located{
		Code: "path_outside_workspace",
		Message: fmt.Sprintf("Path '%s' is outside workspace %s",
			filepath.ToSlash(path), filepath.ToSlash(root)),
		Target: path,
	}
}

// PathNotEntity is `path_not_entity`: `get --path` was handed a workspace path
// that holds no entity. reason says why: missing, malformed, or no entity
// stored there.
func PathNotEntity(rel, reason string) *Located {
	return &Located{Code: "path_not_entity", Message: fmt.Sprintf("No entity at '%s': %s", rel, reason), Target: rel}
}

// PathIsCollection is `path_is_collection`: `get --path` named a collection
// file, which holds many entities. It names the first ids and the calls that
// read one or list them all.
func PathIsCollection(rel, type_ string, ids []string) *Located {
	const shown = 10
	list := strings.Join(ids, ", ")
	if len(ids) > shown {
		list = fmt.Sprintf("%s and %d more", strings.Join(ids[:shown], ", "), len(ids)-shown)
	}
	noun := "entities"
	if len(ids) == 1 {
		noun = "entity"
	}
	return &Located{
		Code: "path_is_collection",
		Message: fmt.Sprintf("'%s' is a %s collection holding %d %s: %s. "+
			"Get one by id (khub get <id>) or list them (khub query --type %s)",
			rel, type_, len(ids), noun, list, type_),
		Type:   type_,
		Target: rel,
	}
}

// --- query -------------------------------------------------------------------

// UnknownFilterField is `filter_error`: a `query` filter names a field the
// type does not declare. It lists the declared names, so the caller can
// correct the call without a second lookup.
func UnknownFilterField(field, type_ string, declared []string) *Located {
	return &Located{
		Code: "filter_error",
		Message: fmt.Sprintf("No field '%s' on type '%s'. Declared fields: %s",
			field, type_, strings.Join(declared, ", ")),
		Type:       type_,
		Target:     field,
		Field:      field,
		Expected:   declared,
		Suggestion: Nearest(field, declared),
	}
}

// UnknownCountRelation is `filter_error` for `query --count`: the name is not
// a relation or declared inverse of the type, so it has no edges to count. An
// attribute lands here too. The message lists the countable names.
func UnknownCountRelation(name, type_ string, relations []string) *Located {
	return &Located{
		Code: "filter_error",
		Message: fmt.Sprintf("No relation '%s' to count on type '%s'. Relations and inverses: %s",
			name, type_, strings.Join(relations, ", ")),
		Type:       type_,
		Target:     name,
		Field:      name,
		Expected:   relations,
		Suggestion: Nearest(name, relations),
	}
}

// FTSUnavailable is `fts_unavailable`: the SQLite build has no FTS5.
func FTSUnavailable(detail string) *Located {
	return &Located{
		Code:    "fts_unavailable",
		Message: fmt.Sprintf("SQLite FTS5 is unavailable in this build (%s)", detail),
	}
}

// BadSearchQuery is `bad_search_query`: FTS5 rejected the MATCH expression.
func BadSearchQuery(text, detail string) *Located {
	return &Located{
		Code:    "bad_search_query",
		Message: fmt.Sprintf("Invalid search query '%s' (%s). Quote phrases: '\"exact phrase\"'", text, detail),
		Target:  text,
	}
}

// AmbiguousSlug is `ambiguity_error`: a bare slug names entities of more than
// one type.
func AmbiguousSlug(slug string, candidates []string) *Located {
	return &Located{
		Code:     "ambiguity_error",
		Message:  fmt.Sprintf("Slug '%s' is ambiguous: %s. Qualify as type/slug", slug, strings.Join(candidates, ", ")),
		Target:   slug,
		Expected: candidates,
	}
}

// AmbiguousAlias is `ambiguity_error` for an alias two entities claim.
func AmbiguousAlias(alias string, candidates []string) *Located {
	return &Located{
		Code: "ambiguity_error",
		Message: fmt.Sprintf("Alias '%s' is ambiguous: %s. Qualify as type/slug",
			alias, strings.Join(candidates, ", ")),
		Target:   alias,
		Expected: candidates,
	}
}

// IllegalPredicate is `illegal_predicate`: a relation the source type does
// not declare. declared is the type's relations, in declaration order.
func IllegalPredicate(predicate, type_ string, declared []string) *Located {
	return &Located{
		Code:       "illegal_predicate",
		Message:    fmt.Sprintf("Predicate '%s' is not legal for type '%s'", predicate, type_),
		Type:       type_,
		Relation:   predicate,
		Field:      predicate,
		Expected:   declared,
		Suggestion: Nearest(predicate, declared),
	}
}

// CardinalityViolation is `cardinality_violation`: `link` on a single-valued
// relation that already has a target.
func CardinalityViolation(predicate string) *Located {
	return &Located{
		Code: "cardinality_violation",
		Message: fmt.Sprintf("Predicate '%s' is single-valued; "+
			"`khub edit <id> %s <target>` replaces the current value", predicate, predicate),
		Relation: predicate,
		Field:    predicate,
	}
}

// InboundEdgeRefusal is `inbound_edge_refusal`: `remove` on an entity other
// entities still point at, without --force.
func InboundEdgeRefusal(type_, slug string, count int) *Located {
	phrase := "edges resolve"
	if count == 1 {
		phrase = "edge resolves"
	}
	return &Located{
		Code: "inbound_edge_refusal",
		Message: fmt.Sprintf("Refusing to remove %s '%s': %d inbound %s "+
			"to it. Pass --force to override", type_, slug, count, phrase),
		Type:   type_,
		Target: slug,
	}
}

// ConcurrentModification is `concurrent_modification`: a write guarded by the
// revision its caller read met another one. expected holds the current one. The
// command it offers names the id only when every shell reads the id as itself: an
// id is a file's name and can hold anything a shell would run.
func ConcurrentModification(id, given, current string) *Located {
	read := "khub get"
	if shellPlain.MatchString(id) {
		read += " " + id
	}
	return &Located{
		Code: "concurrent_modification",
		Message: fmt.Sprintf("'%s' is at revision '%s', not '%s': it changed after that reading, so nothing was written. "+
			"Read it again with `%s`, then retry with the revision that read returns",
			id, current, given, read),
		Expected: []string{current},
	}
}

// --- serve --------------------------------------------------------------------

// PortInUse is the `khub serve` bind refusal. Naming the corrective flag is
// the point: serve is the one command whose failure an agent cannot diagnose
// from the workspace, because the cause is another process on the machine.
func PortInUse(port int) *Located {
	return &Located{
		Code: "port_in_use",
		Message: fmt.Sprintf("Port %d is already in use. Pass --port <n> to serve "+
			"on another port", port),
	}
}

// PortNotPermitted is the bind refusal for a port this process may not have.
// The cause differs by OS (a privileged port, a range Windows reserves, a port
// another program holds exclusively), so one message names them all.
func PortNotPermitted(port int) *Located {
	return &Located{
		Code: "port_not_permitted",
		Message: fmt.Sprintf("Not permitted to bind port %d; it needs privileges, the system "+
			"reserves it, or another program holds it. Pass --port <n> to serve on another port", port),
	}
}

// ServeNeedsTTY refuses `khub serve` on a non-terminal stdout.
//
// serve blocks until interrupted, so an agent that runs it in a foreground
// call hangs until its own timeout — the failure the no-prompts rule exists to
// prevent. The escape reuses the existing IsTTY precedence rather than adding
// a flag: TTY_COMPATIBLE=1 says "this caller knows the command blocks".
func ServeNeedsTTY() *Located {
	return &Located{
		Code: "serve_needs_tty",
		Message: "khub serve runs until interrupted and is a human command; " +
			"stdout is not a terminal. Set TTY_COMPATIBLE=1 to run it anyway " +
			"(background it, or an agent call will block)",
	}
}

// McpNeedsPipe refuses `khub mcp` with a terminal on stdin. The server reads protocol
// messages from stdin until it ends, so at a prompt it would only hang.
func McpNeedsPipe() *Located {
	return &Located{
		Code: "mcp_needs_pipe",
		Message: "khub mcp speaks JSON-RPC over a pipe and an MCP host starts it; " +
			"stdin is a terminal. Add `khub -C <path> mcp` to the host's configuration",
	}
}

// UnknownArgument is `unknown_argument`: an MCP call named an argument its tool
// does not take. accepted is the tool's arguments in the order it lists them.
func UnknownArgument(tool, name string, accepted []string) *Located {
	name = shown(name)
	message := fmt.Sprintf("%s takes no argument '%s'; it takes %s", tool, name, strings.Join(accepted, ", "))
	if len(accepted) == 0 {
		message = fmt.Sprintf("%s takes no arguments, and got '%s'", tool, name)
	}
	return &Located{
		Code: "unknown_argument", Message: message,
		Target: name, Field: name, Expected: accepted, Suggestion: Nearest(name, accepted),
	}
}

// InvalidArgument is `invalid_argument`: an MCP argument that is missing or has
// a shape no command line can spell. problem completes "Argument 'x' of <tool>".
func InvalidArgument(tool, name, problem string) *Located {
	name, problem = shown(name), shown(problem)
	return &Located{
		Code:    "invalid_argument",
		Message: fmt.Sprintf("Argument '%s' of %s %s", name, tool, problem),
		Target:  name, Field: name,
	}
}

// shown is as much of a caller's text as a refusal repeats.
func shown(text string) string {
	const most = 200
	if r := []rune(text); len(r) > most {
		return string(r[:most]) + "..."
	}
	return text
}

// AnswerTooLarge is `answer_too_large`: an MCP call whose answer passes the
// server's limit. narrows are the arguments that make its answer smaller, and
// widens the ones the call gave that make it larger.
func AnswerTooLarge(tool string, limit int, narrows, widens []string) *Located {
	message := fmt.Sprintf("The answer of %s is larger than %d bytes", tool, limit)
	if len(narrows) > 0 {
		message += "; narrow the call with " + strings.Join(narrows, ", ")
	}
	if len(widens) > 0 {
		message += "; leave out " + strings.Join(widens, ", ")
	}
	return &Located{Code: "answer_too_large", Message: message, Target: tool}
}

// PathFieldMissing is `path_field_missing`: a templated type cannot place a
// new entity until the fields its path names are given. The message names the
// flags that supply them.
func PathFieldMissing(type_, template string, fields []string) *Located {
	flags := make([]string, len(fields))
	for i, f := range fields {
		flags[i] = "--" + f
	}
	return &Located{
		Code: "path_field_missing",
		Message: fmt.Sprintf("'%s' is stored at %s; pass %s to say where this one goes",
			type_, template, strings.Join(flags, " and ")),
		Type: type_,
	}
}

// InvalidPathValue is `invalid_path_value`: a field a templated path names
// holds a value that cannot be one directory name.
func InvalidPathValue(type_, field, value string) *Located {
	return &Located{
		Code: "invalid_path_value",
		Message: fmt.Sprintf("'%s' cannot place %s in a directory: '%s' is not a usable directory name",
			field, type_, value),
		Type:   type_,
		Target: value,
		Field:  field,
	}
}

// PathIgnored is `path_ignored`: the file a new entity would be written to is
// excluded by .khub/ignore, so no scan would ever read it back.
func PathIgnored(type_, path string) *Located {
	return &Located{
		Code: "path_ignored",
		Message: fmt.Sprintf("Refusing to add %s at %s: .khub/ignore excludes that path; "+
			"remove the pattern or store the type elsewhere", type_, path),
		Type:   type_,
		Target: path,
	}
}

// TextTooLarge is `malformed_entity`: a text document past khub's size cap.
// path is empty when the caller holds only the text.
func TextTooLarge(path string, size, limit int) *Located {
	where := "The document"
	if path != "" {
		where = path
	}
	return &Located{
		Code:    "malformed_entity",
		Message: fmt.Sprintf("%s is %d bytes, past khub's %d-byte limit for a text document", where, size, limit),
	}
}

// --- OKF export and import ---------------------------------------------------

// ExportTargetOverlaps is `export_target_overlaps`: the bundle directory is
// the workspace, inside it, or holds it, so a scan would read one as the other.
func ExportTargetOverlaps(target string) *Located {
	target = filepath.ToSlash(target)
	return &Located{
		Code: "export_target_overlaps",
		Message: fmt.Sprintf("Refusing to export into %s: it overlaps the workspace, so one would "+
			"be read as part of the other. Pass a directory outside the workspace that does not hold it", target),
		Target: target,
	}
}

// ExportTargetNotDirectory is `export_target_not_directory`: the target is a
// file.
func ExportTargetNotDirectory(target string) *Located {
	target = filepath.ToSlash(target)
	return &Located{
		Code:    "export_target_not_directory",
		Message: fmt.Sprintf("Refusing to export into %s: it is a file. Pass a directory", target),
		Target:  target,
	}
}

// ExportTargetNotEmpty is `export_target_not_empty`: the target holds files
// and --force was not passed.
func ExportTargetNotEmpty(target string) *Located {
	target = filepath.ToSlash(target)
	return &Located{
		Code: "export_target_not_empty",
		Message: fmt.Sprintf("Target %s is not empty. Pass --force to replace it, which khub does only "+
			"for a bundle it exported before", target),
		Target: target,
	}
}

// ExportTargetNotBundle is `export_target_not_bundle`: --force names a
// non-empty directory that is not a previous export, so replacing it would
// destroy files khub did not write.
func ExportTargetNotBundle(target string) *Located {
	target = filepath.ToSlash(target)
	return &Located{
		Code: "export_target_not_bundle",
		Message: fmt.Sprintf("Refusing to replace %s: it is not a bundle khub exported (no .khub-export "+
			"at its root). Export into an empty or new directory", target),
		Target: target,
	}
}

// ExportTargetUnsafe is `export_target_unsafe`: --force names a previous
// export that now holds something replacing it would delete — a workspace's
// .khub/, a repository's .git/, or a file the export did not write.
func ExportTargetUnsafe(target, path string) *Located {
	target = filepath.ToSlash(target)
	return &Located{
		Code: "export_target_unsafe",
		Message: fmt.Sprintf("Refusing to replace %s: it holds %s, which khub's export did not write "+
			"and replacing the bundle would delete. Move it out, or export into an empty or new directory",
			target, path),
		Target: target,
	}
}

// ExportPathCollision is `export_path_collision`: two entities' concepts, or
// a concept and a reserved OKF name, would share one bundle path.
func ExportPathCollision(id, path, holder string) *Located {
	return &Located{
		Code: "export_path_collision",
		Message: fmt.Sprintf("Cannot export %s: its concept path %s is already %s. "+
			"Rename one of the entities", id, path, holder),
		Target: path,
	}
}

// ImportBundleUnreadable is `import_bundle_unreadable`: the bundle is not a
// directory khub can read.
func ImportBundleUnreadable(bundle, why string) *Located {
	bundle = filepath.ToSlash(bundle)
	return &Located{
		Code:    "import_bundle_unreadable",
		Message: fmt.Sprintf("Bundle %s %s. Pass the directory an OKF bundle lives in", bundle, why),
		Target:  bundle,
	}
}

// ImportBundleOverlaps is `import_bundle_overlaps`: the bundle and the
// workspace overlap, so the workspace would read its own files as concepts.
func ImportBundleOverlaps(bundle string) *Located {
	bundle = filepath.ToSlash(bundle)
	return &Located{
		Code: "import_bundle_overlaps",
		Message: fmt.Sprintf("Refusing to import %s: the bundle and the workspace overlap, so the "+
			"workspace would read its own files as concepts. Import a bundle outside the workspace", bundle),
		Target: bundle,
	}
}

// ImportTypeMapInvalid is `import_type_map_invalid`: the --type-map file is
// unreadable, not a mapping of strings, or names a type the workspace lacks.
func ImportTypeMapInvalid(file, why string) *Located {
	file = filepath.ToSlash(file)
	return &Located{
		Code: "import_type_map_invalid",
		Message: fmt.Sprintf("Type map %s %s. It must be a YAML mapping of OKF type to a declared "+
			"khub type, one string each: `Metric: capability`", file, why),
		Target: file,
	}
}

// QuarantineTaken is `quarantine_taken`: an imported concept already carries
// a key import must write (`okf_verified`, `okf_type`, `okf_unresolved`), so
// what import quarantines there (what) would overwrite it.
func QuarantineTaken(key, what string) *Located {
	return &Located{
		Code: "quarantine_taken",
		Message: fmt.Sprintf("The concept already carries `%s`, so %s cannot be quarantined there "+
			"without overwriting it", key, what),
	}
}

// ImportWriteFailed is `import_write_failed`: a write failed after the plan
// was final, and undoing the run's other writes failed too. left lists the
// files it could not remove or restore. A run that undid everything reports
// the write's own OS error instead.
func ImportWriteFailed(path, cause string, left []string) *Located {
	path = filepath.ToSlash(path)
	return &Located{
		Code: "import_write_failed",
		Message: fmt.Sprintf("Import stopped: writing %s failed (%s), and these files it wrote could not be "+
			"removed or restored, so inspect them before retrying: %s", path, cause, strings.Join(left, ", ")),
		Target: path,
	}
}

// StatusDraftConflict is `status_draft_conflict`: `add --draft` with a
// `--status` that is not draft asks for two publish states at once.
func StatusDraftConflict(status string) *Located {
	return &Located{
		Code: "status_draft_conflict",
		Message: fmt.Sprintf("--draft writes status: draft, but --status says '%s'. "+
			"Pass one of them", status),
	}
}

// Naming is how a new slug was chosen. A refusal's advice depends on it:
// what to pass, or what to rename.
type Naming int

const (
	NamedByID Naming = iota // an explicit --id
	Minted                  // minted from the name or title
	Imported                // an imported concept's file stem
	Extracted               // minted for an entry of an extraction envelope
)

// advice is the corrective step a slug refusal names.
func (n Naming) advice() string {
	switch n {
	case Minted:
		return "pass --id <slug> to name this one differently"
	case Imported:
		return "rename the concept's file in the bundle, or remove the existing entity"
	case Extracted:
		return "give the entry another name or title"
	default:
		return "choose another --id"
	}
}

// SlugTaken is `slug_taken`: another entity of the type holds the slug.
func SlugTaken(slug, type_ string, naming Naming) *Located {
	message := fmt.Sprintf("Slug '%s' is already taken in %s; %s", slug, type_, naming.advice())
	if naming != NamedByID {
		message = fmt.Sprintf("Slug '%s' already exists in %s; %s", slug, type_, naming.advice())
	}
	return &Located{Code: "slug_taken", Message: message, Type: type_, Target: slug}
}

// ReservedSlug is `invalid_slug`: the slug is a Windows device name.
func ReservedSlug(slug, type_ string, naming Naming) *Located {
	return &Located{Code: "invalid_slug", Message: fmt.Sprintf(
		"Slug '%s' in %s is a reserved device name on Windows; %s", slug, type_, naming.advice()),
		Type: type_, Target: slug}
}

// NavigationSlug is `invalid_slug`: the slug's file would be an OKF
// navigation file (index.md, log.md).
func NavigationSlug(slug, type_, name string, naming Naming) *Located {
	return &Located{Code: "invalid_slug", Message: fmt.Sprintf(
		"Slug '%s' in %s is reserved: %s is an OKF navigation file; %s", slug, type_, name, naming.advice()),
		Type: type_, Target: slug}
}

// AliasTaken is `alias_taken`: the slug is another entity's alias.
func AliasTaken(slug, owner string, naming Naming) *Located {
	return &Located{Code: "alias_taken", Message: fmt.Sprintf(
		"'%s' is an alias of %s; %s", slug, owner, naming.advice()), Target: slug}
}

// NameTaken is `name_taken`: the name or title of a new entity already names
// holder, an entity of the same type. It says to edit that entity first, since
// the same name is most often the same thing.
func NameTaken(name, holder string, naming Naming) *Located {
	other := "pass --id <slug>"
	if naming == Extracted {
		other = naming.advice()
	}
	return &Located{Code: "name_taken", Message: fmt.Sprintf(
		"'%s' already names %s; edit that entity, or %s if this is a different one", name, holder, other), Target: holder}
}

// --- did you mean -------------------------------------------------------------

// Nearest is the candidate closest to want, or "" when nothing is close enough
// to be worth saying. A wrong guess is worse than silence, so the budget is
// tight: one edit per three characters typed, never more than two — 'nope' is
// two edits from 'type' and must not be pointed at it. Swapping two adjacent
// characters counts as one edit (typoDistance), so 'knid' reaches 'kind'.
// Under three characters only a difference of case is suggested. The
// comparison folds case, so a wrong case alone always
// qualifies, and an exact match is never suggested back. Two different
// candidates equally near is a tie, and a tie is silence too: picking one by
// list order would be a guess.
//
// This is the DTO's budget. The usage errors' "Did you mean" (internal/cli
// suggest) keeps its own, looser one over the same EditDistance: command and
// option names are a small fixed set, entity values are not. The usage hint
// also keeps plain Levenshtein and an exact-case comparison.
func Nearest(want string, candidates []string) string {
	best := NearestAll(want, candidates)
	if len(best) == 0 {
		return ""
	}
	for _, i := range best[1:] {
		if candidates[i] != candidates[best[0]] {
			return ""
		}
	}
	return candidates[best[0]]
}

// NearestAll is every position in candidates at the least distance from want
// within Nearest's budget, in candidate order, or nil. It serves a caller that
// matches on one spelling and suggests another (a bare slug matched, the
// qualified id suggested), and that judges ties itself: two entities sharing a
// slug have the same spelling but are different answers.
func NearestAll(want string, candidates []string) []int {
	limit := min(2, len([]rune(want))/3)
	folded := strings.ToLower(want)
	var best []int
	bestDist := 0
	for i, c := range candidates {
		if c == want {
			continue
		}
		d := typoDistance(folded, strings.ToLower(c), limit)
		switch {
		case d > limit:
		case best == nil || d < bestDist:
			best, bestDist = []int{i}, d
		case d == bestDist:
			best = append(best, i)
		}
	}
	return best
}

// EditDistance is plain Levenshtein over runes, two rows.
func EditDistance(a, b string) int {
	ar, br := []rune(a), []rune(b)
	prev := make([]int, len(br)+1)
	cur := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(min(cur[j-1]+1, prev[j]+1), prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(br)]
}

// typoDistance is the optimal string alignment distance (Levenshtein, with a swap
// of two neighbours as one edit) up to limit, and limit+1 for anything past it. It
// fills only the cells within limit of the diagonal, so its cost grows with the
// length of the names and not with its square.
func typoDistance(a, b string, limit int) int {
	far := limit + 1
	if gap := utf8.RuneCountInString(a) - utf8.RuneCountInString(b); gap > limit || -gap > limit {
		return far
	}
	ar, br := []rune(a), []rune(b)
	before, prev, cur := make([]int, len(br)+1), make([]int, len(br)+1), make([]int, len(br)+1)
	for j := range prev {
		prev[j] = min(j, far)
	}
	for i := 1; i <= len(ar); i++ {
		lo, hi := max(1, i-limit), min(len(br), i+limit)
		cur[lo-1] = far
		if lo == 1 {
			cur[0] = min(i, far)
		}
		for j := lo; j <= hi; j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost, far)
			if i > 1 && j > 1 && ar[i-1] == br[j-2] && ar[i-2] == br[j-1] {
				cur[j] = min(cur[j], before[j-2]+1)
			}
		}
		if hi < len(br) {
			cur[hi+1] = far // the next row reads one cell further
		}
		before, prev, cur = prev, cur, before
	}
	return prev[len(br)]
}

// --- lens review (`khub review --record`) ---------------------------------------

// InvalidReply is `invalid_reply`: a `review --record` reply that is not the
// documented shape, {"verdicts": [{id, lens, rev, q, verdict, note?}]}. reason
// says what is wrong and where.
func InvalidReply(reason string) *Located {
	return &Located{
		Code: "invalid_reply",
		Message: "The reply is not {\"verdicts\": [{\"id\", \"lens\", \"rev\", \"q\", \"verdict\", \"note\"}]}: " +
			reason + "; nothing was recorded",
	}
}

// InvalidVerdict is `invalid_verdict`: a verdict that is neither pass nor fail.
func InvalidVerdict(i int, value string) *Located {
	return &Located{
		Code:     "invalid_verdict",
		Message:  fmt.Sprintf("In verdicts[%d], the verdict is '%s'; use pass or fail. Nothing was recorded", i, value),
		Field:    "verdict",
		Target:   value,
		Expected: []string{"pass", "fail"},
	}
}

// NoteRequired is `note_required`: a fail verdict with no note, which would
// tell the author nothing about what to change.
func NoteRequired(i int, id, lens string) *Located {
	return &Located{
		Code: "note_required",
		Message: fmt.Sprintf("In verdicts[%d], the fail of lens '%s' on %s has no note; a fail must say what to change. "+
			"Nothing was recorded", i, lens, id),
		Field:  "note",
		Target: id,
	}
}

// LensNotApplicable is `lens_not_applicable`: a verdict for a lens the entity's
// template does not declare, or whose `when` does not hold for it now.
// applicable lists the codes that do apply, in template order.
func LensNotApplicable(i int, lens, id string, applicable []string) *Located {
	which := "none"
	if len(applicable) > 0 {
		which = strings.Join(applicable, ", ")
	}
	return &Located{
		Code: "lens_not_applicable",
		Message: fmt.Sprintf("In verdicts[%d], lens '%s' does not apply to %s (applicable: %s); "+
			"run khub review for the current lenses. Nothing was recorded", i, lens, id, which),
		Field:    "lens",
		Target:   lens,
		Expected: applicable,
	}
}

// StaleReply is `stale_reply` on `rev`: the reviewer saw a revision of the
// content that is no longer current, so the verdict would answer a body that
// has changed.
func StaleReply(i int, id, saw, now string) *Located {
	return &Located{
		Code: "stale_reply",
		Message: fmt.Sprintf("In verdicts[%d], %s was read at rev %s, and its content is now rev %s; "+
			"run khub review again and answer the current body. Nothing was recorded", i, id, saw, now),
		Field:  "rev",
		Target: id,
	}
}

// StaleQuestion is `stale_reply` on `q`: the lens question changed after the
// reviewer read it, so the verdict would answer a question nobody asked.
func StaleQuestion(i int, id, lens, saw, now string) *Located {
	return &Located{
		Code: "stale_reply",
		Message: fmt.Sprintf("In verdicts[%d], lens '%s' on %s answers question %s, and the question is now %s; "+
			"run khub review again and answer the current question. Nothing was recorded", i, lens, id, saw, now),
		Field:  "q",
		Target: id,
	}
}

// DuplicateVerdict is `duplicate_verdict`: a reply that answers one lens of
// one entity twice, so which verdict holds would depend on list order.
func DuplicateVerdict(i, first int, id, lens string) *Located {
	return &Located{
		Code: "duplicate_verdict",
		Message: fmt.Sprintf("In verdicts[%d], lens '%s' on %s is answered again (first in verdicts[%d]); "+
			"send one verdict per lens. Nothing was recorded", i, lens, id, first),
		Field:  "lens",
		Target: id,
	}
}

// InVerdict places a refusal of a verdict's id (`lookup_error`, an ambiguous
// slug or alias) at its position in the reply. The code and fields are kept.
func InVerdict(i int, l *Located) *Located {
	out := *l
	out.Message = fmt.Sprintf("In verdicts[%d]: %s. Nothing was recorded", i, l.Message)
	return &out
}

// ReviewWriteFailed is `review_write_failed`: a write of `review --record`
// failed, and restoring the files the batch already wrote failed too. left
// lists the files still holding the new verdicts. A batch that restored
// everything reports the write's own OS error instead.
func ReviewWriteFailed(path, cause string, left []string) *Located {
	path = filepath.ToSlash(path)
	return &Located{
		Code: "review_write_failed",
		Message: fmt.Sprintf("Recording stopped: writing %s failed (%s), and these files could not be restored, "+
			"so inspect them before retrying: %s", path, cause, strings.Join(left, ", ")),
		Target: path,
	}
}

// Interrupted is a run a signal stopped after it had put everything back. Exit
// is the code a shell gives a process that signal ends. Unwrap keeps the
// envelope reachable for a caller that knows Located alone.
type Interrupted struct {
	Located *Located
	Exit    int
}

func (e *Interrupted) Error() string { return e.Located.Error() }

func (e *Interrupted) Unwrap() error { return e.Located }
