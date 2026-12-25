# Changelog

Notable changes to khub. Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/); khub is pre-release.

## [Unreleased]

**An upgrade that used to hide data now stops with exit 2.** Until this release
`khub upgrade` replaced the ontology and reported success even when entities
held a type, a field or a relation the new schema does not declare. Their data
stayed in the files and vanished from every read. Such an upgrade now refuses
and changes nothing. A script that runs `khub upgrade` in a workspace with
hand-added schema elements needs `khub upgrade --no-schema`, or
`--accept-loss <name>` for each element the refusal names. No preset shipped
since 0.27.0 has dropped an element its entities could still hold, so a
workspace on a shipped preset with an unedited ontology upgrades as before.

**A plain `khub upgrade` no longer replaces a schema it cannot read.** It used to
overwrite a broken ontology, or one a newer khub wrote, and exit 0. It now stops
with exit 2. Install the newer khub or repair the file.
`--accept-loss schema:unreadable` replaces the schema as before.

**A field, a relation or an enum value can be renamed without losing its data.**
Declare the rename in the ontology and run `khub schema migrate`. khub 0.39.0
and older refuse a schema that holds the new keys (`raw_linkml_smuggled`), so
everyone who works on a workspace upgrades khub before the first rename is
merged. A plain `khub upgrade` with khub 0.39.0 does not refuse: it replaces
the edited ontology and leaves it in `.khub/ontology.yaml.bak`. A schema
without the keys works with every version as before.

**A CI run with `khub validate --strict` can turn red on data that passed
before.** `--strict` now also rejects undeclared keys inside an object field.
Run `khub check` to list them under `undeclared_keys`. Correct the key, declare
it in the ontology, or start its name with `x-`.

### Added

- **Declared renames.** Under `annotations.khub`, a relationship takes
  `renamed_from: [<old name>, …]` and a value type takes
  `renamed_values: { <old>: <new> }`. An `attribute` declaration and khub's own
  vocabulary take both. A rename that could be read two ways refuses to load
  (`schema_error`), such as a former name the type still declares or one that
  two fields claim. So does a schema whose path template or `default` still has
  a former name or value. `khub schema`, `schema diff` and `schema diff --against`
  show a rename as a rename. See [Renaming](docs/schema.md#renaming).
- **`khub schema migrate` moves entities to the declared names.** It compares the
  schema with a commit (`--against`, `HEAD` by default), previews by default and
  writes with `--execute`. In Markdown and YAML only the renamed keys and values
  change, and the plan names an entity that loses comments. A JSON or JSONL file
  is written whole, and a rewritten file gets LF line endings. The filters of a
  saved query that states its type, and the type's body template, follow the new
  names. A query with `count` or `via`, or whose answer a merge of two names would
  change, is listed instead. A changed path that no longer reaches an entity's
  file stops the run and names both (`location_conflict`). The preview lists each entity, the reviews that
  lapse, the undeclared keys entities hold and the values an enum lost with no
  `renamed_values`. It refuses, with nothing written, when the schema lost an
  element with no rename declared (`undeclared_rename`, or `--accept-loss
  <name>`), an entity holds different values under the old and the new name
  (`rename_conflict`), or it holds a value the old enum allowed, the new one does
  not list and no `renamed_values` maps (`value_unmapped`). A second run changes
  nothing. An interrupted run is rolled back, and one that was killed leaves a
  journal that `khub doctor` names. See [Renaming fields, relations and
  values](docs/cli.md#renaming-fields-relations-and-values).
- **`khub upgrade` applies the renames a preset ships**, in the same transaction
  as the schema. `migrated` lists the entities, and the JSON gains
  `saved_queries` and `templates`. An entity that needs a person's choice stops
  the upgrade with `rename_conflict` or `value_unmapped`, and nothing is written.
  A path template the workspace keeps takes the new name of its field, and so do
  an `id_prefix` and `locked_relations` the workspace added. No file moves. A
  template that places files by two fields which became one stops the upgrade
  (`location_conflict`).
- **`khub upgrade` lists the values an enum no longer allows** while entities hold
  them, as `dropped_values` at the end of the JSON and in the text.
- **`khub upgrade` never leaves an entity behind in silence.** It compares the
  entities khub reads before and after, and refuses with `location_conflict` when
  one of a type that stays is gone.
- **A former name that comes back is reported and refused.** After a rename, a
  branch cut before it can add an entity under the old name. `khub validate`
  fails on it and names `khub schema migrate --execute`. `add`, `edit`, `link`
  and `unlink` refuse a former name (`field_renamed`) and suggest the current
  one, and `remove` still refuses while an edge under a former relation name
  points at the entity. `check` leaves such a name out of `undeclared_keys`.
- **`khub upgrade` refuses to leave data unread** (`upgrade_data_loss`, exit 2,
  `--dry-run` included). It names each type, field and relation with the number
  of entities that hold it, in the message and as `losses` in the JSON envelope.
  It does not matter whether the preset dropped the element or the workspace
  added it by hand. What khub cannot read in a removed type's storage counts
  too, and `unreadable` names it. So does a key that an object field stops
  taking because it now declares its keys, and a value of a type's own `status`
  that the new schema has no place for. `--accept-loss <type>` or `--accept-loss <type>.<name>`,
  repeatable, accepts one loss by name, and a name that matches none gets a
  note on stderr. `--unlock` keeps its meaning and accepts no loss. See
  [Data an upgrade would leave unread](docs/cli.md#data-an-upgrade-would-leave-unread).
- **`khub upgrade` refuses to replace a schema it cannot read**
  (`upgrade_loss_unknown`, exit 2, `--dry-run` included), because it cannot tell
  which data would become unread. The message gives the reason the schema does
  not load. A schema where only the policy does not resolve is still compared
  and upgraded.
- **`khub upgrade` names what it removes from the schema**, also when no entity
  used it. The JSON gains `schema_changes` and `losses` at the end, and the text
  lists the changes instead of only the backup.
- **`khub check` lists what the schema does not know**, in two informational
  buckets that never change the exit code. `undeclared_keys` holds keys no field
  or relation declares, also inside an object field that declares its keys, and
  `unknown_types` holds Markdown files and collection rows whose `type` the
  schema does not declare. Keys that start with `x-` are left out, and a row
  lists at most ten names beside its full count.
- **`khub schema diff --against <ref>` compares the schema with the one at a
  commit**, without a snapshot. Each change is rated `safe`, `needs_data` or
  `loses_data` and carries the number of entities behind it, and the paths khub
  cannot read where a removed or moved type kept its entities. See
  [Schema changes since a commit](docs/cli.md#schema-changes-since-a-commit).
- **A write can refuse when the entity changed after it was read.** `edit`,
  `link`, `unlink`, `remove` and `verify` take `--if-revision <token>`. When
  another writer changed the entity in between, the call refuses with
  `concurrent_modification` (exit 2), writes nothing and returns the current
  revision. Without the flag a write behaves as before. See
  [Guarded writes](docs/cli.md#guarded-writes---if-revision).
- **`revision` in JSON output.** `get`, `retrieve`, `query --receipt`,
  `run --receipt` and the MCP tools for those commands return the token.
  `add`, `edit`, `link`, `unlink` and `verify` return the revision they left, so
  the next guarded write needs no read in between.
- **`khub check` lists entities of one type that share a name**, under
  `shared_names` (`{type, name, entities}`). It never fails the gate, `--strict`
  included.

### Changed

- **`khub validate --strict` rejects undeclared keys inside an object field.** It
  read top-level keys only. It now also fails on a key inside an object field
  that declares its keys, at any depth and inside lists, and names it by its
  path (`sources.grade`). These are the keys `khub check` lists under
  `undeclared_keys`. An object field that declares no keys stays open, and an
  `x-` key passes at every depth. Without `--strict` nothing changes.
- **`khub add` refuses a name that another entity already holds.** With the alias
  "Globex Corporation" on `client/globex`, `khub add client --name "Globex
  Corporation"` wrote a second client. It is now refused (`name_taken`, exit 2),
  and the message names `client/globex`. These calls worked before and are
  refused now, all of them without `--id`:
  - a `name` or `title` equal to an alias of another entity of the type, when the
    new slug is not spelled like the alias: the alias holds a space, a dot or an
    accent, or the type's ids carry a prefix;
  - a `name` or `title` equal to the `name` or `title` of an entity whose slug
    differs, because it was added with `--id`, imported or renamed later, or has
    another prefix.

  Case, surrounding and repeated spaces and Unicode composition make no
  difference. For a different thing with the same name, pass `--id <slug>`: the
  entity is written, and a `note:` on stderr names the one that holds the name.
  A type whose ids carry a date (`id_date`) may repeat a title, as before. `edit`
  and `import --okf` refuse nothing new.
- **`khub schema conform` can exit 1 for an envelope that conformed before.** It
  reports what `add` would refuse, so an entry whose name is held, by an entity
  of the workspace or by an earlier entry, is now an error under `id`.
- **`khub edit <id> --if-revision <value>` no longer writes a field.** It wrote
  the value to a field named `if_revision`. It is now the guard, so it refuses
  unless the value is the entity's revision. Set a field of that name with
  `--if_revision <value>` or `khub edit <id> if_revision <value>`.
- **`removed_types` in `khub upgrade`'s JSON is filled when only the policy of
  the old schema does not resolve.** It was empty there.

### Fixed

- **`khub upgrade` refuses a `location_conflict` when only the policy does not
  resolve.** It used to drop the workspace's location and hide the entities
  there.
- **`location_conflict` and `upgrade_data_loss` say to repair the policy first**
  when `policy.yaml` does not resolve, and give its error. The commands they
  suggest cannot run before that.
- **`upgrade_loss_unknown` names an interrupted upgrade.** When an earlier run left
  a journal, the message says so and how to restore the files, as `khub doctor`
  does.
- **An upgrade refusal names a symlink by its place in the workspace.** The
  message held the path of a temporary copy.
- **`khub init` accepts a new git repository.** A directory that holds only
  `.git` counts as empty, so `git init` followed by `khub init firm-ops` no
  longer needs `--force`. `.git` may be a directory, or a file as in a worktree
  or a submodule. A directory that holds anything else is still refused
  (`target_not_empty`).
- **`khub init --preset-source <relative path>` records a path `khub upgrade`
  can read.** With a target other than the working directory, `source` in
  `.khub/config.yaml` was relative to the directory `init` ran in, while
  `upgrade`, `doctor` and `layout migrate` read it from the workspace root. So
  `upgrade` refused with `unknown_preset`, or read another preset directory at
  that path. `init` now records it relative to the workspace root, and the
  `source` in its JSON is that path. A workspace made before keeps the path it
  has: if `khub doctor` reports `unknown_preset`, correct `source` by hand.
- **The plugin's band refreshes after a migration or a snapshot in a subshell.**
  The mod did not count `(khub layout migrate <type> --execute)` or
  `(khub schema snapshot)` as a write.

## [0.39.0] — 2026-12-23

- **`khub mcp` serves a workspace to an agent that has no shell**, such as the
  Claude Desktop chat, through 21 read-only MCP tools.
- **`khub upgrade` keeps every type where the workspace stores it.** Before, a
  new preset version could put a type's shipped location back, and the entities
  stored elsewhere vanished from every read.
- **A very deeply nested `.json` file no longer crashes khub.** It is reported as
  malformed.

Also new, `khub layout migrate` moves a type to another layout, format or path.
`khub init --sample` writes a filled workspace to try `check` on. `khub schema
scaffold` and `khub schema conform` serve an extractor that turns documents into
entities. An existing workspace needs no change for this release.

### Added

- **`khub mcp`, a read-only MCP server over stdin and stdout.** It is for a host
  that has no shell, such as the Claude Desktop chat. 21 read commands are
  tools (`khub_query`, `khub_get`, `khub_check` and 18 more), generated from the
  command tree and the workspace's schema. A call runs khub and returns the
  command's JSON. No tool writes, and the server opens no socket. As many calls
  run at once as the machine has CPUs, at most 8, and an answer over 1 MiB is
  refused. It speaks MCP 2026-07-28 and the `initialize` versions back to
  2024-11-05, without batches. See [MCP server](docs/cli.md#mcp-server).
- Error codes `unknown_argument`, `invalid_argument` and `answer_too_large`, all
  from a tool call to `khub mcp`.
- **Extraction scaffold and conformance.** `khub schema scaffold [--type <t>]`
  emits the resolved schema as the contract an extractor outside khub fills in
  — every type's fields with kind, enum, pattern and required flag, the rule
  for each item of a list, its stored relations with targets, cardinality and
  `path_refs`, the body sections its template expects with their rules, and the
  envelope to return — as JSON, or as a Markdown prompt (the default on a TTY,
  `--format text` on a pipe). `khub schema conform <file|->` scores the
  extractor's envelope against the schema and the live workspace without
  writing: the same field verdicts `validate` gives, the id `add` would mint
  with every refusal it raises before writing (no slug source, a taken or
  reserved slug, an existing singleton, a duplicate inside the envelope),
  relation targets resolved by slug then alias among the workspace and the
  earlier conformant entries, with the unresolved and the ambiguous ones
  reported rather than guessed, the body against the template, and any name or
  value `add` would read differently, such as a field spelled with a `-` or a
  list item holding a comma. The required fields the record would leave empty
  (`gaps`) and the keys the type does not declare (`undeclared`) are listed and
  never fail the gate. `status` and `author` are not the extractor's to fill:
  every ingested entry is added as a draft with `--author` naming the source.
  Exit 1 when an entity does not conform (an undeclared type is that entity's
  error), 2 for an unreadable envelope (`invalid_envelope`). The pipeline is in
  `docs/ingestion.md`; the khub skill routes a
  document-to-entities ask through it. The alignment ladder and the conflict
  policy stay design notes (`docs/ingestion-alignment.md`,
  `docs/ingestion-conflicts.md`).
- **`khub init --sample`.** Writes a built-in preset's sample workspace after
  the scaffold, dated the day it runs, and lists the files as `sample` in the
  JSON payload. `firm-ops` ships one: fourteen entities around Acme, Globex and
  Initech, with five graph findings planted for `check` (one each in
  `incomplete`, `orphans`, `dangling`, `strays` and `cycles`). The target must
  be new or empty (`sample_needs_empty_target`, even with `--force`), and a
  preset without a sample refuses with `no_sample`. `khub init --help` names
  the presets that have one.
- **`khub layout migrate`.** A type's `layout`/`format`/`path` is config in
  `.khub/storage.yaml`, and now a verb moves a live type with it:
  `khub layout migrate repo --layout collection --to-format jsonl` turns a
  directory of md files into one collection file, `--to-format json` changes
  a format, `--layout file` unpacks a collection, `--path` moves a type. A dry
  run by default; `--execute` performs it under the workspace lock, staged and
  journaled like `upgrade`, then regenerates `index.md`. The whole set is
  validated on a copy of the workspace first — the schema must resolve, the
  scan must find the same entities, `validate` must gain no error, `check`
  no finding that fails the gate — and the plan refuses a destination that
  exists, a storage tree holding what is not the type's entities, a singleton,
  a path template as the destination, a leftover journal, and every value that
  would not survive the move (a float json cannot hold, a `slug` field that
  disagrees), named field by field. A folder moves with every file in it (`attachments`) and keeps its
  permissions, and a file with no folder to go to refuses the move and is
  named. A `.DS_Store` or `.gitkeep` with no folder to go to stays where it is.
  A move out of md removes the type's body template (`template_removed`), keeps
  an edited one as `.bak`, and `upgrade` brings the shipped one back once the
  type is md again. A same-format move copies
  bytes, so hand comments survive and git pairs the rename; the plan makes the
  return trip and lists every file it would not reproduce byte for byte
  (`rewritten`), the body links the move breaks (`dead_links`) or points at
  another file (`moved_links`), the comments `storage.yaml` loses
  (`storage_dropped`) and the undated entities whose git date it resets
  (`stale_reset`). Reviews keep counting: a move that would void one
  refuses and names it. A declared date or
  datetime read back from json (`created`, `generated.at`, `verified[].at`)
  is a plain scalar again in md or yaml; a migration stamps nothing and
  leaves `status` as it is. `storage.yaml` keeps
  every other byte: the type's entry is spliced in place, CRLF included.
  Its error codes are `migrate_unchanged`, `migrate_singleton`, `migrate_target`,
  `migrate_target_exists`, `migrate_unclean`, `migrate_lossy`,
  `migrate_invalid`, `migrate_check`, `migrate_journal_present` and
  `migrate_recovery_failed`. `khub layout` lists where every type lands, and is
  one of the 21 tools of `khub mcp`. The migration writes, so it is no tool.
- **`khub upgrade` names every type the preset stores elsewhere.**
  `locations_kept` gives the kept and the shipped location, and the
  `khub layout migrate` command that follows the preset.
- **Interrupting `khub upgrade` or `layout migrate --execute` puts everything
  back.** SIGINT, SIGTERM and SIGHUP restore every file, report `interrupted`
  and exit 130, 143 or 129. `khub doctor` has a `journal` check that names the journal a kill
  or a power loss left, and how to settle it.
- The Claude Code plugin is 0.1.17. Its khub skill covers extraction, its setup
  skill covers `locations_kept` and `location_conflict`, and its band refreshes
  after a `khub layout migrate --execute`.

### Changed

- **`khub upgrade` leaves every type where the workspace stores it.** A type's
  `layout`, `format` and `path` are kept together at any preset version,
  whether they came from a migration, a hand edit or an earlier preset. Before,
  a new preset version put the shipped location back, and entities stored
  elsewhere vanished from every read. `check` named the files left behind only
  when they were Markdown, so for a collection it could pass. A preset can still
  ship a new location; an existing workspace follows it when the user runs the
  command the upgrade prints. A location the new schema cannot hold refuses the
  upgrade (`location_conflict`, exit 2) with nothing written.
- A command prints its JSON as it encodes it, so `khub get` with many mentions of
  one large entity holds that entity in memory once. The bytes are the same.
- An option given a value of the wrong type says `must be an integer` or
  `must be true or false`, where it printed Go's parse error
  (`strconv.ParseInt: parsing "x": invalid syntax`). The exit code and the values
  an option takes are the same.

### Fixed

- A very deeply nested `.json` file no longer crashes the commands that read the
  workspace. khub reads up to 10,000 levels and reports a deeper file as
  malformed.
- `khub serve` shows a block that opens with a lone `</script>`, `</style>` or
  `</pre>` as raw HTML text with its line breaks, as CommonMark reads it. It was
  drawn as a paragraph and could stand as the entity's summary.

## [0.38.1] — 2026-12-22

### Security

- **Upgrade if you run khub on a repository you got from someone else.** In
  khub 0.38.0 and earlier, the git configuration of such a repository could make
  `khub recent`, `stale`, `backfill` and `serve` run a program of its choice.
  These commands ask git for a file's history, and git follows the
  configuration it finds. khub 0.38.1 overrules those settings on every read.
  `khub verify --commit` still runs the repository's hooks, filters and signing
  program, as `git commit` does.

### Migration

An unquoted `no`, `yes`, `on` or `off` in Markdown frontmatter is now text, as
YAML 1.2 has it. khub 0.38.0 read it as true or false. Some numbers, keys and
tabs read differently too. Run `khub upgrade --dry-run` first. It lists every
value that reads differently and changes no file. To keep an old meaning, write
it out (`industry: false`). To keep the text, quote it (`industry: "no"`).
Either takes the value off the list.

- A `bool` attribute needs no change. It takes `yes`, `no`, `on` and `off` as
  before.
- A review of a listed entity can read as superseded, because its revision is
  computed from the values khub reads. A changed type, a kept tab and reordered
  merge keys in a nested mapping each do this. Run `khub verify` on it again.
  `check --require-verified` fails until then.
- An unquoted number that names a relation's target can stop resolving.
  `client: 0089` found `client/0089` and now fails `validate` with `no client
  '89'`. Quote it (`client: "0089"`).
- Two keys of one mapping can now read as one, such as `010` and `10`, and the
  file then does not parse. `upgrade` names both keys under `not migrated`.
  Quote one of them.
- A `number` attribute holding `1:30` passed `validate` as 90 and now fails.
- A script that filters on the old reading, such as `query --industry false`,
  needs the new one.

### Changed

- **Read semantics: an unquoted value in Markdown frontmatter follows YAML 1.2
  rules.** `industry: no` reads as the text `no` instead of `false`, and `query
  --industry no` finds it. `0777` reads as 777 instead of 511, `1:30` as text
  instead of 90, and `08` and `1e5` as numbers instead of text. A frontmatter
  key follows the same rules, so `on:` is no longer the key `true`. YAML
  entities already read this way, and `edit` already did for Markdown. The
  files do not change. See Migration.
- **Two forms read differently in YAML files as well.** `_1` reads as text
  instead of 1, and `.5e3` as 500 instead of text.
- **`khub upgrade` lists every entity that now reads differently.** `upgrade
  --dry-run` and a real run print one line per Markdown entity, YAML entity or
  YAML collection row, with the old and the new reading of each value and key
  that changed. Kept tabs and reordered merge keys are listed too. The JSON
  gains `reread`. The upgrade leaves the values as written.
- A `bool` attribute takes `yes`, `no`, `on` and `off` as before. `query
  --published true` and a lens `when` read `published: yes` as true, quoted or
  not, while `get` shows the word as written.
- `docs/schema.md` states how an unquoted value is read, and that a number, a
  boolean or a date in a `text` attribute stays valid.
- Keys that a YAML merge (`<<`) supplies come after a mapping's own keys in
  Markdown frontmatter, as they already did in YAML files. `upgrade` lists each
  nested mapping this reorders. The order of an entity's top-level keys changes
  only what `get` prints, so it is not listed.
- The README, the design memo and the npm package describe khub as an OKF
  implementation that adds an ontology, a knowledge graph and an integrity gate
  to plain files in git. Apache Ossie is still the format of `ontology.yaml`,
  and the README covers it under Schema. The npm package gains the `okf`,
  `open-knowledge-format` and `ontology` keywords.
- The tagline `khub --help` prints is now "OKF plus an ontology, a knowledge
  graph and an integrity gate, in git." It was "schema-bound context
  management."
- **khub refuses a git repository it finds inside another one's files**, with
  git 2.38 or later, and reads such a workspace as having no git history. A
  linked worktree or a `.git` file is unaffected.

### Fixed

- **A key that ends in `<<` reads as an ordinary key.** khub took the last two
  characters of a plain key such as `note<<` for a YAML merge key. A mapping
  under it was merged into its parent and the key was lost, and any other value
  made the file malformed, so `khub edit <id> --'note<<' x` wrote a file khub
  could not read back.
- **A tab inside an unquoted YAML value or key is kept.** `note: b<tab>c` read
  as `bc`. khub writes such a value in double quotes, so only hand-written
  files were affected. An entity holding one reads differently now, so a review
  of it can read as superseded.
- **`log.showSignature=true` in the user's git config no longer breaks the
  dates `recent`, `stale` and `backfill` read.** With signed commits they failed
  or came back empty.
- **`recent`, `stale` and `backfill` say when git could not read the whole
  history**, in a note on stderr, and leave out what only git can date. A partial
  clone made with `--filter=tree:0` is the usual case, since khub no longer
  fetches what the clone lacks. `git fetch --refetch --no-filter` gets the rest.
- **A `*`, `?` or `[` in a file's name is part of the name when khub reads its
  dates**, so a file no longer takes the date of others it would match.
- **`khub verify --commit` commits the one file it verified** when the file's
  name holds a `*`, `?` or `[`. The name was a pattern, so the signed commit also
  took a new file it matched, such as `acme.md` for `ac[m]e.md`.

## [0.38.0] — 2026-12-06

khub follows [OKF 0.3](https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md),
finalized on 18 November 2026, as producer and consumer. A review counts
toward `trust` only while it is current, any `<scheme>:<id>` is an actor, a
date alone is a timestamp, an unknown `status` is not current, and a type can
no longer give `status` values of its own. `reindex`
keeps the bundle metadata on the root `index.md`, and `export --okf` carries
it, the ontology, and OKF's `superseded_by` from a new base `supersedes` edge.
Lens verdicts move out of `verified` to `x-khub-lenses`, where no OKF reader
counts them as reviews. `khub upgrade` re-stamps the root `index.md` once and
moves recorded lens verdicts; see Migration for the gates that can read
existing content differently. CI checks the bundles `khub export`
writes with the OKF 0.3 reference checker (`validate.py --strict`) and
cross-checks khub's trust against the reference parser.

### Added

- **A base `supersedes` relation on every type, for OKF 0.3's `superseded_by`
  (§5.4).** It is stored on the replacement, `to: any`, many and acyclic, so
  the graph keeps one forward edge and `khub history` walks it with no flag. A
  type may redeclare it, as build-hub's adr does. validate reports a gap while
  a superseded entity is not `status: deprecated`, since OKF reads it as
  current until then; that covers a type's own `supersedes` too, so a
  build-hub adr that replaced one still stable gains a gap.
  `khub export --okf` writes `superseded_by: /<path>.md` on a deprecated
  entity exactly one other supersedes, over any value the entity carries, and
  `khub import` turns a deprecated concept's `superseded_by` into
  `supersedes` on the replacement and drops the key, which khub derives.
  Every type gains the relation in `schema`, so `schema` and `viz` output
  count one more edge.
- **`khub export --okf` carries bundle metadata and the ontology, and keeps
  lens verdicts out of `verified`.** The bundle's root `index.md` keeps the
  frontmatter of the workspace's own `index.md` (`title`, `license`, extension
  keys, comments), `okf_version` stamped, and gains `x-khub-ontology:
  /ontology.yaml`; the workspace's `.khub/ontology.yaml` is copied byte for
  byte to `ontology.yaml` at the bundle root and listed in the JSON's new
  `assets`. Frontmatter there that does not parse refuses as `malformed_index`,
  and an md entity whose frontmatter only the scan reads (a `----` fence, or
  one with trailing spaces) refuses as `malformed_entity` rather than being
  copied unconverted.
  `x-khub-lenses` is copied as written, and a lens verdict a workspace not yet
  upgraded keeps in `verified` moves after the ones there, since another OKF
  0.3 reader would count it as a review (§5.3).
- The plugin (0.1.14) ships the `khub` skill that says any `<scheme>:<id>`
  verifier other than `human:` reads as machine.

### Changed

- **Lens verdicts live in `x-khub-lenses`, not `verified` (OKF 0.3 §5.3).**
  OKF reads every `verified` entry as a review of the whole concept, and
  `reindex` stamps the workspace as an OKF 0.3 bundle, so another reader
  counted each verdict as a review. `khub review --record` now appends to
  `x-khub-lenses`, an undeclared OKF extension key (§4.1), so recording a
  verdict still moves no `rev` and stamps no `generated`, and needs no
  `verified` declared on the type. `review` and `check --require-lenses` read
  verdicts from there only; one left in `verified` counts for nothing, and
  `validate` names it with `run khub upgrade`, which moves it.
  `superseded_verifications` indexes `verified`, which now holds reviews
  only. `validate --strict` accepts every `x-` key, and `serve` no longer
  lists `x-khub-lenses` as an attribute.
- **Only a current review counts toward `trust` (OKF 0.3 §5.3).** A
  `verified` event counts only when its `at` is at or after the entity's
  `generated.at`, as well as matching its `rev` when it records one. An event
  another tool wrote, with no `rev`, no longer holds forever: once the content
  changes after it, it reads as no review. A tier can only go down under this
  rule. `check`'s `superseded_verifications` rows gain `reason` (`rev` or
  `generated`), and `rev` is null for an event that recorded none.
- **Any `<scheme>:<id>` is an actor (OKF 0.3 §7).** `team:fpa` and other
  schemes are accepted by `verify --by` and `review --record --by`, raise no
  validate gap, and count toward the `machine` tier; only `human:` makes it
  `human`.
- **A date alone is an OKF timestamp (OKF 0.3 §5).** `generated.at`,
  `verified[].at`, `stale_after`, a source's `last_modified` and the
  `usage_window` bounds accept `YYYY-MM-DD`, quoted or a YAML date, meaning the
  start of that day in UTC, and validate no longer reports it. khub still
  writes a review as a date-time: `verify --at 2026-01-14` refuses as before.
  `khub upgrade` no longer rewrites a date-only `stale_after`.
- **A `stale_after` that does not parse is never fresh (OKF 0.3 §5.5).** It
  counts as expired in `status`, `stale`, `check --stale` and `serve`; the
  last two name the value (`its stale_after, "soon", does not parse`), and
  name the date of one that has passed. A null or empty one is no date. A
  past date-only `stale_after` now expires too.
- **A `status` outside `draft | stable | deprecated` is not current (OKF 0.3
  §5.4).** It was read as `stable`. It is now kept as written and read as
  unpublished: `draft: true` in rows, outside `check`'s active set, and matched
  as written by `query --status`. validate still reports it.
- **`status` takes the OKF lifecycle values only (OKF 0.3 §5.4).** A type
  that redeclares `status` with a value outside `draft | stable | deprecated`,
  as another type, or with a default outside those values is refused by every
  command, `upgrade --no-schema` included, as a `schema_error` (exit 2). Its
  values used to read as stable. A type may still narrow the enum or make
  `status` required. The error names the fix: `khub upgrade --no-schema`
  renames the type's own attribute to `state` in the ontology, and in the
  storage path templates, by-value id prefix and template lenses that read
  it, editing only those tokens, reports each file as a `renamed` change
  with its original as the `.bak`, and moves each value there. Renaming it
  by hand first picks another name; a type that already declares `state`, or
  a lens that mixes lifecycle values with the type's own, must be renamed by
  hand. A workspace still in
  khub's own vocabulary refuses as `schema_needs_upgrade` first. A lifecycle
  value a narrowed enum lacks never moves to another field, so a
  `status: draft` stays a draft.
- **`status` judges OKF 0.3 conformance (§11.1).** A `.md` file without
  frontmatter or without a `type` is no concept and no longer breaks it, so a
  `README.md` or a `docs/` page leaves `okf_conformant` true. A file breaks it
  when its frontmatter does not parse as a mapping (a scalar, a list, YAML
  that does not parse, a fence never closed), or when it is an `index.md` or
  `log.md` out of shape. The root `index.md` may carry bundle metadata
  (`title`, `description`, `license`, extension keys) beside `okf_version`.
- **Link destinations are percent-encoded URI references (OKF 0.3 §6).** The
  links `reindex`, `export` and `wire` write encode every byte outside the
  RFC 3986 unreserved set and `/` (`my docs/a.md` is `my%20docs/a.md`), where
  a path with a space or a parenthesis was wrapped in `<…>` before.
- **`khub reindex` keeps the root `index.md` frontmatter and stamps OKF 0.3
  (§8.1).** The frontmatter is the bundle's metadata: every key, comment and
  quoting is kept, and `okf_version` is set to `'0.3'` in place (appended when
  absent), where reindex used to rewrite it to `okf_version` alone. Frontmatter
  that does not parse refuses as `malformed_index` (exit 2) under `reindex`
  and `reindex --check`, instead of being dropped; `--dry-run` previews over
  it. `init`, `upgrade` and `export --okf` stamp `0.3` too, so an upgrade
  rewrites the stamp once. A `khub` before 0.38.0 would stamp `0.2` back.
- **The default actor is `khub/<version>` (OKF 0.3 §7).** A write nothing
  else names is stamped `generated.by: khub/0.38.0`, the `<producer>/<version>`
  form OKF gives a tool, where it was a bare `khub`. `--by`, `KHUB_ACTOR` and
  `agent/claude-code` under Claude Code still come first.

### Fixed

- **A string YAML 1.1 reads as another type is written quoted (OKF 0.3 §4).**
  `khub add client --name yes --industry 1:30` wrote `name: yes` and
  `industry: 1:30`, which khub's own scan, and any PyYAML reader, read back as
  `true` and `90`. They are now written `'yes'` and `'1:30'`, and the same holds
  for `no`, `on`, `off` and 1.1 octals like `017`. A plain value already on disk
  keeps its bytes until it is edited.

### Migration

1. Update the binary everywhere a workspace is written or gated, CI
   included. A khub before 0.38.0 stamps `okf_version: '0.2'` back on
   `reindex` and drops the root `index.md` metadata, and its
   `reindex --check` reads a 0.38.0 index as stale.
2. If a type redeclares `status` with values of its own, every command
   refuses the workspace. Run the next step with `--no-schema`: it renames
   that attribute to `state` (or rename it in `.khub/ontology.yaml` first to
   choose the name) and moves each value there. A plain `khub upgrade`
   replaces the ontology with the preset's instead, rename included.
3. Run `khub upgrade --dry-run`, then `khub upgrade` (with `--no-schema`
   after step 2). On a 0.37.0 workspace it rewrites the root `index.md`,
   whose stamp becomes `'0.3'` (`index: updated`), and moves the lens
   verdicts `khub review --record` wrote to `verified` to the end of
   `x-khub-lenses` (`migrated` lists each entity, `verified →
   x-khub-lenses`; a `verified` left empty goes). Apart from those, the
   ontology step 2 renames and the status values it moves, no file
   changes. Until it runs, `review` and `check --require-lenses`
   read those verdicts as missing. An older workspace also takes the
   migrations it always took.
4. Run `khub check`, and the gates your CI runs. Four readings can differ
   from 0.37.0:
   - A `supersedes:` key an entity carried without its type declaring it is
     now the base relation. A value that names no entity is a `validate`
     error and a `dangling` finding, so `check` fails until it is fixed or
     removed; a value that names one becomes an edge.
   - `check --require-verified` can fail where a review no longer counts: one
     another tool wrote, with no `rev`, that predates the last content change;
     one whose `at` is earlier than `generated.at`, such as
     `khub verify --at <past date>`; and every review of an entity whose
     `generated.at` does not parse. Fix `generated.at`, or re-verify the entity.
   - `check --stale` can fail on a `stale_after` that does not parse or on a
     past date alone. Fix or extend the date.
   - An entity whose `status` is outside `draft | stable | deprecated` reads
     as unpublished and leaves `check`'s active set. Set `stable` to publish
     it again.
5. `validate` reports a gap for each entity that `supersedes` one not yet
   `status: deprecated`, build-hub's adr included. Gaps never fail a gate;
   deprecate the replaced entity when the replacement is current.

### Known gaps

- khub still reads entity frontmatter at YAML 1.1 for the scan, where OKF 0.3
  §4 says 1.2, so a plain `yes` or `017` another producer wrote reads as a
  boolean or a number.

## [0.37.0] — 2026-12-03

Teams use a khub workspace as the knowledge harness of coding agents, and
templates already carry review questions (lenses) that khub printed but never
recorded an answer to. `khub review` asks every open lens of the entities a
change touches as one prompt, `khub review --record` keeps each answer as a
verdict that goes stale when the content or the question changes, and
`khub check --require-lenses --changed <path>...` gates a pull request on the
lenses of what it changed, so old debt elsewhere never fails it. khub calls no
model: an agent, a person or a script answers. Without the new flags every
command behaves as before, and the workspace format is unchanged, so no
`khub upgrade` is needed.

### Added

- **`khub review [--changed <path>...]`.** The open lenses of the entities at
  those paths (resolved as `get --path` resolves them), or of every active
  entity with one, as a prompt with each body verbatim, or as JSON: every
  applicable lens with its question hash `q` and its state (`pass`, `fail`,
  `stale`, `unreviewed`), and the paths that named no entity with a lens.
- **`khub review --record <file|-> --by <actor> [--dry-run]`.** Appends one
  lens verdict `{by, at, rev, lens, verdict, q, note?}` per reply verdict to
  the entity's `verified` list, all or none. The reply carries the `rev` and
  `q` the reviewer saw. It refuses the whole batch on an unknown entity, a
  lens that does not apply (`lens_not_applicable`), a bad verdict
  (`invalid_verdict`), a fail with no note (`note_required`), a reply that is
  not the shape (`invalid_reply`), an invalid actor, a lens answered twice
  (`duplicate_verdict`), or a rev or question that is not current
  (`stale_reply`). A write that fails is undone, and an undo that fails too
  refuses with `review_write_failed`, naming the files left. Like `verify`,
  it bumps no `updated` and stamps no `generated`; it prints the write
  warnings in a session.
- **`khub check --require-lenses [--changed <path>...]`.** A `lenses` bucket,
  `{id, type, slug, lens, state}` per applicable lens of an active entity not
  in state `pass`, that fails the gate; absent without the flag. A `--changed`
  path that names no entity is named on stderr; one that names a draft is
  not judged.
- `khub serve`: a `mermaid` fence in an entity body is drawn as a diagram,
  with its source one click below. The diagram is drawn in a sandboxed frame
  that cannot reach the page, and a source that does not parse or is too long
  shows why. The binary grows by the vendored mermaid bundle, about 3.5 MB.
- The plugin (0.1.13) ships the `khub` skill that tells an agent when to
  record lens verdicts with `khub review`.

### Changed

- **A `verified` event with a `lens` key never counts toward trust.** No tier,
  `query --trust`, `status` count, `check --require-verified` or
  `superseded_verifications` row counts a lens verdict, and the served page
  does not show one as a review. Events without `lens` count as before. An
  older khub reads a lens verdict, a `fail` included, as a live review: upgrade
  every binary that reads the workspace before you record one.

## [0.36.0] — 2026-11-29

A workspace's domain layer is now an [Apache Ossie](https://github.com/apache/ossie)
ontology, a vendor-neutral format other tools read. `khub init` writes one, and
both shipped presets are authored as one. This release changes the workspace
format, and `khub upgrade` converts each workspace in place: run it once after
updating the binary. Until then every other command refuses the workspace and
names `khub upgrade`. The resolved schema and every entity file are unchanged,
and so is every command's JSON apart from the two changes under Changed.

### Breaking

- **`.khub/ontology.yaml` is an Ossie ontology.** A type is a concept of type
  `EntityType`, a field or a relation is a relationship, and `IN`,
  `REGEXP_LIKE` and presence rules are `enum`, `pattern` and `required`. What
  Ossie has no word for (the capture cue, an inverse, `acyclic`, a default, a
  union's targets, an object's fields) sits under `annotations.khub`. khub
  reads Ossie `0.3.0.dev0`. See
  [docs/schema.md](docs/schema.md#authoring-a-type).
- **A workspace not yet upgraded is refused.** While `.khub/ontology.yaml` is
  in khub's own vocabulary, every command but `khub upgrade` exits 2 with
  `schema_needs_upgrade`, naming `khub upgrade` and, for a workspace with types
  of its own, `khub upgrade --no-schema`. `khub doctor` fails its schema check
  with the same code. `khub init --force` still recreates a missing file, such
  as `config.yaml`, so the upgrade can run.
- **An older khub cannot read a converted workspace.** Every command refuses
  with `schema_error`, `Cannot parse schema: schema file …/.khub/ontology.yaml:
  'ontology' is not a mapping`, and its `upgrade` would put the old vocabulary
  back. Move everyone working in a repository to this version together.

### Added

- **`khub upgrade` converts the ontology.** A file in khub's own vocabulary
  that resolves to the same schema as the shipped ontology is reported as
  `converted` and leaves no `.bak`, since it held nothing of the workspace's
  own. Any
  other is `replaced` by the shipped ontology, as before, with the original
  kept as `.khub/ontology.yaml.bak`.
- **`khub upgrade --no-schema` converts too.** It keeps the workspace's own
  types and moves only the file's language, so it is the path for a
  hand-written ontology. The original is kept as `.khub/ontology.yaml.bak`.
  The schema is read before and after, and a difference refuses the run with
  nothing written (`upgrade_conversion_mismatch`). It used to leave every
  layer file alone.
- **`khub upgrade --no-schema` runs without the preset.** A workspace made
  from a `--preset-source` directory that is not on this machine, as after a
  clone elsewhere, used to refuse every upgrade (`unknown_preset`). Under
  `--no-schema` it now converts, reports no `schema_drift`, and prints one
  note saying the preset was not read. A plain upgrade still needs the preset.
- **A `--preset-source` preset may stay in khub's own vocabulary.** `khub
  init` and `khub upgrade` translate it, so the workspace gets an Ossie
  ontology.
- **`khub schema` lists what it does not evaluate.** An Ossie rule in another
  form, a derivation, a supertype and a relationship among three concepts stay
  in the file as written, and `schema` names each under `unevaluated` with the
  reason. The key is absent when there is none.
- **An ontology in another Ossie version is refused, never replaced**
  (`schema_version_unsupported`, exit 2), by every command and by `upgrade`.

### Changed

- **A pattern RE2 cannot compile is located in the Ossie file.** The refusal
  reads `Invalid schema at ontology.<ValueType>.requires.<n>: Value error,
  invalid pattern: …`, where it read `Invalid pattern at
  ontology.entities.<type>.attributes.<name>: …`. The code is still
  `invalid_schema`.
- **`khub upgrade --help`** describes the conversion and what `--no-schema`
  keeps.

### Fixed

- **`khub reindex --check` reads an index of any size.** On a workspace of
  tens of thousands of entities khub writes an `index.md` past 4 MiB, and the
  check refused its own file as `malformed_entity`. The cap guards documents
  khub parses; `index.md` is only compared.

### Migration

1. Update the binary, then run `khub upgrade --dry-run` in each workspace. It
   plans `converted .khub/ontology.yaml` and writes nothing.
2. Run `khub upgrade`. A workspace whose ontology was edited by hand, or that
   adds types of its own, runs `khub upgrade --no-schema` instead, which keeps
   those types. Plain `khub upgrade` there puts the shipped ontology in place
   and reports the workspace's own types as `removed_types`, as it always has.
3. Commit `.khub/ontology.yaml`. A `.bak` beside it is the file as it was;
   delete it once the upgrade is committed. The converted file is written
   whole, so a comment in the old one survives only in the `.bak`. Copy any
   you want to keep before deleting it.

`--no-schema` refuses four shapes that have no Ossie form, and names the fix:
a `policy:` or `storage:` block inside `ontology.yaml` (move it to its own
file), an `ontology:` block inside `policy.yaml` or `storage.yaml` (move its
types into `ontology.yaml`), a type named like a built-in Ossie concept such
as `String` or `Date` (rename it), and an empty attribute or relation name.

### Notes

- A preset's own version now sits under `annotations.khub.version` of its
  `ontology.yaml`, because the top-level `version` is the Ossie
  specification's. `init` still records it in `.khub/config.yaml`.
- The base block every type inherits stays embedded in the binary, in khub's
  own vocabulary. `khub schema base` prints it.
- Both shipped presets resolve to the schema they did before. Each
  relationship carries a sentence that reads it (`verbalizes`), such as
  "{use-case} is served by {component}". khub does not read the sentences yet.

## [0.35.0] — 2026-11-24

A reviewer signs off several entities at once. On the served page, Space marks
what is open, marks hold across lists and through a reload, and one button
copies a `khub verify` line for each, leaving out what changed after it was
marked. A page opened from a list walks through it, the review home opens a row
beside it, and a file that does not parse says why. `khub verify` now refuses a
reviewer trust never counts (`human:` alone, a name with a space): a script that
passed one gets exit 2 where it got exit 0. The workspace format is unchanged,
so no `khub upgrade` is needed.

### Changed

- **`khub verify` refuses a reviewer trust never counts.** `--by human:`,
  `--by 'human:Ana Ruiz'` and a bare word with a space exit 2 (`invalid_actor`)
  and write nothing. They used to record an event no read counted.
- **The served page names its dates and its parse errors.** The list column
  Updated is Dated, the date staleness is judged by; an entity says its date
  beside a younger write. A file that does not parse carries what the parser
  says. The change since a review no longer repeats the description, and folds a
  long difference of the body.
- **The served page keeps the list a reader is walking.** The review home opens
  an entity beside it, and an entity page opened from a list keeps the list's
  breadcrumb and goes through it with `]` and `[`.

### Added

- **Marks on the served page.** Space marks what is open for sign-off, marks
  hold across lists and through a reload, and one button copies a `khub verify` line for each, leaving out what
  changed after it was marked. `/api/revs` answers content revisions, and
  `/api/entity/<id>` gains `rev`.

## [0.34.0] — 2026-11-24

`khub serve` becomes the page a person reviews a workspace on. It opens on what
needs attention, lists have facets and a side panel, an entity says who reviewed
it and what changed since, and the copied `khub verify` command records the
review in a terminal. The server stays read-only. Anything that read
`/api/graph` from a running server has to move to `/api/overview`. The workspace
format is unchanged, so no `khub upgrade` is needed.

### Changed

- **`khub serve` is a review page.** Routed views replace Schema, Both, Graph,
  List and the side panel, each with its own address in the URL fragment, so a
  reload, back/forward or a pasted link restores it and Back restores the place
  in it. The page is specified in `docs/cli.md`, "The served page". The server
  stays read-only; the link/unlink command composer is gone.
  - It opens on what needs attention: unreviewed, incomplete, changed since
    review, expired, orphan, draft and stale entities by type, the findings
    `check` fails on, the changes of the last days, each type's review share and
    largest gap, and the saved queries. Each headline number opens one
    list across types.
  - Search in the header finds an exact id or alias, then text.
  - A type's list has facets with counts, chips for what is applied, the
    matching `khub query` to copy, counts that open what they count, and a side
    panel to read an entity beside the rows (`j`, `k`, Enter, Esc). A list draws
    300 rows at a time.
  - An entity leads with its description and a review bar: who reviewed it, who
    wrote it, why it carries each marker, what changed since the review, and the
    verify command, with the reviewer's name asked for once. Its links are rows by relation; its history and what it
    reaches through other entities stand beside them.
  - The ontology is a layered diagram in which nothing overlaps, held by a
    property test over the shipped presets and 300 generated schemas. A schema
    too dense to read whole opens on one type and its neighbors. A relation to
    any type is drawn to the types it reaches, a base relation where it is used.
  - A file that does not parse is named in a banner instead of failing every
    view. A view reads the workspace again when its window comes to the front,
    and an unchanged one stays as it is.
  - The header and the tab title name the workspace.
- **`serve --aspect` is accepted for compatibility** and still printed on the
  URL; every value now opens the ontology overview, which is the diagram. Its help text says so — the one
  fixture byte change.

### Added

- **Endpoints behind the page**: `/api/overview`, `/api/findings`,
  `/api/recent`, `/api/search`, `/api/queries`, `/api/query/<name>`,
  `/api/marked/<marker>`,
  `/api/rows/<type>`, `/api/history/<id>` and `/api/reach/<id>`. `/api/entity/<id>`
  gains `markers`, `reasons`, `body_tree`, `neighbours` and `malformed` after the
  existing fields, and `stray` on a file the graph does not hold; `/api/schema` gains `base`, `workspace` and each type's
  `when`; a refusal carries `field`, `expected` and `suggestion` when the error
  sets them, as the CLI's envelope does. `/api/graph` is removed with the views
  that drew it.
- **dagre 3.1.3** (MIT, 48 KB, graphlib bundled), vendored byte-identical as
  `internal/assets/dagre.min.js` and served at `/static/dagre.min.js`; it lays
  out the overview. No network, DOM or string evaluation (an assets test holds
  it to that).
- **`github.com/yuin/goldmark` v1.8.7**, pure Go, used only by the new
  `internal/explore` package to parse entity bodies for the page (depguard
  keeps it there). Nothing on a write path depends on it.

### Fixed

- The served page's modules revalidate on every load (`Cache-Control:
  no-cache`), so a browser never runs a cached module from a previous binary
  beside a new one.
- The schema diagram draws its relation arrows: a self-relation's style named
  a `curve-style` cytoscape does not have, which stopped every edge from being
  laid out, and a deprecated label-sized box width left the layout measuring
  empty boxes.

## [0.33.0] — 2026-11-15

khub tells an agent more and lets it try a write first. A refusal now carries
`field`, `expected` and `suggestion`, so a misspelt kind, id or predicate comes
back with the value to use, and `docs/cli-output-contract.md` sets out the
whole output contract. Every write verb takes `--dry-run`. `check` gains
retention rules, per-entity waivers and, under `--mentions`, link suggestions
from body text, and `validate` reports dead relative links. In a Claude Code
session each write warns about the gating findings it has not shown yet; that
costs one `check` per write (an `edit` on 550 entities takes about 90 ms
instead of 40 ms), and `KHUB_SESSION=` turns it off. `query` filters by what sits under an entity (`--under`) and by edge counts
(`--count`). New commands: `khub recent`, `khub doctor`, `khub completion`,
saved queries (`query --save-as`, `khub run`), `reindex --check`, and
`viz`/`serve --aspect`. A locked type or predicate
survives `upgrade` unless `--unlock` names it. The workspace format is
unchanged, so no `khub upgrade` is needed.

### Added

- **`query --under <id> --via <predicate>`.** Scopes a query to everything
  that reaches an entity over a relation, any number of hops: `--under
  sys-shop --via system` lists the shop's components, and over `depends_on`
  every transitive dependent. The edge runs from the contained entity to its
  container; the anchor is excluded, and the other filters AND with it. A
  declared inverse as `--via` walks a hierarchy stored on the parent:
  `--under <adr> --via superseded` is every record that ADR replaced.
  `query --receipt` echoes both in `applied`.
- **Cardinality filters on `query`.** `--count <relation><op><n>` keeps an
  entity by how many entities it is joined to under one relation or declared
  inverse (`--count superseded=0`, `--count 'depends_on>=2'`);
  `--in-count` and `--out-count` take `<op><n>` (or a bare `n`) over every
  inbound or outbound edge, so `--out-count 0` finds leaves and
  `--in-count '>=5'` the hubs. The op is one of `=`, `!=`, `<`, `<=`, `>`,
  `>=`; each flag repeats and every bound ANDs. The counts read the graph
  `--has`, `--missing` and `--orphan` read. A name with no edges (an
  attribute, a typo) refuses as `filter_error`; a malformed bound is a usage
  error. Quote a bound holding `<` or `>`: the shell reads them as redirects.
  `query --receipt` echoes the bounds in `applied` as `count`, `in_count` and
  `out_count` lists.
- **`khub recent`** lists the entities touched within a window, newest first
  (`--days N`, default 7; `--limit N`). It judges the same date `stale` does:
  `updated`, else the file's last commit, else `created`. Rows carry `id`,
  `type`, `slug`, `title`, `draft`, `effective_date`, `age` and `source`.
  `--limit` is `query`'s (0 returns nothing, `-n` drops the last n), and a cut
  says so in a `note:` line on stderr. The plugin (0.1.6) draws a compact row
  for it, the note included.
- `docs/ingestion-conflicts.md`, the conflict policy for the planned
  ingestion path: a re-run never silently overwrites a value in a published
  entity, reports each disagreement (entity, field, ours, theirs, source)
  under a named strategy (`manual` by default), and proposes identity matches
  with their evidence instead of merging. A design only; no command changes.
  `docs/build-hub-preset.md` now records a facet id as an `aliases` entry
  (`facet:FUNC-007`) instead of a tag.
- `docs/ingestion-alignment.md`, the alignment ladder for the planned
  ingestion path, companion to `docs/ingestion-conflicts.md`: a reference in a
  source record resolves by exact source id or khub id, an unknown source id
  gets a draft stub carrying it as an alias, and look-alikes are proposed with
  stable evidence codes (`title_equal`, `alias_equal`, `title_match`,
  `text_match`) but never linked. Also sets out the `exact` and `full`
  alignment modes and the linker numbers the ingestion goldens will measure.
  A design only; no command changes.
- **Machine-readable refusals.** The JSON refusal envelope now carries
  `field`, `expected` and `suggestion` where a refusal has them, so an agent
  can correct a call without parsing the message: `enum_violation` names the
  attribute, its members and the nearest one; `lookup_error` and
  `referential_integrity` suggest the nearest existing id (never the entity
  being written); `unknown_type`, `filter_error`, `illegal_predicate`,
  `unknown_predicate`, `strict_unknown_field`, `unknown_preset` and
  `bad_target` list what is declared and suggest the nearest;
  `ambiguity_error` lists the qualified ids to choose from; the value
  refusals (`pattern_violation`, `number_violation`, `date_violation`,
  `bool_violation`, `value_shape`) and `cardinality_violation`,
  `empty_relation_value`, `flag_shadowed` and `draft_retired` name the field.
  A tie is never guessed: equally near ids are listed in `expected` instead.
  Each key is absent when it does not apply, and messages, prose output and
  exit codes are unchanged.
- **`docs/cli-output-contract.md`.** One page for what a program reading khub
  may rely on: when stdout is JSON, one value per call, the JSON dialect,
  stderr, exit codes and the refusal envelope.
- **Dead relative links.** `validate` reports a relative link in any Markdown
  body (inline link, image or reference definition) whose file does not exist
  as a `body` gap, `dead link '<dest>' (no such file)`. Resolved from the
  entity's directory and case-exact on every platform; links in fenced or
  indented code, comments and code spans, external URLs, anchors and
  root-relative paths are not read, and a link that resolves outside the
  workspace (directly or through a symlink) is skipped, never probed. A gap
  never fails the gate, so `validate` output gains rows but no exit code
  moves. `check` does not report them. Closes #52.
- **`check --mentions`.** An opt-in audit: an entity whose body prose names
  another entity (by title, name, alias or slug; fenced code, HTML comments and
  template headings are skipped) with no edge between the two is
  listed under a new last key, `mentions`, with the predicates that could link
  it. Suggestions only — nothing is written, `passed` and the exit code never
  move, and without the flag the payload is unchanged. Plugin 0.1.9 counts
  `mentions` as informational. Closes #39.
- **Write warnings per session.** In a session (`KHUB_SESSION`, or Claude
  Code's `CLAUDE_CODE_SESSION_ID` when that is unset), `add`, `edit`, `link`,
  `unlink` and `remove` print each gating `check` finding the session has not
  been shown as a stderr line, `warning: <id> › <rule>: <message>`: the
  standing debt on the first write, only what changed after that. Advisory:
  stdout, exit codes and the gates are unchanged, and with no session nothing
  is printed. `KHUB_SESSION=` turns it off. A write prints at most 20 warnings
  and then a count, escapes control characters in workspace text, and costs
  one `check` scan run outside the workspace lock. `verify`, `import`,
  `backfill`, `wire` and `upgrade` do not warn. Session records untouched for
  30 days are pruned. Closes #55.
- **Retention policy.** Policy `retention: { days: N, no_outbound: true }`
  is a type's end-of-life rule. `check` lists every entity of the type whose
  `updated` (else `created`) date is more than `N` days old in a new
  `retention` bucket, `{id, type, slug, date, age_days}`; with `no_outbound`,
  only one that also has no outbound edge. Unlike `stale`, no git date is
  read: bump `updated` to keep an entity. The bucket is informational, like
  `thin`: it never fails the gate, `--strict` included, and khub deletes
  nothing. It is not `expired`, which reads an entity's own `stale_after`.
  `schema show --format json` prints the rule. Closes #21.
- **Check waivers.** Policy `waive` accepts one entity's `incomplete`,
  `orphans`, `dangling`, `body_shape` or `thin` finding, with a required
  reason. `check` moves a waived finding out of its bucket into a new
  `waived` list, with the reason and the finding itself, and it no longer
  counts against `passed`. A waiver that matches no finding is listed under
  the new `stale_waivers` bucket (with a `cause`) and fails the gate, so
  waivers cannot rot; an `incomplete` waiver on a draft is dormant, so a draft
  toggle never moves the gate. `khub upgrade` keeps `waive` blocks, as it
  keeps every per-type policy key the shipped file lacks. Closes #38.
- **`--dry-run` on `add`, `edit`, `link`, `unlink` and `remove`.** A dry run
  runs every check the write runs (schema, referential integrity, slug and
  alias gates, the inbound-edge guard, the collection re-render and the
  storage path and lock path refusals) and refuses where the write would, on
  the same exit code. A filesystem failure the OS reports only when the write
  publishes (permissions, a full disk, a concurrent writer) can still differ:
  a dry run that exits 0 does not promise the write will. It takes no lock,
  stamps no `generated`, prints no session warnings and writes nothing. On
  success it prints the record the write would print, plus `changed`
  (whether the write would move a byte on disk; `link` and `unlink` already
  carry it) and `"dry_run": true`, one shape across the five verbs.
  `remove --dry-run` also lists `inbound`, the edges a `--force` would leave
  dangling. Text output reads `Would create …`, `Would update …`,
  `Would link …`, `Would unlink …`, `Would remove …`, or the write's own no-op
  line. The plugin (0.1.10) draws a dry run as a preview and never counts it
  as a session edit. Closes #59.
- **`backfill --infer-type`.** A stray whose frontmatter has no `type` is
  stamped with the one type whose layout holds it, and is then an ordinary
  entity for `validate` and `check`. It covers `file`, `folder` and `singleton`
  layouts. A file with no frontmatter, a file starting with a byte-order
  mark, a file naming another type and a collection row stay strays, and the
  run lists each with its reason. An authored `type` is never overwritten: a
  write that would replace a present value refuses with the new code
  `would_overwrite` (exit 2, `field` names the key). `--dry-run` previews the
  stamp. The khub skill points agents at it. Closes #78.
- **Locked types and predicates.** Policy `locked: true` and
  `locked_relations: [<predicate>, …]` mark load-bearing schema elements.
  `khub upgrade` refuses a schema that removes one (`locked_removed`, exit 2,
  dry run included, nothing written; `expected` lists the `--unlock` values)
  unless the run passes `--unlock <type>` or `--unlock <type>.<predicate>`
  for each. A current schema that does not resolve keeps its locks; one too
  broken to read them from is `locks_unreadable`. A lock the workspace added
  is carried across upgrades like any other per-type policy key. The khub and
  setup skills tell an agent that `--unlock` is the workspace owner's
  decision, to ask for rather than pass on its own. Closes #13.
- **`khub reindex --check`.** A drift gate for `index.md`, for CI or a
  pre-commit hook. It writes nothing, prints `index.md is up to date` and
  exits 0 when the file matches the graph, and otherwise prints the diff,
  names `khub reindex` on stderr and exits 1, a missing `index.md` included.
  It refuses (exit 2) whatever `reindex` refuses: an unparseable entity file,
  and an `index.md` that is a symlink, a directory or unreadable. Passing it
  with `--dry-run` is a usage error. Both read `index.md` with universal
  newlines, so a CRLF checkout of a current index is current. The plugin
  (0.1.11) counts `reindex --check` as a read. Closes #67.
- **`khub completion <bash|zsh|fish|powershell>`.** Prints a shell completion
  script. At TAB time the script asks the binary itself (`khub __complete`), so
  it completes the commands, subcommands and options the installed khub has,
  the closed value sets (`--format`, `wire --target`, `query --trust`,
  `check --tier`, `init`'s presets), and paths only where a value is a path
  (`-C`, `--body-file`, `export --okf`, `import --okf`, `import --type-map`).
  Workspace values (types, ids) are not completed. bash needs 4.1+ with
  bash-completion. `completion` was a usage error until now;
  `--install-completion` still is. Closes #46.
- **Saved queries.** `khub query … --save-as <name>` saves the query's filters
  to `.khub/queries.yaml` (tracked in git, hand-editable) and `khub run <name>`
  replays them with the same output, byte for byte. Every query filter saves,
  `--under`/`--via`, the count bounds and `--trust` included; `--format` and
  `--receipt` belong to each run, and `run` takes both. A different
  definition under a taken name refuses (`saved_query_exists`) until
  `--replace`; saving the same one again is a no-op. A save splices the file
  as `edit` splices frontmatter, so comments on the rest of the file survive;
  one that cannot refuses (`saved_query_unspliceable`). New refusal codes:
  `invalid_query_name`, `saved_query_exists`, `saved_query_unspliceable`,
  `unknown_saved_query` (with the saved names as `expected` and the nearest
  as `suggestion`), `invalid_saved_query` (`field` names the key). The plugin
  draws a compact row for `run`. Closes #31.
- **`khub doctor`.** A self-diagnosis of what every other command assumes: a
  workspace, git and its history, a schema that resolves, a readable
  provenance stamp in `.khub/config.yaml` naming a preset `upgrade` can find
  at a version no newer than this binary ships, a workspace lock a write can
  take, storage shaped (and, on macOS and Linux, writable at its top) the way
  each type's layout reads it, and a workspace every file of which `check`
  can read. Each check reports `ok`, `warn`, `fail` or `skip` with a code and
  a message, as JSON on a pipe like every read. It exits 0 when nothing
  fails (a warning does not), 1 when a check fails, and 2 only for a usage
  error; a missing workspace is a failed check (exit 1), where every other
  command refuses it with exit 2. On macOS and Linux doctor writes nothing:
  it asks the kernel whether a write would be allowed. On Windows the lock
  check creates and removes one probe file inside `.khub/generated/`, and
  skips when that directory does not exist. The khub skill tells the agent
  to run `khub doctor` when a failure's own error does not explain it.
  Closes #41.
- **`viz --aspect instances|schema|both`.** `instances` is today's entity
  graph and stays the default, byte for byte. `schema` draws the resolved
  ontology from the schema alone: a box per declared type listing its
  attributes with UML multiplicity, an `any` box for the base block, and an
  edge per declared relation labelled with its multiplicity, solid when
  required and dashed when optional. `both` draws the two together, the types
  above the entities that realize them, joined by dotted instance-of edges.
  `--type` narrows every aspect to the type's outbound frontier. Closes #61.
- **`serve --aspect`** opens the page on the matching view through
  `?aspect=` on the printed URL. The page gains a **Both** view: the graph
  view's entities with their types boxed above them, under the same focus,
  depth and predicate filters. The server is unchanged: read-only, GET and
  HEAD only, the same Host-header guard. `khub completion` offers the three
  aspects for both flags.

### Changed

- `check --format json` always carries the `retention` key, after
  `superseded_verifications`. The plugin counts it as informational (plugin
  0.1.9).
- `check --format json` always carries `stale_waivers`, just before `strict`,
  and `waived`, after `retention`. The plugin counts `waived` as
  informational; `stale_waivers` fails the gate.
- **`--dry-run` is now an option of `add` and `edit`,** so it wins over a
  schema field named `dry_run`, as `--draft`, `--strict` and `--format`
  already win over theirs: `--dry-run yes` used to set that field and is now a
  usage error (exit 2). Set such a field with `--dry_run <value>` or
  positionally (`edit <id> dry_run <value>`).

- **`query` field filters named `under` or `via`.** A schema field called
  `under` or `via` can no longer be filtered as `--under <value>` or
  `--via <value>`: query's own options take precedence over same-named
  fields, as `--type`, `--tag` and `--limit` already do.
- **`query` reserves `--count`, `--in-count` and `--out-count`.** A field
  named `count` can no longer be filtered as `query --count <value>`; a field
  `in_count` or `out_count` is still filtered by its underscore spelling
  (`--in_count 1`). A malformed bound names the clash when the schema declares
  such a field. `add` and `edit` still write those fields.
- The human view of `stale` (and `recent`) in a workspace without git history
  now says `No git history; dates come from updated or created only`. It said
  `using updated field only`, which was wrong: an undated entity falls back to
  `created`.
- The `setup` skill (plugin 0.1.7) says when setup is done: `khub status
  --format json` and `khub check` answer from the workspace. It ends with a
  fixed report for the user, collects its prohibitions in one never-do list,
  and says when the plugin's band shows. Step 1 states that with the per-repo
  install `khub …` runs as `npx @endgame-build/khub …`. Before, step 2 ran a
  bare `khub` that a dev-dependency install does not put on the `PATH`.
- The `khub` skill no longer says `status --format json` names the active
  preset; `schema --format json` does, under `provenance`.
- The `khub` agent skill is decision guidance, not a fixed pipeline: a table
  of which verb answers which question and what to call next from its
  answer; retrieval exact first (`get`, `query`), then the graph
  (`neighbors`, `impact`, `history`), then `search`, then the body, stepping
  only on a named gap; a write convention (search before `add`, `edit` over a
  second entity, inferred facts as `--draft`, never overwrite a human's value,
  verify only a review that happened, claim a write only on exit 0); and the
  write loop as generate, validate, iterate. Reinstall or update the plugin,
  or rerun `npx skills add endgame-build/khub`, to pick it up.
- **Preset reference docs are generated.** The version, counts, base block,
  relation vocabulary and per-type attribute tables in
  `docs/firm-ops-preset.md` and `docs/build-hub-preset.md` now come from
  `khub schema --format json` (`go run ./parity/tools/presetdocs`), and CI
  fails when they drift from the preset. Regenerating corrected the firm-ops
  page, which had missed the base `aliases` attribute, the required `name` on
  `opportunity` and the required `title` on five types. A preset with no doc,
  or a type with no generated section, fails the gate.

### Fixed

- **A long double-quoted value keeps its text when wrapped.** A value khub
  wrote double-quoted, folded right after an escaped backslash, read back
  with an extra space there, so a Windows path gained one. The fold now
  keeps its `\` escape. A file an older khub already wrote this way holds
  the space in its bytes; editing the value again rewrites it. Closes #80.
- **Multi-line plain values read per the YAML spec.** A plain value written
  across lines, by hand or by khub, folds the way PyYAML and ruamel fold
  it, so `get` and `search` can return a different value for an existing
  file: a trailing `# note` is a comment, no longer part of the value.

## [0.32.0] — 2026-11-14

Retrieval takes fewer calls. `khub retrieve` assembles seeds and their
neighbourhood under entity and byte caps in one call, `search --also` fuses
several queries into one ranking, `get --path` turns a file path into its
entity, and `--receipt` says what a query or search applied and whether
`--limit` cut it. `get --edges` now lists every inbound edge. On a
2,000-entity corpus, one `retrieve` takes a quarter of the time of the
`search`, `get` and `neighbors` calls it replaces, and one fused search half
the time of two searches. Existing commands are as fast as in 0.31.0. The
workspace format is unchanged, so no `khub upgrade` is needed.

### Added

- **`--receipt` on `query` and `search`.** The JSON output becomes
  `{"receipt": {...}, "results": [...]}`: the receipt echoes the filters or
  query the call applied (for `search`, the `--also` groups and the FTS5
  expression each group ran, which shows what `--plain` built; for `query`,
  the `--trust` tier too), the match count before `--limit`, the
  returned count, and whether `--limit` dropped rows. Without the flag the
  output is unchanged; tables and `--format ids` ignore it.
- The Claude Code plugin (0.1.5) reads a `--receipt` document's `results`, so
  the compact row for `query --receipt` or `search --receipt` counts and lists
  its entities. The `khub` skill mentions the flag.

- **`get --path`.** `khub get --path <file>...` reads each argument as a file
  path, relative to the current directory (as `--body-file` is) or absolute,
  and answers with the entity stored there, the same record `get <id>`
  returns. A folder entity's directory and any file under it resolve to that
  entity. A collection file refuses with its ids (`path_is_collection`), and
  a path outside the workspace (`path_outside_workspace`) or one that holds
  no entity (`path_not_entity`, with the reason) refuses the whole batch with
  exit 2. A symlink inside the workspace is refused as storage refuses one
  (`unsafe_path`). Closes #82.

- **`khub retrieve`.** One-call bounded context assembly, the read verb an
  agent otherwise composes from `search`, `get` and `neighbors` while
  managing its own budget. Seeds are a search (`retrieve "auth token"`, the
  same MATCH syntax as `search`, `--plain` and `--type` honoured) or ids
  (`--id`, repeatable), capped by `--limit` before expansion. The expansion
  is a breadth-first walk over the derived graph, `--expand <predicate>[:<depth>]`
  per predicate or every predicate to `--depth`, in `--in`/`--out`/both.
  `--max-entities` and `--max-bytes` trim the periphery first (the deepest,
  then the greatest `(type, slug)`, then the least relevant seed); the byte
  cap holds the printed JSON document itself. There is no token budget: a
  tokenizer is model-specific, bytes are what every caller can measure. The
  document is `{count, entities, omitted}`: each entity the `get --edges`
  record with `title`, the lifecycle flags and a `reason` (a seed's score and
  snippet, or the predicate, direction, source id and depth it was reached
  by); `omitted` counts what each cap dropped, names the first ids, and says
  `truncated` and `insufficient` (a cap could not hold the seeds) outright.
  `--no-body` drops the bodies. The Claude Code plugin (0.1.5) draws a row for
  it, and the khub skill says when to reach for it.

- **Fused search.** `khub search <text> --also <text>` ranks each text as
  its own query group and merges the rankings by reciprocal rank fusion
  (`1 / (60 + rank)` summed over the groups that hit an entity), so an
  intent and an exact anchor can go in one call, and an entity both reach
  usually outranks one only a single group ranks first, where one `OR`
  query lets the common words bury the rare one. `--also` repeats;
  `--plain` applies per group; `--limit` and the `note:` lines apply to the
  fused list. A fused record carries `fused` (higher = better; compare rows
  on it) and `groups` after `score`; `score` and `snippet` there come from
  the group where the hit ranks best. A repeated group counts once, and a
  single group is the search it always was, byte for byte.

- **Search hits name their section.** A `khub search` JSON hit whose snippet
  excerpts the body under a Markdown heading carries `section`, the heading
  path to the snippet's first match (`["Design", "Write path", "Locking"]`).
  It is absent for a title or frontmatter match and for a body with no
  heading above the match. Ranking, `score` and `snippet` are unchanged.

### Changed

- **`get --edges` lists every inbound edge.** It skipped an inbound edge whose
  relation declares no `inverse`, so it disagreed with `neighbors --in` and
  `search`'s `edges.in` counts. Such an edge is now listed as `derived: true`,
  named `<source type>.<predicate>`; that name is a label, so filter with the
  raw predicate. A source that names the target in several spellings lists
  once per relation, as `neighbors` counts it, and `remove`'s inbound-edge
  count follows the same rule (#79).

- A schema field named `receipt` can no longer be filtered with
  `query --receipt <value>`: the new option takes precedence, as `query`'s
  other options already do over a same-named field.

## [0.31.0] — 2026-11-01

A khub Markdown entity is now an OKF 0.2 concept as written. The base block
declares the OKF lifecycle, provenance and trust families, and the attribute
vocabulary gains nested values. This release breaks existing workspaces, and
`khub upgrade` migrates them in place: run it once after updating the binary.
`validate` names each legacy shape until then.

### Breaking

- **`status` replaces `draft`.** The base `status` is `draft | stable |
  deprecated`, default `stable`. `add` writes no status unless `--draft` asks
  for `status: draft`, and `add --draft` beside a non-draft `--status`
  refuses (`status_draft_conflict`). `edit <id> status draft|stable` moves it,
  and drops a leftover `draft` key in the same write. `edit <id> draft …`
  refuses (`draft_retired`). JSON rows keep a derived `draft` flag,
  and `--draft`/`--active` and the `draft_singletons` keys are unchanged.
  `validate` reports a leftover `draft` key as an error naming `khub upgrade`.
  Until then a truthy legacy `draft` reads as draft whatever `status` says,
  so a 0.30.0 draft is never published by accident.
- **The `sources` relation is gone.** `sources` is now the OKF list of source
  objects (`{resource, id, title, author, usage_count, last_modified,
  usage_window}`), metadata that makes no edge. Move a bare id or path to
  `references`; `validate` reports a bare `sources` entry naming `khub upgrade`.
- **`khub reindex` writes an OKF 0.2 index.** The root `index.md`
  frontmatter holds `okf_version: '0.2'` alone (`entity_count` is gone).
  Sections are `# <type>` headings, entries are `* [Title](path) -
  description` with the entity's `description`, and cross-links follow each
  entry as indented `  * <predicate> → [Title](path)` sub-bullets. An empty
  workspace's index is the frontmatter alone.
- **`status`'s `okf_conformant` follows OKF 0.2 §11.** Every `.md` file below
  the root, outside hidden directories, vendored trees and `.khub/ignore`,
  needs frontmatter with a non-empty `type`, and `index.md` and `log.md` keep
  their reserved shape. The root `CLAUDE.md` and `AGENTS.md` that `khub
  wire` writes are exempt. Broken links and strays no longer break it, and a
  `README.md` or `docs/` page without frontmatter now does. The
  new `okf_nonconformant` lists the files, and text prints one `not
  OKF-conformant: <path>` line each.
- **build-hub 0.7.0.** adr `status` becomes `decision` (`proposed | accepted |
  rejected`, required). api and repo drop their own `status` and inherit the
  base one. The `proposed` lens reads `decision`, api's `spec` lens reads
  `status: stable`, and repo's `archived` lens reads `status: deprecated`. A
  value outside the base enum on a type that inherits it (an adr
  `status: accepted`) is a `validate` error naming `khub upgrade`.
- **`index.md` and `log.md` are never entities**, at any depth. They are no
  longer strays inside a type directory. `add` refuses a slug whose file
  would carry either name (`invalid_slug`), plain or templated, and a storage
  path or path template whose file is either name refuses when the schema
  loads.

### Added

- **`khub import --okf <dir>`** reads an OKF bundle into the workspace as
  drafts. Each concept lands in the khub type its OKF `type` names, matched by
  name or slug or mapped with `--type-map`; an unmapped type is skipped and
  reported, never invented, and a map naming an undeclared type refuses the
  run. Frontmatter is kept as written, unknown keys and key order included.
  The id is minted by the type's scheme around the file's stem, with the stem
  kept in `aliases` unless another entity already answers to it
  (`alias_dropped`); a taken id is skipped rather than suffixed or merged. The
  bundle's `verified` is quarantined as `okf_verified` and never counted, and
  a relation value nothing answers to as `okf_unresolved`; a concept already
  carrying the key import must write is skipped (`quarantine_taken`). Links to other
  imported concepts become `references`, and export's `# Related` section
  reads back into relations, so export and import round-trip without
  duplicate edges. `--by` names the writer stamped on a concept with no
  `generated`. A concept that cannot land is skipped and reported, and a
  value or link naming it is quarantined or counted broken, never written as
  an edge. The rest is written all or none under one workspace lock; a write
  that fails undoes the run's other writes. `--dry-run` plans and writes
  nothing.
- **`khub export --okf <dir>`** writes the workspace as an OKF 0.2 bundle
  another tool can read. Each entity becomes one md concept at a path
  mirroring the workspace: md entities are copied as written, and json, yaml
  and collection rows are materialized as md. Declared relations become a
  `# Related` section of bundle-absolute links, every directory gets an
  `index.md`, and the root one declares `okf_version: '0.2'`. Only entities
  are exported, and strays are listed. The bundle is built beside the target
  and swapped in, so a failed export changes nothing. A `.khub-export` file
  at the bundle root lists the files the export wrote. The target must be
  empty and must not overlap the workspace. `--force` replaces a previous
  export only when the target holds that file, holds no `.khub/` and no
  `.git/`, and holds nothing the file does not list, so it never deletes a
  workspace, a repository or a file someone added. A target that is a symlink
  is replaced where it points, and a replaced bundle that will not delete is
  listed in `cleanup_left`. `--dry-run` lists the files and writes nothing.
- **`upgrade` migrates legacy entities.** Every entity the scan sees (md,
  per-item json and yaml, collection rows) is rewritten in place, with the
  file's comments kept wherever the change can be spliced:
  - `draft: true` becomes `status: draft`, and a falsy `draft` is dropped.
  - Bare ids and paths in `sources` move to `references`; source objects stay.
  - A `status` outside the base enum moves to the field whose enum holds it
    (an adr's `accepted` becomes `decision: accepted`), or maps onto the base
    enum (`proposed` → `draft`, `active` → `stable`, `archived` →
    `deprecated`). A type that redeclares `status` keeps its own values, so
    `--no-schema` moves no status.
  - A date-only `stale_after` becomes that day's midnight UTC
    (`2026-12-31T00:00:00Z`); `validate` names `khub upgrade` on it.

  The rewrites ride the upgrade's journal, rollback and `--dry-run`. A real
  run syncs every file it stages and publishes, so a large first migration
  takes minutes; `--dry-run` skips the syncs.
- **`upgrade` keeps the workspace's policy and storage edits.** Replacing
  `policy.yaml` and `storage.yaml` keeps every per-type key or type entry the
  shipped file lacks (a workspace's own `path_refs`, say), and at the same
  preset version every value the workspace changed (a `format: json`, a
  `path`), and reports each in `carried: [{file, type, key}]`. Across
  versions a value both files carry goes to the shipped one, with the edit in
  the `.bak`. A carried key the new schema rejects never blocks the upgrade:
  it is let go and reported in `dropped: [{file, type, key, reason}]`. Before, the whole file was replaced, so migrated path
  references dangled and json or yaml entities of an edited type vanished. JSON
  appends `migrated` (`{id, path, changes: [{op, field, from, to}],
  reemitted}`) and `migration_conflicts` (`{id, path, field, reason}`). A
  `draft: true` beside a retired status wins and becomes `status: draft`.
  Beside `stable` or `deprecated`, or on a type whose status cannot hold
  `draft` (old layer files under `--no-schema`), it is a conflict and the
  entity stays as written, as does a file migrate cannot read. A second
  upgrade reports `migrated: []`.
- **Nested attribute values.** `type: object` with `fields`, and `items` on a
  `list`, nest the attribute grammar to any depth. `validate` checks each
  declared nested key and reports every violation by its dotted path
  (`verified[0].by is required`); a bare mapping where a list of objects is
  declared counts as its one item. `add` and `edit` refuse a command-line
  value for an object or a list of objects (`value_shape`). `schema show`
  prints nested fields as indented rows.
- **OKF families in the base.** `generated`, `verified`, `stale_after`,
  `sources` and `usage_window`. Their datetimes are ISO 8601 with a `T` and an
  explicit offset (`Z` or `+hh:mm`, either letter in either case), and `add`
  and `edit` store such a value as written. A datetime without a pattern still normalizes as before.
- **`khub verify <id> --by <actor>`** records a review as an OKF `verified`
  event `{by, at, rev}`. `--by` is required, `--at` defaults to now, and `rev`
  hashes the content the reviewer saw (body, declared fields, `status`,
  relations), so a later content or status edit supersedes the review and a
  tag edit does not. `--commit` adds a signed git commit of that entity's file
  alone. It refuses (`commit_refused`) before writing when the file has
  uncommitted changes or git cannot sign, restores the file when the commit
  fails, and never commits unsigned or waits on a prompt.
- **Trust tiers.** Every read derives `trust: unverified|machine|human` from
  the live `verified` events (a live `human:` review wins). An event counts
  only when its `by` follows the actor convention and its `at` is an OKF
  datetime; one without a `rev` always holds, as OKF §5.3 reads it. `query --trust` filters on it,
  `query`, `get`, `search` and `neighbors` rows end with it, `status` counts
  each tier, and `check` lists reviews of a version that has since changed in
  `superseded_verifications`, informational.
- **`check --require-verified [--tier machine|human]`** fails the gate on
  active entities whose trust ranks below the tier (default `machine`), listed
  in a `below_tier` bucket that appears only under the flag.
- **`stale_after` expires an entity.** From that instant it is stale whatever
  its age. `khub stale` rows carry `reason: age|expired`, `status` counts
  `expired` apart from `stale`, and `check --stale` makes active expired
  entities fail the gate.
- **`--by <actor>` on `add`, `edit`, `link` and `unlink`** names who a write is
  stamped as (see the `generated` change below).
- **`validate` gaps** for an actor outside the convention (`human:`,
  `process:`, `<producer>[/<version>]`) and for a body footnote and a
  `sources[].id` that do not cite each other, including a footnote on an
  entity with no `sources`, and for two sources sharing an id. Inline and fenced code cite nothing. Neither fails
  the gate.
- **`KHUB_PARITY_NOW` takes an offset datetime** as well as a date.

### Changed

- **A content write stamps `generated: {by, at}`.** `add`, and an `edit`,
  `link` or `unlink` that changes the body, a declared field, `status` or a
  relation, record the last writer and when. An edit of bookkeeping alone
  (`tags`, `aliases`, `stale_after`, `author`, `created`) bumps `updated` without a stamp, and an
  edit that changes nothing writes nothing. `by` is `--by`, then `KHUB_ACTOR`,
  then `agent/claude-code` under Claude Code, then `khub`, and never a person
  read from git. `backfill`, `reindex` and `upgrade` never stamp, and existing
  entities are not backfilled. Every content-write fixture moves by the stamp.
- **`created` and `updated` are the local date**; `generated.at` and
  `verified[].at` stay UTC.
- **A schema field named like a flag of `add` or `edit` is a schema defect.**
  The verb reads its flag first, so it can never set the field. `check` and
  `validate` report it (`flag_shadowed`) and fail. It blocks no write: only a
  write that passes that flag for a type declaring the field refuses, naming
  both meanings, the rename and the positional `khub edit <id> <field>
  <value>`, which still sets the field.
- **An unparseable `KHUB_PARITY_NOW` refuses every command**
  (`clock_pin_invalid`) instead of falling back to the real clock.
- **Query filters read schema defaults, for every attribute.** A `--<field>`
  filter on `query` reads an unwritten attribute as its schema default, as
  lenses already do. So `--status stable` matches an entity that never wrote a
  status, and a firm-ops `--active true` now matches a project that never
  wrote `active`, whose default is true.
- **`khub stale` lists an entity whose date does not parse.** It used to skip
  one; it now lists it first, with the value as written in `effective_date`
  and `age: null`, matching the `stale` flag `query` and `status` already
  report.
- **Read rows stay minimal.** `query` and `search` rows carry no `status`
  field; they keep the derived `draft` flag and end with `trust`, as `get`
  records do. The plugin reads none of the new fields, so its minimum khub
  version is unchanged.
- **Newly minted slugs for accented titles differ from 0.30.0.** Latin
  accents are spelled out instead of dropped: `add requirement --title
  "Café — Straße"` mints `req-cafe-strasse`, where 0.30.0 minted
  `req-caf-stra-e`. A title arriving composed (NFC) or decomposed (NFD, as
  macOS file names are) mints the same slug, and `ß`, `æ`, `œ`, `ø`, `ł`, `đ`,
  `þ` are spelled `ss`, `ae`, `oe`, `o`, `l`, `d`, `th`. Existing files keep
  their names. Lookup composes a name before folding it, so a decomposed
  spelling finds a composed alias.
- `reindex` and `export` label an entity with its `title`, else its `name`,
  else its slug, and escape descriptions as well as titles in index rows.

### Fixed

- An unquoted impossible date (`2026-02-30`) passed `validate`; it is now an
  error at the top level and inside an object.
- A YAML document holding a long plain value the emitter had folded onto
  several lines could no longer be spliced, so the next edit of a collection
  row re-wrote the whole file and dropped every comment. Such a document now
  splices like any other.
- `upgrade` over a file or directory it cannot read refused with only
  `os_error: PermissionError: [Errno 13] Permission denied: '<path>'`. It
  still refuses, and the message now says upgrade copies the whole workspace
  first, that nothing was written, and how to proceed.
- A YAML merge key (`<<: *anchor`, a list of anchors, block or flow) made
  the file malformed; it now loads as ruamel and PyYAML load it, an explicit
  key beating a merged one. An edit keeps the `<<` line as written and writes
  a changed merged value as an explicit key beside it.
- A plain value with two spaces where the emitter wrapped the line (a long
  `name` ending in `  tail`) read back with one space. The emitter no longer
  breaks a line after a run of spaces, and never wraps a key. ruamel.yaml
  does both, so this is a deliberate deviation from its bytes; no T3 case
  moves (1089 of 1089 in both profiles).
- A value holding NEL, LS or PS (U+0085, U+2028, U+2029) was single-quoted
  with the break raw and read back changed; it is now double-quoted with the
  break escaped. ruamel.yaml corrupts these values, so the T3 differential
  excludes its 58 such rows (1031 of 1031 compared in both profiles).
- A long plain value folded at a word starting with `-` read back with a
  doubled space; the loader now folds plain scalars from their source lines.
- A missing `.khub/config.yaml` crashed `query`, `status`, `stale` and
  `upgrade` with `os_error`; it is now `config_missing`, naming the
  `khub init <preset> . --force` that recreates it.
- One name declared as both an attribute and a relation on a type is a schema
  error instead of the attribute silently winning.
- **Integers past int64 kept their radix digits.** A frontmatter integer
  too large for int64 written in octal (YAML 1.1 `0…`, 1.2 `0o…`), hex or
  binary, or a decimal with leading zeros, printed its digits as if decimal.
  The value was wrong, and under `--format json` a leading zero made a number
  no JSON parser accepts. It now carries its decimal value, as PyYAML and
  ruamel load it.
- **Digitless floats in JSON.** A hand-written `.inf`, `-.inf` or `.nan` in
  frontmatter printed `+.Inf`, `-I.nf` and `N.aN` under `--format json`, which
  no JSON parser accepts. Every JSON dialect now carries the YAML spelling as a
  string (`"g": ".inf"`); the YAML emitter writes the literal back and human
  output prints `inf`/`nan`.

### Notes

- **Reading a 0.31 workspace with 0.30 or older.** An older khub does not
  know the base `status`, so it refuses build-hub 0.7.0's templates, and
  `validate` and `check` fail there. Its `reindex` would rewrite the OKF 0.2
  `index.md` back to 0.1. Upgrade every khub on a team together, then run
  `khub upgrade` once per workspace.
- **Reading a 0.30 workspace with an older binary.** A `.khub/ignore` makes
  `check` on 0.29 and earlier report every ignored entity as `misplaced`;
  path-template storage and `id_ordinal` are not understood there either. A
  workspace that uses none of the 0.30 features reads cleanly on 0.27 and
  later, and a 0.27 `upgrade` would rewrite the wire block back and re-lay
  the skill files 0.28 removed — pin one khub version per team.

## [0.30.0] — 2026-10-28

Storage can now follow a hub's existing nesting, relations can point to files
by workspace path, and `.khub/ignore` keeps examples and fixtures out of the
graph. `id_ordinal` accepts legacy `NNN-` slugs where a hub still uses them.

### Added

- **Nested storage.** A `file` type's `path` may be a template, or a list of
  them: `work/{epic}/{slug}.md`, `spokes/{slug}/spec.md`. A templated type
  claims a file only when its `type` names it, so types share a directory.
  `add` fills field placeholders from the entity's fields
  (`path_field_missing`, `invalid_path_value` refuse), and `check` reports a
  duplicate slug or an entity outside the directory its fields name as
  `misplaced`. `schema` prints `paths`.
- **Path references.** Policy `path_refs: true` resolves a relation value that
  names no entity as a workspace path: an entity's file is an edge, any other
  existing file satisfies a `to: any` relation.
- **`.khub/ignore`.** A gitignore-style list of paths no scan reads, so an
  example corpus or test fixtures that declare a known type stay out of the
  graph (no entity, stray or misplaced finding). `add` refuses to write there
  (`path_ignored`); negation and malformed lines are refused.
- **`id_ordinal`.** Storage `id_ordinal: true` accepts a `NNN-` slug opening
  instead of reporting the retired ordinal scheme.

## [0.29.0] — 2026-10-17

khub runs on Windows, as an experimental platform with the same output as
macOS and Linux. **Breaking:** Windows device names are refused as slugs and
storage paths on every platform, and on Windows workspace storage refuses
every reparse point and any workspace inside a OneDrive folder. Building from
source needs Go 1.26.

### Added

- **Windows support (experimental)**, for windows/amd64 and windows/arm64. The
  release ships `khub_windows_<arch>.zip` archives, and the npm package carries
  `khub.exe` beside the darwin and linux binaries. khub prints the same output
  on Windows as on macOS and Linux: the same error wording and every path with
  forward slashes. It takes the workspace lock with `LockFileEx`, and treats
  Git Bash's terminal (mintty) as a terminal. A rename or delete that another
  program's open handle blocks is retried for up to 2 seconds, so a genuine
  permission refusal on Windows also surfaces after that wait. On Windows the
  `source:` khub records in `config.yaml` and the upgrade journal's paths are
  written with forward slashes, as on macOS and Linux. CI runs the full parity
  suite on a Windows runner, which does not block a merge yet.
- The Claude Code plugin (0.1.4) finds the workspace and khub on Windows and
  reads Windows and Git Bash paths and `khub.exe` commands. With no `binary`
  setting it tries the npm package's launcher, then `khub` on the `PATH`, then
  `cmd /c khub` for npm's global `khub.cmd`. The `binary` setting keeps a
  quoted path with spaces as one word.

### Changed

- Building khub from source needs Go 1.26 (`go.mod` says `go 1.26.0`). Go 1.25
  no longer receives security fixes.
- **Breaking:** khub refuses the Windows device names `con`, `prn`, `aux`,
  `nul`, `conin$`, `conout$`, `com0`–`com9`, `com¹`–`com³`, `lpt0`–`lpt9` and
  `lpt¹`–`lpt³` on every platform, with or without an extension or trailing
  spaces, so a workspace made anywhere checks out on Windows. `add` refuses one
  as a minted or explicit slug (`invalid_slug`, naming `--id`), a schema
  refuses one in a storage path (`invalid_schema`), and `validate` reports an
  entity file or folder that already carries one. `req-con` and dated ids stay
  valid.
- **Breaking, Windows only:** workspace storage refuses every reparse point the
  way it refuses symlinks (`unsafe_path`): a junction, and a cloud placeholder
  such as OneDrive Files On-Demand. A workspace inside a OneDrive-synced folder
  is refused by every command and by `init`, before anything is written.
- `serve`'s `port_not_permitted` message is the same on every platform: the
  port needs privileges, the system reserves it, or another program holds it.
- The Claude Code plugin (0.1.1) draws a command made only of khub calls joined
  by `;` or `&&` as one compact row per call. A command that pipes or redirects
  khub's output, or runs another program, keeps Claude Code's raw drawing.
- The block `khub wire` writes into `CLAUDE.md` ends with the install of the
  khub plugin for Claude Code, `/plugin marketplace add endgame-build/khub` and
  `/plugin install khub@khub`, where it named `npx skills add`. The block in
  `AGENTS.md` keeps `npx skills add endgame-build/khub`. Run `khub wire` or
  `khub upgrade` to refresh an existing workspace.
- The block `khub wire` writes says an unvalidated hand-edit can leave a field
  "no default gate will report", where it said "no gate will ever report".
  `khub validate --strict` does report undeclared fields, as the `khub` skill
  already said. Run `khub wire` or `khub upgrade` to refresh an existing
  workspace.
- The README, `docs/plugin.md` and the `setup` skill (plugin 0.1.2) say how to
  update the plugin: `claude plugin marketplace update khub`, then
  `claude plugin update khub@khub`.

### Fixed

- In the ctrl+o detailed transcript the plugin's compact row was followed by
  the raw result. The row now stands for the whole call there, and its `json`
  button shows the raw drawing.

### Security

- Release binaries are built with the newest Go 1.26 patch. Binaries built with
  Go 1.25.14 reach eight standard-library advisories that go1.26.9 fixes:
  GO-2026-6603, 6611, 6612, 6613 and 6617 (`net/http`), GO-2026-6608
  (`mime/multipart`), GO-2026-6607 (`crypto/tls`) and GO-2026-6604 (`os`:
  `Root.Mkdir` can follow a junction out of the root on Windows).

## [0.28.0] — 2026-10-06

The agent skills leave the binary. khub becomes a Claude Code plugin
marketplace, and `install-skills` is gone. **Breaking:** `khub install-skills`,
`khub upgrade --no-skill` and the `skills` / `skills_error` keys of upgrade's
JSON are removed. **Adopting hubs:** `khub upgrade` leaves the skill copies
earlier releases wrote under `.claude/skills/`, `.agents/skills/` and
`.opencode/skills/`. Delete those folders and their `.gitignore` lines by hand,
then install the plugin or run `npx skills add endgame-build/khub`. Until the
old copy is gone, Claude Code lists the skill twice beside the plugin's.

### Added

- **The `khub` plugin for Claude Code**, under `plugin/`, installed with
  `/plugin marketplace add endgame-build/khub` then `/plugin install khub@khub`.
  The repo is its marketplace, through `.claude-plugin/marketplace.json`. The
  plugin carries the `khub` and `setup` skills and a small session mod. The mod
  draws a one-line band above the prompt: preset and version, entity count,
  what the session added, removed and edited, draft count, and the `check`
  verdict. In a verbose session it also draws each khub call Claude makes as a
  compact row. See `docs/plugin.md`.

### Changed

- `khub init`'s `skill_hint` is `npx skills add endgame-build/khub`, behind
  `cd <path> &&` when the workspace is not the working directory, and its
  prose names that command and the Claude Code plugin install. The path is
  quoted for the shell when it holds a space or another character the shell
  would split or expand.
- The block `khub wire` writes into `CLAUDE.md` and `AGENTS.md` ends with
  `npx skills add endgame-build/khub`. Run `khub wire` or `khub upgrade` to
  refresh an existing workspace.
- The skills moved from `skills/` to `plugin/skills/`. `npx skills add
  endgame-build/khub` finds them through the marketplace manifest.

### Removed

- `khub install-skills`, with its `--target`, `--skill`, `--global` and
  `--dry-run` options. Other agents install the skills with
  `npx skills add endgame-build/khub`.
- `khub upgrade --no-skill`, and the `skills` and `skills_error` keys of
  upgrade's JSON.
- The `missing_root`, `unknown_skill` and `unknown_target` error codes.

## [0.27.0] — 2026-09-29

Entities get aliases, the schema gets a recorded baseline to diff against,
and khub has one regex engine. **One breaking change:** an attribute
`pattern:` using lookaround or a backreference now refuses when the schema
loads (see Changed). The `check` JSON payload gains an `alias_conflicts`
key, every schema view gains the `aliases` base field, and `filter_error`
messages gain a list of declared names.

### Added

- `khub schema snapshot` records the current resolved schema at
  `.khub/schema.applied.yaml`, a tracked file, and `khub schema diff` lists
  what changed since: `{pending, changes: [{op, path, from, to}]}` at exit 0.
  With no snapshot, diff refuses (`no_schema_snapshot`) and names the command
  that records one. `init` and `upgrade` never write the snapshot, so a preset
  upgrade shows up as pending. This is the baseline later migration work
  builds on. (#74)
- Entity aliases. `aliases` joins the base block (a list, on every type), and
  every command taking an ID (`get`, `edit`, `link`, `unlink`, `remove`,
  `neighbors`, `impact`, `history`) resolves it once the slug lookups miss,
  case-insensitively; a real slug always wins. An alias two entities claim,
  in any spelling, refuses as `ambiguity_error`. A relation value or link target
  named by alias is stored as the real slug, so no edge on disk depends on
  another file's aliases. `add` refuses a slug that is already another
  entity's alias (`alias_taken`), which closes the path where an agent
  searching for "Initech" minted a duplicate of `initech-corp`. `check`
  fails on `alias_conflicts`: an alias two entities declare, or one that is
  another entity's slug. The `check` payload gains the `alias_conflicts`
  key, and `schema` views list the new base field. (#165)

### Changed

- A query filter naming an undeclared field (`--<field>`, `--has`,
  `--missing`) already refused with `filter_error`; the message now lists the
  declared names, as `unknown_type` and `unknown_predicate` do, so an agent
  corrects the call without a second lookup. The code is unchanged. (#161)

- **Breaking:** an attribute `pattern:` compiles as Go RE2, the engine template
  `{pattern:}` rules already used, so khub has one regex engine. A pattern
  using lookaround or a backreference now refuses when the schema loads
  (`invalid_schema`, naming the attribute) instead of compiling. Every
  shipped preset pattern is unaffected. Matching runs in linear time, so the
  one-second match timeout is gone, along with the write path where a timed-out
  `add`/`edit` exited 1 with no message. The `regexp2` dependency is dropped.
  (#160)

## [0.26.0] — 2026-09-28

Search gets faster, more forgiving and more informative, and every read
command gets faster with it. No flag is removed and no JSON key is renamed:
search records gain keys, their scores move, and search may now print one
`note:` line on stderr.

### Added

- `khub search --plain` takes plain words instead of FTS5 MATCH syntax. Each
  distinct word (case-insensitive) is quoted, prefix-matched from three
  characters and ORed with the rest, up to 64 words. Punctuation never
  becomes syntax, and text with no words returns no hits. `encrypt customer
  sensitive payload` now finds the requirement raw MATCH missed, and
  `nothing-matches-this` no longer fails on its hyphen. (#133)
- Search records carry `draft`, `orphan` and `stale`, judged exactly as
  `query` judges them, and `edges`: per-predicate counts, out-edges keyed by
  predicate and in-edges by `<source type>.<predicate>`. An agent can pick a
  hit to walk without a `get` per hit. (#131)
- Under `--plain`, records also carry `match` and `title_match`: the share of
  the query's distinct words the hit holds anywhere and in its title, each
  word weighted by inverse document frequency. A `title_match` of 0 marks a
  body-only collision. (#163)
- Search prints one `note:` line to stderr, before its output and in every
  format, when a result should not be taken at face value: rows `--limit`
  dropped (with the total), no hits at all (with the entities searched and
  the verbs to switch to), files the scan could not parse, or a `--plain`
  query cut at 64 words. Otherwise stderr stays empty. (#163)

### Changed

- Every read command is faster. The entity scan reads and parses files
  concurrently, and search indexes the bodies the scan already parsed
  instead of reading each file a second time. On a 10,000-entity workspace,
  search goes from 830 to 168 ms, `query` from 395 to 134 ms and `check` from
  705 to 443 ms. Scan order, malformed-file reports and the error a broken
  workspace reports are unchanged. (#40)
- Search ranks a title match five times a body match, and `score` reports
  that weighted value, so scores differ from 0.25.0. The weight was chosen
  against a new relevance regression suite
  (`internal/search/relevance_test.go`). (#162)
- A malformed `stale_days` in `.khub/config.yaml` now fails `search` (exit
  2), as it already failed `query`.
- The `khub` skill tells agents to use `--plain` for natural-language
  lookups, to search before `add`, and to act on a search note. Re-run
  `install-skills` to pick it up.
- Every documented command runs khub as `npx @endgame-build/khub` instead of
  by the unscoped name. The unscoped npm name `khub` is an unrelated package:
  without a local install, npx downloads and runs it — in CI with only a
  warning. The change reaches the README, `docs/getting-started.md`, the
  `setup` skill, and the install hint `wire` writes into `CLAUDE.md` and
  `AGENTS.md`. The README's `npx @endgame-build/khub@latest` alternative to
  installing is gone, because the commands after it assumed an install. The
  program is still `khub` (`node_modules/.bin/khub`). **Adopting hubs:**
  re-run `npx @endgame-build/khub install-skills` and `wire` (or `upgrade`) to
  pick up the new text, and change any agent allowlist entry that permits
  the unscoped command to `Bash(npx @endgame-build/khub *)`.

### Fixed

- Search read every entity file a second time after the scan, through a
  path outside the workspace-confined file handle the scan uses. It now
  reads nothing after the scan.
- The release workflow waits for a published version to become readable
  before installing it. Both post-publish checks retried for 30 seconds, less
  than npmjs.org takes to fan a new version out to its read path, so 0.25.0
  failed its own verification minutes after publishing correctly.

## [0.25.0] — 2026-09-09

A housekeeping release. No command, flag or JSON field changes; the one
contract that moves is the `firm-ops` preset's vocabulary, below. What the
binary does is unchanged — what shipped alongside it is smaller and cleaner,
and the npm package is now public.

### BREAKING

- **firm-ops 0.3.0 drops its vendor-specific fields.** The CRM and notes keys
  are now `crm_id`, `budget_id`, `notes_folder` and `notes_folder_id`;
  `opportunity.source` and
  `project.source` are `referral | outbound | inbound | partner | event |
  existing-client`; `meeting.source` is `recording | manual` and
  `transcript.source` is `recording`; `project.external_repo` accepts any
  `owner/name`. An existing firm-ops workspace renames the keys in its
  frontmatter and maps its old `source` values (a recording tool → `recording`, a
  partner name → `partner`) before `khub upgrade`.

### Added

- Four fuzz targets in `internal/canon` seeded from `parity/corpus`:
  `FuzzJSONValid`, `FuzzReconcatIdentity`, `FuzzSpliceIdempotent` and
  `FuzzEmitRoundTrip`. `go test` runs the seeds; `-fuzz` explores from them.
  They found both bugs listed under Fixed.
- `internal/omap` has a test file, pinning insertion order, the stable
  position of a re-`Set` key, `Delete`, and the documented `Keys()` aliasing.
- A doc comment on every exported identifier that lacked one, `internal/errs`
  first: each factory now names the code it builds and when it is raised.

### Removed

- The Python-era `tests/eval/` harness, the parity runner's `-differential`
  mode (`-bin-b`, `-seed-ws`, `-seeds`, `-len`, `-v`, `-workflows`) and three
  Go test binaries that had been tracked since the cutover.
- Internal planning and decision-history documents: `docs/history/`,
  `docs/npm-distribution.md`, `parity/DECISIONS.md`, `parity/yamlgate/REPORT.md`
  and nine related-work reviews. What remains in `docs/` describes what khub
  is and how to use it; the reasoning behind past decisions lives in git
  history. `CHANGELOG.md` keeps 0.23.0 onward in full and summarises earlier
  releases in one paragraph.

### Changed

- CLI help examples and unit-test fixtures use fictional names (`initech`,
  `northwind`, `noor`) in place of real ones.
- golangci-lint runs staticcheck (minus ST1005), errorlint, unused and errcheck
  alongside the choke-point rules; the tree is clean under them.
- GitHub Actions are pinned to commit SHAs, and goreleaser archives carry the
  commit timestamp so a rebuild of the same commit is byte-identical.
- The npm package is public on npmjs.org, published through npm trusted
  publishing (no stored token). Consumers drop the GitHub Packages registry
  mapping from `.npmrc`; `npm install -D @endgame-build/khub` works bare.
  npm stays the only documented install channel while the repository is
  private: `go install` and the release archives both need a public repo, and
  `--provenance` is off for the same reason.
- New at the root: SECURITY.md, CODE_OF_CONDUCT.md, NOTICE, .editorconfig,
  .github/CODEOWNERS.

### Fixed

- A document whose key is written in explicit form (`? key` on its own line —
  what the emitter itself writes for a key past 128 characters) now loads;
  it failed with "unsupported YAML node". `edit` still re-emits such a document
  whole rather than splicing it.
- A plain scalar that matches the YAML 1.2 integer pattern without holding a
  digit (`_`, `0x_`) stays a string. It resolved to an empty integer literal,
  which emitted as nothing and loaded back as null. Both found by the new
  fuzz targets in `internal/canon`.

## [0.24.0] — 2026-09-08

### BREAKING

- **The two build presets are one: `build-hub` 0.6.0.** The seventeen-type
  `build-hub` is deleted and the six-type `build-lite` takes its name — one flat
  `knowledge/`, two narrative singletons (`prd`, `arc42`), no collections.
  `build-lite` survives as an alias: `khub init build-lite` and `khub upgrade` on
  a `build-lite` workspace both resolve it and record `preset: build-hub`; the
  known-preset list `init` prints on a typo names `build-hub` and `firm-ops`
  only. Five types join the six, eleven in all: `capability` (`cap-`), `actor`
  (`act-`), `use-case` (`uc-`; `trigger: human | scheduled | event | external`,
  required), `system` (`sys-`; `owner`) and `api` (`api-`; `kind` and `status`
  required, and a required `provider` edge to a component so `check` names an
  interface nobody owns — `add` still captures without it). `component` gains
  `owner` (optional text in slug form), `lifecycle` (`experimental | production
  | deprecated`) and `tier` (`tier-1 | tier-2 | tier-3`); `requirement` gains
  `enforcement` (`ui | backend | database | external | review`). The stored
  edges, each named by its predicate and read as a verb: a use case is
  *performed by* an `actor`, *belongs to* a `capability` and is *served by*
  components (`served_by`, many, inverse `serves`); a requirement is *placed in* `capabilities`,
  *governs* `use_cases` and is *realized in* `realized_in`; a component is *part
  of* a `system`, *lives in* a `repo` and *consumes* apis (`consumes`, inverse
  `consumed_by`); an api is *provided by* its `provider`. Every inverse is
  computed at read time (`impact <cmp> --reverse --predicate served_by` is what
  breaks for users when a component dies; `--predicate consumes` on an api is
  its consumers). `component.kind` keeps `external`: a system is a group of
  components with one owner, and a vendor has APIs, not components we can name,
  so it stays an external component and its API's `provider` points at it.

  **Migration.** `khub upgrade` on a `build-lite` workspace resolves the alias,
  replaces `.khub/*` from the new preset (an edited layer file is kept as
  `<name>.bak`), restamps `preset: build-hub` in `config.yaml` and reports the
  resolved name as `preset` in `--format json`, scaffolds the five new type
  directories and templates and no new singleton (there is none), and reports
  no new findings: `owner` is optional, and the one required edge, `provider`,
  sits on a type that has no entities yet. A workspace on the old seventeen-type
  `build-hub` has no automatic path. Its nested `knowledge/{product,architecture}`
  files move to the flat layout by hand (`prd.md` and `arc42.md` up to
  `knowledge/`; decisions, components, capabilities and requirements into their
  flat directories), and the types the new preset does not declare — `domain`,
  `entity`, `boundary`, `quality-attribute`, `contract`, `baseline`, `pdr`,
  `roadmap`, `glossary`, `erd` — become invisible: the scanner never visits
  their directories and an edge from a surviving entity to one of them dangles.
  Two findings do fire until the move is finished: their retired templates
  under `.khub/templates/` are `stray_templates`, and a file of a surviving
  type still sitting in the nested tree is `misplaced`; delete the former,
  move the latter. Move what they held into the homes
  `docs/build-hub-preset.md` names (roadmap and glossary into `prd`, erd into
  `arc42`, pdr into `adr`, boundary and quality-attribute into a `requirement`
  with `kind: constraint` or `non-functional`) or carry their type blocks in
  your workspace's own `ontology.yaml` and `storage.yaml`. Every fixture that
  initialises a build preset was re-recorded: `case.yaml` files say `build-hub`
  where they said `build-lite`, the tree manifests gain the five templates
  (a manifest lists files, and an empty type directory is not one), and
  `schema`, `status`, `init`'s known-preset list
  and error output name the eleven types.

  For kb: `khub init build-lite . --force` on a corpus kb 0.14.0 wrote still
  graduates it — the alias resolves, the six types kb ships keep their ids,
  paths and predicates, none of the five new types has entities, and `check` is
  clean on the result.

- **The delivery layer is gone from both build presets.** build-lite 0.3.0 drops
  `feature-spec`, and with it `specs/` and the `requirements` predicate; build-hub
  0.5.0 drops `feature-spec`, `test-spec` and `work-package`. What is in flight
  belongs to the framework that runs the build (SDD or its like), which already
  owns `specs/`; khub records what must hold and why, and two tools writing one
  directory is one too many. kb 0.14.0 made the same cut, so build-lite is back
  at parity with it. An external spec points *in* through its own frontmatter
  (`requirements: [req-…]`, `decisions: [ad-…]`, `components: [cmp-…]`); khub
  neither scans it nor resolves those ids. `requirement.realized_in` is the one
  stored implementation record.

  **Migration.** `khub upgrade` replaces `.khub/` from the new preset (an edited
  layer file is kept in `<name>.bak`). With the types gone the scanner never
  visits `specs/`, so the files stay on disk and no finding mentions them — not
  even `stray`, which only speaks for a layout the schema still declares. Move
  them to the spec framework's directory, or keep the old type blocks in your
  workspace's own `ontology.yaml` and `storage.yaml`. `upgrade` also leaves the
  retired templates in place, and a template no type claims is a
  `stray_templates` finding that fails `check`: delete
  `.khub/templates/feature-spec.yaml` (build-hub: also `test-spec.yaml` and
  `work-package.yaml`) after upgrading. Every fixture that
  initialises a build preset was re-recorded: the tree manifests lose the
  delivery templates, and `schema`, `status` and error output list one type
  fewer in build-lite and three fewer in build-hub; three cases that exercised
  `feature-spec` now exercise `requirement.realized_in` instead.

### Added

- **`khub serve` — a read-only HTTP view of the workspace graph on `127.0.0.1`.**
  The server rebuilds from the live tree on every request, so it can never answer
  from a stale graph; the page fetches once on load, and a reload shows the
  current tree. Three views over one workspace: **Schema** (the ontology — one
  node per declared type, one edge per declared relation, derived inverses and
  the four base predicates hidden by default, declared-but-unused relations
  dimmed), **Graph** (entities, three zoom levels) and **List** (sortable rows,
  with ids as selectable text). Clicking a type in Schema inspects it rather than
  jumping to instances. The page never writes: it composes `khub link` /
  `khub unlink` commands as text to copy, so every mutation stays on khub's
  validated path with its refusals and exit codes intact.

  Read-only is structural, not policy — the guard rejects every method but GET
  and HEAD before routing, so a write endpoint cannot appear by accident.
  **Host-header validation is the load-bearing guard**, not the loopback bind:
  DNS rebinding re-resolves an attacker domain to `127.0.0.1`, defeating both the
  bind and same-origin, but the request still announces the attacker hostname in
  `Host`. No CORS header is ever set, and `frame-ancestors` is declared
  explicitly because it does not fall back to `default-src`.

  Refuses to start without a TTY (`TTY_COMPATIBLE=1` is the documented escape),
  so an accidental invocation by an agent is an immediate refusal rather than a
  hang. `--port` defaults to 7777. `viz` is unchanged and stays the static
  artifact you share or print; both now call one shared read path and colour a
  type identically.

- `/api/schema` carries the ontology as a graph (`introspect.EdgesView`), and
  `/api/type/{name}` returns what `khub schema show <type>` prints, so the
  browser view and the CLI cannot disagree about the schema.

### Security

- **Fixed a stored XSS in `viz`.** Its HTML inlines the graph JSON inside a
  script element, and an HTML parser ends that element at the first `</script`
  in the text — before any JavaScript runs. Once node records began carrying the
  entity `title`, a title of `</script><img src=x onerror=alert(1)>` broke out
  and executed for anyone opening the shared file. Now escaped as a JSON unicode
  escape, so the parsed value is byte-identical, with a regression test pinning
  both containment and round-trip.

### Changed

- Serialize existing-workspace writes, preserve file modes during atomic publication,
  and reject unsafe storage paths, symlinks, overlapping ownership and incomplete scans.
  `init` and `upgrade` run their wire, skill and index tails under the same lock, and
  concurrent first writers retry the lock-file open on a transient `ENOENT`.
- Share bounded schema-pattern validation and resolved relation identity across
  mutation, integrity, queries and browser navigation.
- Add transactional upgrade preview (`--dry-run`), rollback journals and additive
  `dry_run` / `removed_types` JSON fields. The candidate copy prunes vendored
  directories and skips non-regular files.
- Add ordered multi-ID `get`; keep single-ID output unchanged and refuse raw batches.
- Emit plain help on pipes (the Rich terminal help is pinned on a pty); bound cycle
  reports to one witness per component.
- Batch search indexing and git-date lookup; cache inverse edges and collection reads
  within each operation; read each type through one `os.Root` scoped to its directory
  (`query` at 2000 entities from 157 to 96 ms). No persisted index.
- `check` reads `.json`/`.yaml` only inside declared storage trees when hunting
  `misplaced` entities; a root-level data file whose `type` names a declared type is
  no longer reported.

See [audit release notes](docs/architecture-audit-release-notes.md) for contract
changes, recovery limits and validation commands.

## [0.23.0] — 2026-09-02

The `-NNN-` ordinal is gone from minted ids and every refused call exits 2. Both
change the corpus and the contract; every existing corpus needs the rename in
Migration below, and every fixture that pinned an ordinal id or an exit 1 on a
refusal was re-recorded.

### BREAKING

- **`khub add` no longer numbers ids.** An id is `<prefix>-<YYYY-MM-DD>-<slug>`,
  with the prefix and the date each declared per type in `storage.yaml`
  (`id_prefix`, and the new `id_date: true|false`, default false) and each
  optional; the slug is the slugified `name`, else `title`. Shipped shapes:
  build-lite dates `adr` (`ad-2026-01-15-use-postgres`) and mints `req-`, `cmp-`,
  `rp-`, `fs-` plus the title; build-hub dates `adr` and `pdr` and mints the rest
  undated; firm-ops mints bare slugs.

  The ordinal was `max(existing) + 1` over a directory scan — a read-modify-write,
  and it raced. Two branches, two worktrees or two agents each saw `ad-003` as the
  highest and each minted `ad-004-<a different slug>`; the *filenames* differed,
  so git merged both cleanly, `add` never saw a collision and `check` reported
  nothing, while the skill was telling agents to write `ad-004` in prose as the
  short handle. Deleting the highest-numbered entity also freed its number for
  reuse. Minting is now a pure function of the schema, the type, the frontmatter
  and the title: it reads no siblings, so there is nothing to race on. The same
  title mints the same id twice, which `add` refuses (exit 2, `slug_taken`, naming
  `--id`), and which git surfaces as an add/add conflict on one filename rather
  than two files that quietly coexist.

  Only decisions carry a date, because only a decision legitimately recurs under
  one title — "use Postgres" is decided, superseded and revisited, which is what
  `supersedes` is for. The other types are registries of what currently holds,
  where a repeated title *is* a duplicate. The date is the day the id was minted
  (an explicit `--created` on the `add` dates it) and stays that; nothing checks
  it against `created`, which `edit` can rewrite.

  Three fallbacks went with the ordinal, each now a refusal that names the way
  out: a type with neither `name` nor `title` (`no_slug_source` — the type-name
  fallback would mint one id per type without a number to tell them apart), a
  by-value `id_prefix` whose deciding attribute is unset (`id_prefix_undecided`,
  `needs --kind <…>`), and a minted collision (nothing is ever suffixed —
  `acme-2` is gone, minted or explicit). `--id` is unchanged: slugified, written
  as given, and the documented answer to every one of the three.

- **`validate` holds every non-singleton entity to its type's id scheme.** Three
  arms, one finding per slug on field `id`: the prefix the type mints (and, for a
  by-value prefix, the one its deciding attribute chose), the date when `id_date`,
  and the retired `NNN-` ordinal — rejected with a message naming `git mv`, unless
  the title itself starts with those digits (`cmp-404-handling`). Types declaring
  no scheme used to be exempt; they are not any more, so an unmigrated corpus
  fails the gate rather than drifting. The bare `NNN-slug` leniency for "minted
  before `kind` was set" is gone with the fallback that produced it. `khub schema
  show` gains `id_prefix`, `id_date` and the rendered `id_shape`
  (`ad-YYYY-MM-DD-slug`; `null` on a singleton) — the same string every `id`
  finding quotes — and titles a minting type `adr (file · ids ad-YYYY-MM-DD-slug)`.
  `id_prefix` or `id_date` on a singleton is a schema error: its id is its type
  name, so it mints nothing.

- **`requirement` mints one literal `req-`** in build-lite and build-hub, replacing
  the three derived from `kind` (`fr-`, `cst-`, `br-`). `kind` keeps its values and
  stays required; build-lite's gains `non-functional`. The cost is real: the id
  gate can no longer catch a requirement labelled with the wrong `kind`. What it
  buys is that `kind` became an ordinary field — `khub edit <id> kind constraint`
  now works, where before it made the id wrong and the only fix was
  remove-and-re-add — and `add requirement` no longer needs `--kind` to mint.

- **build-lite gains `repo` as a type** (`knowledge/repos/`, `rp-slug`; `repo`
  matching `^[a-z0-9._-]+(/[a-z0-9._-]+)+$` and `status: active | archived`, both
  required) and `component.repo` becomes an edge to it instead of a text
  attribute, so a component cannot claim a codebase nobody registered.
  build-hub's `repo.repo` pattern widens to the same nested-group form.

- **firm-ops requires the slug source on every type**: `title: { required: true }`
  on `project`, `meeting`, `fragment`, `case-study` and `partnership` (the other
  four already required `name` or `title`). With no ordinal to fall back on, an
  untitled entity cannot be minted, so the schema says so up front.

- **Every refused call exits 2.** A `Located` failure — the call was malformed, or
  would have written something the schema forbids — renders as before (one line
  on stderr, or the `{"error": {"code", "message"}}` envelope under the JSON gate)
  and exits 2 instead of 1, including the text-mode `remove` refusal. Exit 1 is
  now reserved for a gate that ran and failed (`validate`, `check`), where the
  workspace is what is wrong rather than the call; usage errors stay 2. An agent
  reads the code as what to do next: on 2 correct the call and retry, nothing
  was written; on 1 fix the workspace.

- **The build-lite and build-hub `prd` and `arc42` templates take the section
  names a reader outside khub already knows** (ported from kb 0.14.0). Heading
  matching is a case-sensitive prefix and order is part of the contract, so a
  document written against the earlier template fails `body_shape` after
  `khub upgrade` until its headings are renamed — nothing else about the corpus
  moves. `arc42` follows the arc42 spine (docs.arc42.org), with four optional
  appendices after `Glossary`:

  | before | now |
  |---|---|
  | `Context and scope` | `Context and Scope` |
  | `Solution strategy` | `Solution Strategy` |
  | `Building blocks` / `Building block view` | `Building Block View` — asks for one mermaid block (a gap, not an error) |
  | `Data model` (build-lite) | *gone* — fold into `Crosscutting Concepts` (arc42 tip 8-7 puts the domain data model there) |
  | `Crosscutting concepts` | `Crosscutting Concepts` |
  | `Decisions` / `Architecture decisions` | `Architecture Decisions` |
  | `Risks and technical debt` | `Risks and Technical Debt` |
  | `Introduction and goals`, `Constraints`, `Runtime view`, `Deployment view`, `Quality requirements`, `Glossary` (build-hub) | `Introduction and Goals`, `Architecture Constraints`, `Runtime View`, `Deployment View`, `Quality Requirements`, `Glossary` — still required in build-hub; optional in build-lite, where they are new |

  `prd` orders for the reader and stops colliding with the ontology: `Glossary`
  sits before `Features`, and the capability section is `Features` rather than
  `Functional requirements` — `requirement` is already a type with
  `kind: functional`.

  | before | now |
  |---|---|
  | `Target user` | `Target Users` |
  | `Functional requirements` | `Features` |
  | `Non-goals` | `Non-Goals` |
  | `Success metrics` | `Success Metrics` |
  | `Glossary` (build-lite) | still required, moved before `Features`; in build-hub an optional pointer at the glossary singleton |
  | `Roadmap` (build-lite) | now `optional: true`; in build-hub an optional pointer at the roadmap singleton |

  Added, all `optional: true`: `Document Purpose`, `Deferred`, `Alternatives &
  Recommendation`, `Open Questions`, `Assumptions Index`, `Grounding Evidence`
  on `prd`; `Deferred Decisions`, `Open Questions`, `Assumptions Index`,
  `Grounding Evidence` on `arc42`. `adr` gains optional `Alternatives` and
  `Prevents`, word minimums on its three original headings and a
  `forbidden_text` on hedging inside `Decision` (`tbd`, `we should consider`).
  build-lite's `requirement`, `component` and `repo` and build-hub's `component`
  ship a template for the first time — `requirement` declares `sections: []`,
  the other three only optional headings, so no existing body owes anything;
  each carries a top-level `hint` and review lenses, and every shipped
  template's own scaffold satisfies its own rules. Every `NNN` in a hint is
  gone. Migration: `khub upgrade`, then rename the headings per the maps above;
  `khub validate arc42/arc42` and `khub validate prd/prd` name the first one
  still wrong, one at a time.

- Preset versions: build-lite 0.1.0 → 0.2.0, build-hub 0.3.0 → 0.4.0,
  firm-ops 0.1.0 → 0.2.0.

### Migration

`khub validate` reports every surviving `-NNN-` id as an `id` error, so a
corpus that has not been migrated fails the gate rather than drifting. There is
no `khub migrate-ids`: a renamer cannot fix prose references, and it cannot fix
external files whose frontmatter points in — both of which the docs actively
encourage. Three loops cover the three presets; run them from the workspace
root.

**firm-ops** strips the ordinal from every id. Folder-layout types (opportunity,
project, partnership) are directories, so the directory moves:

```bash
for p in opportunities projects partnerships; do
  for d in "$p"/[0-9][0-9][0-9]-*/; do
    [ -d "$d" ] || continue
    git mv "${d%/}" "$p/$(basename "$d" | sed 's/^[0-9]*-//')"
  done
done
for p in meetings transcripts fragments case-studies identity/team clients; do
  for f in "$p"/[0-9][0-9][0-9]-*.md; do
    [ -e "$f" ] || continue
    git mv "$f" "$p/$(basename "$f" | sed 's/^[0-9]*-//')"
  done
done
```

**Decisions** (build-lite `knowledge/decisions/ad-`, build-hub
`knowledge/architecture/decisions/ad-` and `knowledge/product/decisions/pd-`)
substitute the ordinal with the file's own `created` date. On a dated type an
unmigrated `ad-001-x` reports `slug carries no date — this type mints
ad-YYYY-MM-DD-slug`, not the `git mv` message, because the date arm runs before
the ordinal arm (kb's order); this loop fixes both in one move:

```bash
for f in knowledge/decisions/ad-[0-9][0-9][0-9]-*.md \
         knowledge/architecture/decisions/ad-[0-9][0-9][0-9]-*.md \
         knowledge/product/decisions/pd-[0-9][0-9][0-9]-*.md; do
  [ -e "$f" ] || continue
  d=$(sed -n 's/^created: //p' "$f" | head -1)
  git mv "$f" "$(dirname "$f")/$(basename "$f" | sed -E "s/^(ad|pd)-[0-9]+-/\1-$d-/")"
done
```

**Every other prefixed type** strips the ordinal, and requirements also rewrite
their three prefixes to one — the only move that changes the leading token:

```bash
for f in knowledge/components/cmp-*.md specs/fs-*.md \
         knowledge/product/capabilities/cap-*.md \
         knowledge/architecture/boundaries/bound-*.md \
         knowledge/architecture/quality-attributes/qa-*.md \
         knowledge/architecture/components/cmp-*.md \
         specs/feature-specs/fs-*.md specs/test-specs/ts-*.md specs/work-packages/wp-*.md; do
  [ -e "$f" ] || continue
  git mv "$f" "$(echo "$f" | sed -E 's#/([a-z]+)-[0-9]+-#/\1-#')"
done
for f in knowledge/requirements/{fr,cst,br}-[0-9][0-9][0-9]-*.md \
         knowledge/product/requirements/{fr,cst,br}-[0-9][0-9][0-9]-*.md; do
  [ -e "$f" ] || continue
  git mv "$f" "$(echo "$f" | sed -E 's#/(fr|cst|br)-[0-9]+-#/req-#')"
done
```

None of these fix references. After renaming, `khub check` names every edge that
no longer resolves — fix those with `khub link`/`khub unlink` (or `khub edit`),
run `khub reindex`, then grep your prose and any external frontmatter for the
old ids yourself. Two ids that differed only by ordinal (`fr-001-x` and
`cst-001-x`) collapse onto the same `req-x`; the second `git mv` refuses rather
than clobber, and you decide which title to change. build-lite workspaces also
need a `repo` entity per codebase and `component.repo` re-pointed at it
(`khub add repo --title … --repo org/name --status active`, then
`khub edit <component> repo rp-<slug>`); `khub upgrade` brings the schema in.

### Added

- **`khub upgrade`** — bring an existing workspace up to the khub on PATH.
  Deliberately not a re-init: `init` never writes over a `.khub/` file the
  workspace owns, and the tree and singleton passes read the workspace's own
  layer files, so a type or a section shipped in a new preset could never reach
  an existing workspace. `upgrade` replaces `.khub/{ontology,policy,storage}.yaml`
  and `.khub/templates/*.yaml` from the preset recorded in `.khub/config.yaml`
  (an edited file is copied to `<name>.bak` first; a file the workspace never
  had is created with no backup; an unchanged file is not reported), restamps
  the provenance `version`, re-reads the schema, scaffolds what the ontology
  gained, then re-installs the skills, re-wires the agent files and regenerates
  `index.md` — each tail non-fatal, reported as `*_error`. `--no-schema` keeps
  `.khub/` as it is and reports `schema_drift`; `--no-skill` and `--no-wire`
  skip their tails. Refuses outside a workspace, and in one whose config
  records no preset (`no_preset`). Ported from kb 0.14.0's `cmd_upgrade`.
- **`khub init` writes `index.md`.** The index is the cheapest read of the
  whole corpus, and a workspace that had never run `reindex` simply had none —
  an agent's first look found nothing. Written after the singletons, so it
  lists them; reported as `index` (`created`/`updated`/`unchanged`) in the JSON
  payload, or `index_error` with an `index skipped:` stderr note when the scan
  holds malformed files. A force re-init no longer reads it as a corpus seeded
  over.
- **Body-content vocabulary in templates.** A section may declare `optional`,
  `word_count: {min, max}`, `required_text` and `forbidden_text` (literals,
  case-insensitive, or `{pattern}`), and `code_blocks: [{lang, min, max}]`; a
  template may declare a top-level `hint` (leads the scaffold as a comment)
  and `lenses`. Bounds are non-negative whole numbers, `max` below `min` and a
  `code_blocks` rule with no bound are refused, and the reserved keys
  (`repeat`, `pattern`, `images`, `lists`, `tables`, `min_tokens`,
  `max_tokens`, `budget`) are refused rather than ignored — a template that
  half-works is worse than one that says no. Rules read prose only (comments
  and fences blanked), skip an empty section unless it holds a fenced block,
  and count each CJK character as a word. Ported from kb 0.14.0.
- **Lenses** — `{code, name, instruction, when, after, section}` review
  prompts a template declares and `validate <type>/<slug>` hands to whoever is
  reviewing the body; khub never answers one. `when` compares values as the
  scalars khub writes to disk, against the frontmatter with schema defaults
  resolved in (a `draft: false` nobody wrote still matches); `after` orders
  the list with a stable one-per-round Kahn sort so an edit moves only what it
  meant to move; a `when` field the type does not declare, a `section` the
  template does not declare, an unknown `after` code and a cycle are each
  `template_invalid`.
- **`validate` reports `gaps`, `body` and `lenses`.** The payload is
  `{count, errors, gaps, body, lenses}`: `errors` alone gate, body-rule
  findings land in `gaps`, and a single `type/slug` target of a templated md
  type also receives `body` (`{words, sections: [{heading, words}]}`) and the
  applicable `lenses` in template order (`null` / `[]` otherwise).
- **`check` reads bodies.** Each templated type's template is loaded once; one
  that does not parse is `template_invalid` against `<type>/*`, a body whose
  required headings are missing or out of order is `body_shape` — both fail
  the gate — and a body whose prose does not satisfy a section rule is `thin`,
  informational under `--strict` too: every rule a template gained would
  otherwise turn a green corpus red on upgrade, which is the one thing that
  would stop anyone from declaring a rule at all.

### Changed

- **`validate`'s summary line** is `Validated N entities; E errors, G gaps`
  (the `; 0 errors` short form is gone), and a gap prints with a `-` marker:
  `<id>: - body: '## Context' 2 words of prose, at least 50 asked for`.
- **`check`'s JSON** gains `template_invalid` and `body_shape` after
  `missing_templates`, and `thin` last, after `strict` — the one bucket that
  never affects `passed`. Text prints the two errors after the
  declared-template lines and `thin <id>: <reason>` last (`(informational)` on
  the passing path).
- **`search` drops HTML comments before indexing; fenced code stays.** A
  scaffold's hint comments are the template's words, not the author's, so
  every freshly added entity was a strong hit for whatever its own hints said
  (`search forecloses` returned every new ADR). A mermaid block names the
  components and a bash block names the command, which is what search is for.
  Comments are removed, not blanked, so snippets stay readable.
- **`khub install-skills` replaces each skill directory** rather than
  overlaying it: a file under `.<host>/skills/<skill>/` that khub no longer
  ships is reported `removed` and deleted (a `--dry-run` reports it and deletes
  nothing), and a directory that empties is pruned. Previously a release that
  renamed or dropped a file left the old copy beside the new one for the agent
  to read both.

### Fixed

- **A `##` inside `<!-- -->` is not a heading.** Heading discovery read
  comment-masked prose as structure, so a required heading present only inside
  a comment satisfied the contract and a commented-out one was never reported
  missing. An unterminated `<!--` masks to the end of the document.
- **Fence pairing follows CommonMark.** A closing fence repeats the opening
  character at least as many times and carries no info string, may be indented
  up to three spaces, a backtick fence's info string may not contain a
  backtick, and an unterminated fence runs to the end. A heading inside a
  four-backtick fence holding a three-backtick sample no longer counts as
  structure.
- **Heading numbering is stripped only when a `.` or `)` follows it.**
  `## 2026 goals` keeps its digits, so a template declaring that heading can
  be satisfied by a body containing it verbatim.
- **`##` may be indented up to three spaces**, as CommonMark allows.

## Earlier releases

Releases 0.1.0 through 0.22.1 (2026-07-07 to 2026-08-30) built the engine,
the presets, the agent skills, the parity fixtures and the Go rewrite that
replaced the original Python implementation at 0.19.0. Their individual
entries live in this repository's git history.
