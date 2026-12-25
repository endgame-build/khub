# khub CLI

The CLI is a thin, schema-introspecting adapter over the core library's verbs (create, get, update, delete, link, query). It hardcodes no per-type knowledge; it reads the active schema at runtime. Commands emit JSON on a pipe and Rich output on a TTY; help follows the same gate, preserving section order without box drawing when piped. The agent skill maps intent onto these same commands. An MCP host with no shell reaches the read commands through [`khub mcp`](#mcp-server).

> **Three CLI docs.** This page is the hand-written contract — JSON output shapes, exit codes, and the schema-driven `--<field>` options. The mechanical flag surface (every command with its declared flags and defaults) is generated from the Cobra app into [`cli-reference.md`](./cli-reference.md) and checked for drift in CI. The generated page cannot see the dynamic `--<field>` options on `add`/`edit`/`query` — those live here. The rules every command's output follows (when stdout is JSON, exit codes, the refusal envelope) are in [`cli-output-contract.md`](./cli-output-contract.md).

## Global options

| Option | Meaning |
|---|---|
| `-C, --workspace <path>` | Operate on this workspace instead of the working directory. Default: the nearest `.khub/` above the working directory. Given a path, khub resolves the nearest `.khub/` at or above it. |
| `--format <json\|table>` | Output shape. Default: table on a TTY, json otherwise — for **reads and writes alike**. Some commands add `ids`, `raw`, or `tree`. The operator commands (`reindex`, `viz`, `serve`, `backfill`, `wire`, `completion`) print prose or a script and take no `--format`, and `mcp` speaks JSON-RPC. `layout migrate` names its storage format `--to-format`, since `--format` is the report's. |
| `--version` | Print the khub version and exit. |
| `--help` | Show help. |

`-C/--workspace` and `--version` are parsed before the command name — put them first (`khub -C <path> <command>`), the git convention. `--format` and the other per-command options follow the command as usual.

Read commands include drafts (`status: draft`) in scope and surface each entity's `orphan`/`stale` flag by default. A `status` outside `draft | stable | deprecated` is kept as written and, as OKF 0.3 §5.4 reads it, is not current: it counts as a draft wherever a draft does (`draft: true` in rows, outside `check`'s active set; `query --status <value>` matches it as written), and validate reports it. A type may narrow `status` to some of those values but never add its own (see [The base block](schema.md#the-base-block-is-embedded-not-copied)); `--active`/`--draft` and `--orphan`/`--stale` narrow the set. An entity of a type declaring `orphan: true` never carries the flag.

### khub never prompts

Every input is a flag or an argument; a missing one is a usage error (exit 2), never a question. khub shipped an interactive wizard through 0.8.0 — `init` picked a preset, `add`/`edit` walked the schema — behind a gate that switched it off for agents, pipes, and CI. The gate meant the wizard was dead weight on every agent invocation, which is the invocation khub is built for, so 0.9.0 removed both it and the `--agent` flag that disabled it. Output still adapts to the reader: a Rich table on a TTY, JSON on a pipe or under `--format json`.

### Failures

Every refused call renders one line on stderr and exits 2: the call was
malformed, or would have written something the schema forbids, and nothing was
written — correct it and retry. Under `--format json` the failure is a JSON
document instead — `{"error": {"code", "message"}}`, plus `field`, `expected`,
`suggestion` and `losses` when the refusal has them — so an agent that asked for
machine output never has to parse prose. `suggestion` is the nearest valid
value (an enum member, a declared field, type or relation, an existing id),
present only when one is close. The envelope, the codes that carry each key,
and the stdout, stderr and exit-code rules every command follows are in
[`cli-output-contract.md`](./cli-output-contract.md). A usage error (an unknown
flag, a missing argument) is also exit 2 and stays plain text. Exit 1 is reserved for a
gate that ran and failed (`validate`, `check`, `reindex --check`, `doctor`, `schema conform`): there the workspace, or for `schema conform` the envelope it judged, is what is
wrong, not the call, and the report names what to fix.

A workspace whose `.khub/config.yaml` is gone refuses every command that reads
it (`config_missing`, exit 2). `khub init <preset> . --force` recreates it: a
re-run recreates only missing files and keeps the schema and entities.

A workspace whose `.khub/ontology.yaml` is still in khub's own vocabulary, as
`khub init` wrote it before 0.36.0, refuses every command but `khub upgrade`
and `khub init --force` (`schema_needs_upgrade`, exit 2). `khub upgrade`
converts the file to an [Ossie ontology](schema.md#authoring-a-type), and
`khub upgrade --no-schema` does so for a workspace that declares types of its
own. That refusal comes first, also when a type of the file redeclares
`status` outside the OKF lifecycle, which the upgrade then renames. `khub init
<preset> . --force` still recreates a missing file there, such as
`config.yaml`, which the upgrade needs.

### JSON record shape

Every JSON record that identifies an entity carries the qualified `id` = `"type/slug"` plus separate `type` and `slug` keys, uniform across `query`, `search`, `retrieve`, `add`, `get`, `edit`, `link`, `unlink`, `remove`, `verify`, `review`, `neighbors`, `impact`, `history`, `stale`, `recent`, and the `validate`/`check` error rows. Writes obey the same output gate as reads: JSON on a pipe or under `--format json`, prose only on a TTY. For example, `khub get initech-pov --format json` emits `{"id": "opportunity/initech-pov", "type": "opportunity", "slug": "initech-pov", …}`. (`check`'s `orphans` are qualified `type/slug`; `strays` are file paths, `path` or `path#slug`.) `query`, `get`, `search`, `retrieve` and `neighbors` records end with `trust`, the entity's review tier (see [Trust](#trust)). Records that a caller may write back from also carry `revision` (see [Guarded writes](#guarded-writes---if-revision)). A frontmatter float with no digits (`.inf`, `-.inf`, `.nan`, which JSON cannot spell) is carried as a string of that YAML literal, so every `--format json` document stays parseable.

## Validation and open schema

khub validates the **schema-declared subset** of an entity and leaves everything else alone:

1. **Declared fields are enforced.** Any present field the schema knows is checked against its type, enum, pattern, and cardinality. A malformed value, or a relation to a non-existent target, is rejected on write.
2. **`required` is a completeness gate.** A missing required field or relation does not reject the write; the entity is still saved, active by default. Capture is never blocked. `check` enforces required-completeness over the `active` subgraph and reports an active-but-incomplete entity.
3. **Extensions are free.** Any key the schema does not declare is accepted with any value, validated against nothing, and preserved verbatim on round-trip. A name the schema declares as [former](#renaming-fields-relations-and-values) is the exception.
4. **`--strict` closes the schema.** `validate --strict` (and `add`/`edit --strict`) rejects unknown keys, for when a closed contract is wanted. It reads inside an object field that declares its keys, at any depth and inside lists, and names the key by its path (`addr.zip`). An object field that declares no keys stays open. A key that starts with `x-` is an OKF extension key (§4.1) and passes `--strict` at every depth, as `x-khub-lenses` does. `add` and `edit` judge the fields of the call, never what the entity already holds, and no field they take can hold an object (`value_shape`). Run `validate --strict` in CI: by rule 3 a typo'd field name is captured silently, and without `--strict` no gate fails on it. `check` lists it under [`undeclared_keys`](#reading-check-output) and passes. Both follow one rule, so `--strict` rejects exactly the keys `check` lists there.
5. **Templated types hold their body shape; their body content is reported, never gated.** When a type reads a template (`.khub/templates/<stem>.yaml` — the storage `template:` name, or the type's own name), `validate` requires the template's non-optional section headings in every instance body as an ordered subsequence (extras allowed) — a `body` **error** (`body_shape`), never blocking a write — and evaluates each section's rules (`word_count`, `required_text`, `forbidden_text`, `code_blocks`): every violation is a `body` **gap** (`body_rule`), reported but never failing the gate, `--strict` included. A template that does not parse is one `template` error against the type (`<type>/*`), and that type's bodies go unjudged. `check` reports the same three: `template_invalid` and `body_shape` fail it, `body_rule` lands in the informational `thin` list. `check` additionally reports a `required: true` singleton whose file is absent. See "Body templates" below.

### Write semantics

The write verbs (`add`, `edit`, `link`, `unlink`, `remove`) reject malformed input before touching a file.

Every write that changes an entity's content stamps OKF `generated: {by, at}`, the last writer and when. Content is what `rev` hashes (see [Trust](#trust)): the body, the declared domain attributes and `status`, and the relations. `add` always stamps. `edit`, `link` and `unlink` stamp only when that content moved. An edit of bookkeeping alone (`tags`, `aliases`, `stale_after`, an undeclared key) writes the file and bumps `updated` but stamps nothing, and an edit or a `link`/`unlink` that changes nothing writes nothing at all; `remove` leaves nothing to stamp. `at` is the clock in ISO 8601 UTC (`2026-01-15T10:00:00Z`), while `created` and `updated` are the local civil date. `by` is the first of `--by <actor>`, `KHUB_ACTOR`, `agent/claude-code` when `CLAUDECODE` is set, and `khub/<version>` (such as `khub/0.38.0`, the `<producer>/<version>` form OKF §7 gives a tool). khub never reads a person out of git identity, because an agent running in someone's shell would be stamped as them. `backfill`, `reindex` and `upgrade` repair and never stamp. `author` stays the creator and is written only when given. Existing entities are not backfilled with a `generated` they never had. `KHUB_PARITY_NOW` pins the clock to a date (`2026-01-15`, local midnight) or an offset datetime; any other value refuses every command (`clock_pin_invalid`, exit 2).

A schema field named like one of `add`'s or `edit`'s own flags (`by`, `id`, `body`, `format`, …) cannot be set with `--<field> <value>`, because the command reads the flag first. Only that flag form is ambiguous: the positional form `khub edit <id> <field> <value>` sets the field. The collision is a schema defect `check` and `validate` report (`flag_shadowed`), and it blocks no write. Only a write that passes such a flag for a type declaring the field refuses (`flag_shadowed`, exit 2), because the value would silently go to the flag; the message names both meanings, the rename, and the positional form. Meanwhile `KHUB_ACTOR` names the writer in place of `--by`.

All existing-workspace mutation paths acquire `.khub/generated/locks/workspace.lock` before the scan and hold it through validation and publication. The file is a stable lock identity: do not delete lock files while a process may hold them. Reads and dry runs create no lock. Writes use unique exclusive sibling temporaries, sync the file and parent directory, preserve an existing file's permissions, honor umask for a new file, and publish a new entity exclusively so a concurrent winner is never overwritten. An error after publication reports that durability is uncertain and tells the caller to inspect before retrying.

Schema storage paths must be workspace-relative, normalized, outside `.khub`, and non-overlapping: folder layouts own their subtree. Storage roots, entity paths, and control paths refuse symlinks, and on Windows every reparse point the same way (`unsafe_path`): a junction, and a cloud placeholder such as OneDrive Files On-Demand, so a workspace cannot live in a OneDrive-synced folder. A missing storage path means an empty type; permission errors, wrong-shaped files/directories, and other scan failures propagate instead of producing a partial clean result.

- **A comma-list on a single-valued relation is rejected**: pass one target; a many-valued relation takes the list.
- **An ambiguous bare target is rejected**: when a slug names entities of two types, qualify it as `type/slug`.
- **A target named by alias is stored as the real slug.** `add`/`edit` relation values and `link`/`unlink` targets resolve through `aliases` once the slug lookups miss, and the write stores the owner's slug (qualified when the bare slug would be ambiguous), so no edge on disk depends on another file's aliases. A value on disk still resolves by slug only: a hand-written alias there dangles, and `check` reports it.
- **A slug that is already another entity's alias is rejected** (`alias_taken`): creating it would record the same thing twice. The refusal names the owner; pass `--id` for a different slug.
- **A `name` or `title` that another entity of the type already holds is rejected without `--id`** (`name_taken`), whether that entity holds it as its `name`, its `title` or an alias, and whether either is a draft. The refusal names the entity: edit it, or pass `--id <slug>` if the new one is a different thing. With `--id`, `add` writes the entity and prints `note: '<name>' already names <type>/<slug>; …` on stderr, on a dry run too. Names compare as aliases do in a [lookup](#lookup) (surrounding spaces, case and Unicode composition make no difference), and a run of white space reads as one space; nothing else is alike. Another type may use the name. A type whose ids carry a date (`id_date`) records things that recur under one title, so its names never collide. The slug and alias refusals come first. The new entity's own `aliases` are not compared, and neither `edit` nor `import` refuses a name: `check` lists what they leave under `shared_names`.
- **Malformed dates and booleans are rejected** on write (a non-ISO date, a non-boolean for a `bool` field).
- **A former name is rejected** (`field_renamed`) when the schema declares a [rename](#renaming-fields-relations-and-values) of the field or relation. The refusal gives the current name. `edit` with the current name also drops a former one the entity still holds, and `link` and `unlink` move the edges under it first. `unlink` removes an edge stored under both names from each.
- **A self-link is rejected**: an entity cannot link to itself.
- **Without `--id`**, the id is minted from `name`, then `title`, in the type's scheme (`<prefix>-<YYYY-MM-DD>-<slug>`, each part optional per type — `khub schema show <type>` prints it as `id_shape`; see [Ids](schema.md#ids-id_prefix-id_date-id_ordinal-in-storage)). Minting reads no siblings, so it never races across branches. A type with neither `name` nor `title` **refuses** (`no_slug_source`): there is no type-name fallback any more, so **pass `--id` for a type you do not title.** A by-value `id_prefix` whose deciding attribute is unset refuses too (`id_prefix_undecided`, naming the flag).
- **A slug already taken is rejected, minted or explicit** — nothing is ever auto-suffixed. The same title mints the same id, so the refusal names the way out: `pass --id <slug> to name this one differently`.
- **An over-long slug is rejected.**
- **A Windows device name is rejected as a file or folder name, on every platform** (`invalid_slug`): when the final name a file- or folder-layout entity would be written under — after the id prefix and date — is `con`, `prn`, `aux`, `nul`, `conin$`, `conout$`, `com0`–`com9`, `com¹`–`com³`, `lpt0`–`lpt9` or `lpt¹`–`lpt³`, `add` refuses and writes nothing, so a workspace written anywhere still checks out on Windows. The test ignores case, trailing spaces and everything from the first dot, as Windows does, so `CON`, `con` with a trailing space, and `con.txt` are all refused. `req-con` and `ad-2026-01-15-con` are fine. A minted one names the way out (`pass --id <slug> to name this one differently`). A collection row is not a file, so its slug is never refused for this. The same names are refused in a schema's storage paths (`invalid_schema`), including a type stored under its own name, so no folder, singleton or collection file can carry one. An entity file or folder already carrying one, named by hand, is a `validate` error that names the fix: `git mv` it to another name, then fix references to it.

**`--dry-run` previews any of the five.** A dry run runs every check the write runs, in the same order: the `--if-revision` check (see [Guarded writes](#guarded-writes---if-revision)), the schema and value checks, referential integrity, the slug, alias, name and singleton gates, the inbound-edge guard on `remove`, a collection's fresh read and re-render, the storage path refusals (`unsafe_path`, `path_ignored`, a file already where a new one must go, a file where a directory must go), and the lock path's (a `.khub/generated/locks` that is a symlink or runs through a file), each with the write's own error. It refuses where the write would, with the same code and exit code, so exit 0 means the write would succeed as far as khub can tell; only a filesystem failure at publication (permissions, a full disk, a concurrent writer) can still differ. It takes no lock, stamps nothing and writes nothing: no entity, no collection, no `.khub/generated/`, no `index.md`, no session record, and it prints no write warnings. On success it prints one preview shape: the record the write would print, then `changed` (whether the write would move a byte on disk; `link` and `unlink` already carry it in place) and `"dry_run": true`. `remove` adds `inbound` before them: `[{id, predicate}]`, the edges that resolve to the entity and that a `--force` would leave dangling (empty when none; without `--force` the dry run refuses on them as the write does). `add` and `remove` always report `changed: true`; an `edit` that sets what is stored reports `false`, because that edit writes nothing. Text reads `Would create <type> '<slug>' (<state>)` under the path, `Would update <type> '<slug>'` or `No change to <type> '<slug>'`, `Would link …`, `Would unlink …`, `Would remove <type> '<slug>'` (then `Would leave N inbound edge(s) dangling:` and one `  <type>/<slug> --<predicate>-->` per edge), or the write's own no-op line. `--dry-run` on `add` and `edit` is an option, so it wins over a schema field named `dry_run` as `--draft` and `--strict` do; set that field with `--dry_run <value>` or positionally.

`link` and `unlink` are idempotent and report the no-op rather than pretend to act:

- `link <id> <pred> <target>` when the edge already exists prints `Edge already present` (exit 0).
- `unlink <id> <pred> <target>` when there is no such edge prints `No edge <pred> -> <target> on <slug>` (exit 0).

A single malformed entity file (a broken frontmatter fence, unparseable YAML, JSON nested more than 10,000 levels deep) does not stop the read commands. `validate` reports it as an error and `check` reports it as a `malformed` entry (text and JSON), and the rest of the workspace still resolves.

### Guarded writes: `--if-revision`

Two writers may read one entity and then both write it. The workspace lock runs the two writes one after the other, so the second replaces the first without seeing it. `--if-revision <token>` on `edit`, `link`, `unlink`, `remove` and `verify` prevents that: the write happens only while the entity is still at the revision the caller read. Without the flag a write goes through whatever has changed, and khub never adds the flag itself.

**The token** is `revision`, the first 12 hex digits of a SHA-256 over the entity as stored: the bytes of its file, or for a collection row the text `get --format raw` prints for that row. A change to any byte of the file moves it, tags, aliases and a recorded review included. A change to one collection row leaves every other row's `revision` as it was. A row's token covers its keys and values, so a hand edit of only a YAML comment or the spacing in a row does not move it; a guarded edit keeps such a comment where an edit without the flag would. A folder-layout entity's token covers its `_index` file and no attachment beside it, though `remove` deletes the whole folder. `revision` is not `rev`, which covers the content alone and says whether a review still stands (see [Trust](#trust)).

| Where `revision` appears | |
|---|---|
| `get`, `retrieve`, and the `results` of `query --receipt` and `run --receipt` | before `trust` |
| `add`, `edit`, `link`, `unlink`, `verify` | the revision the write left, so the caller's next guarded write needs no read in between |
| `edit`, `link` and `unlink` with `--dry-run` | the stored revision, the one to pass to the real call |
| the [MCP tools](#mcp-server) `khub_get`, `khub_retrieve`, `khub_query` and `khub_run` | as in the command each runs |

`search` rows and `query` rows without `--receipt` carry none. A search hit is a ranked guess with a snippet, so a caller reads the entity with `get` before it replaces anything, and that read returns the token. `add --dry-run` and `remove` leave nothing stored to name.

**The check** runs under the workspace lock, on the same read of the file that the write is built from, so no other khub write can come between them. It runs as soon as the id resolves, ahead of the checks on fields, relations and inbound edges. A mismatch refuses with `concurrent_modification` (exit 2) and writes nothing. `expected` holds the current revision, and the message names the next call: read the entity again, then retry with the revision that read returns. `--dry-run` refuses the same way. An empty token (`--if-revision ""`, as an unset shell variable gives) matches no entity and refuses. An entity another writer removed no longer resolves, so the call refuses with `lookup_error` as any unknown id does. The lock binds khub processes only, so an editor saving the file during the write is not seen.

**After its own write**, a caller's old token refuses, since the write moved the bytes, and the `revision` that write returned is the one to pass next. A write that changes nothing returns the token it was given, still good. So repeating a guarded write that already landed refuses instead of applying it twice.

### Write warnings (per session)

In a session, a successful write verb (`add`, `edit`, `link`, `unlink`, `remove`, `review --record`; never a `--dry-run`) also runs `check` and prints each gating finding the session has not been shown yet, one stderr line per finding, before its result and in every format:

```text
warning: <id> › <rule>: <message>
```

`<rule>` is the `check --format json` bucket that holds the finding (`incomplete`, `dangling`, `strays`, `misplaced`, `cycles`, `alias_conflicts`, …), and `<id>` is the entity id, or the path, type or alias the finding is about. So the first write of a session surfaces the workspace's standing debt, and a later one only what changed: a finding whose message moved, or one that was fixed and came back, is new again. Only findings that fail default `check` are reported, `flag_shadowed` included; orphans, `thin`, `superseded_verifications`, `expired`, `below_tier`, `lenses` and drafted optional singletons are not.

`<id>` and `<message>` carry workspace text, so a control character in them is escaped (`\x1b`, `\u0085`): a file name cannot forge a second warning line or send an escape sequence to the terminal.

A write prints at most 20 warnings, then one line counting the rest: `warning: … and 380 more; run khub check`. All of them are recorded as shown, so a session's first write over a long backlog stays short, and `check` lists the whole set.

The warnings are advisory. They never change a write's stdout, its exit code or what it writes to the workspace, and `validate` and `check` stay the gates. A refused write prints none. Only the entity write verbs and `review --record` warn; `verify`, `import`, `backfill`, `wire`, `upgrade`, `init` and `reindex` do not.

Writes in one session that run at the same time share one record: whichever finishes its `check` first reports what is new, including another call's finding, and the others print nothing for it. Run `check` after a batch of parallel writes rather than reading the warnings per call.

The cost is one `check` per write: the scan runs after the write's lock is released, so it never holds up another writer, but the write itself takes that much longer (on a 550-entity workspace an `edit` went from about 40 ms to about 90 ms). A bulk import turns the warnings off with `KHUB_SESSION=`.

The session is `KHUB_SESSION`; when that is unset, Claude Code's `CLAUDE_CODE_SESSION_ID`. Any other agent or script sets `KHUB_SESSION` to a value that stays the same across its calls. `KHUB_SESSION=` (set, empty) turns the warnings off. With no session, a write prints exactly what it always has. What each session has been shown is kept under `.khub/generated/sessions/`, which is gitignored; deleting it makes every session start over, and a record no write has touched for 30 days is pruned.

### Entity formats

A type stores its entities as `md` (the default: YAML frontmatter + prose body), `json`, or `yaml`, per-type schema config (`format:` next to `layout:`/`path:`). A json/yaml entity is a single mapping: pure metadata, with prose carried in a reserved `body` field. `--body`/`--body-file` write it, `get` returns it as the body, an empty body writes no key, and the key never appears in `frontmatter` output or query filters. `search` indexes every entity over its body plus every scalar string field, in all formats. `gjson` is not supported; the schema rejects it.

### Locations and upgrades

`layout`, `format` and `path` say where a type's entities are, so `khub upgrade` keeps the workspace's values of the three together, at any preset version. It does not matter whether they came from `khub layout migrate`, from an edit of `storage.yaml` or from an earlier version of the preset that shipped another place. A type the workspace does not declare yet takes the shipped location. A type with no storage entry is stored under a directory of its own name, and stays there when that directory exists.

Each kept key that differs from the shipped one is in `carried`. `locations_kept` names each type the preset stores elsewhere, in `--dry-run` and in the real run, on every upgrade until the two agree: `{type, kept: {layout, format, path}, shipped: {layout, format, path}, command}`. `command` is the `khub layout migrate` call that moves the type to the shipped location. It is `null` where that verb cannot, for a singleton and for a shipped path template: move the files and edit `storage.<type>` by hand. Text prints `<type> stays at <path> (<layout>/<format>); the preset ships <path> (<layout>/<format>)` and the command. Under `--no-schema` the list is empty, because nothing shipped is compared.

When the preset [renames](#renaming-fields-relations-and-values) a field or a relation that a kept path template places files by, the upgrade renames the placeholder too, so `components/{owner}/{slug}.md` becomes `components/{team}/{slug}.md`. The files stay where they are. Two placeholders that become one field refuse the upgrade (`location_conflict`), because a path cannot hold two different values of one field: keep one placeholder in `storage.yaml` and move the files to match first. `schema_changes` reports a renamed path as a `renamed` row at `types.<type>.paths`, with the two templates as `from` and `to`. A by-value `id_prefix` and `locked_relations` that the workspace added follow the new names the same way.

A location the new schema cannot hold refuses the upgrade with nothing written (`location_conflict`, exit 2), since the type's entities would vanish from every read. It happens when a new type ships in a directory another type already uses. The message carries the resolver's reason. Move the type with `khub layout migrate`, or by hand when its path is a template, or keep the workspace's schema with `khub upgrade --no-schema`. As a last check, the upgrade compares the entities khub reads before and after it. When one of a type that stays is gone, it refuses with the same code and names the entity and its file, `--dry-run` included. `--accept-loss <type>` leaves such entities unread. The policy places no entity, so the refusal stands when only the policy does not resolve. Both commands need a schema that resolves, so the message then says to repair the policy first and gives its error, as `upgrade_data_loss` does for `--no-schema`. A workspace whose ontology or storage does not resolve holds no location to rely on, so the upgrade [asks first](#data-an-upgrade-would-leave-unread). When that is accepted, the location is reported in `dropped` with the reason and the shipped one lands.

### Data an upgrade would leave unread

A plain `khub upgrade` replaces `ontology.yaml` whole. An element the new schema does not declare stays in the entity files, and no command reads it. The preset may have dropped the element, or the workspace may have added it by hand. Either way the upgrade refuses (`upgrade_data_loss`, exit 2) when entities hold it. An element the preset [renamed](#renaming-fields-relations-and-values) is not dropped: the upgrade moves the entities to the new name first. Nothing is written, and `--dry-run` refuses the same way.

The refusal names every such element with the number of entities that hold it. In JSON they are the envelope's `losses`, in the old schema's order: `{kind, type, name, entities, unreadable}`. `kind` is `type`, `field` or `relation`. `name` is `null` for a type and dotted for a key inside an object field (`addr.zip`). `unreadable` lists the paths khub cannot read in a removed type's storage, and is empty for a field or a relation. There are three ways on:

- **Keep the schema.** `khub upgrade --no-schema` takes everything else an upgrade brings.
- **Move the data** to what the new schema declares, then run the upgrade again.
- **Accept the loss by name.** `--accept-loss <type>` or `--accept-loss <type>.<name>`, repeated until every element is named. The refusal's `expected` holds the names. A name that matches no loss changes nothing and gets a `note:` on stderr, so a script can run the same command twice. The entity files keep the data, and `check` lists it afterwards under `undeclared_keys` or `unknown_types`. The files of a removed type stored as `.json`, `.yaml` or a collection are the exception, because `check` reads no such file outside a layout.

`--accept-loss` and `--unlock` answer different questions, and neither stands in for the other. A locked type that has entities needs both. `locked_removed` is raised first.

What counts:

- The entities are read as the upgrade leaves them. A key one of its entity migrations converts, such as `draft`, is no loss.
- An entity holds a field when the field has a value. A `null` or empty value holds nothing, and neither does a list or an object with nothing else in it.
- Collection rows and folder types count as files do. Strays do not count, since no command read them as entities before.
- Whatever khub cannot read in a removed type's storage counts as a loss of that type: a file that does not parse, a collection with a row that does not, a symlink to a file or a folder. `unreadable` names each one by its path in the workspace, and the message names ten at most. `--accept-loss <type>` accepts them with the entities. A path that a type of the new schema also reads is left out.
- A file of a type that stays is not counted when it does not parse, because `check` reports it before and after the upgrade. A symlink in the storage of such a type refuses the upgrade (`unsafe_path`), as it refuses every read.
- An object field that took any key and now declares its keys loses each other key that has a value, one loss per key. A field of another kind that becomes such an object is treated the same way.
- A value of a type's own `status`, from khub 0.30.0 or older, is a loss of `<type>.status` when the entity migration has no place for it: no field of the new schema lists the value, and it stands for no lifecycle value. When that field already holds something else, the upgrade goes on, leaves both as they are and lists the entity under `migration_conflicts`; `validate` reports it as an error.
- A base field a type redeclares is no loss when the redeclaration goes, because the base block still declares the field. Neither is a field that becomes a relation, or the reverse.
- An `x-` key counts only when the old schema declares it.

An upgrade that removes elements no entity holds goes through and names what it removed. `removed_types` lists the types. `schema_changes` lists the rest as `{op, path, from, to}`, the rows of [`khub schema diff`](#workspace), with `op` one of `removed`, `renamed` and `changed`. Additions are left out. `losses` lists the accepted losses. `dropped_values` lists the values entities hold that an enum no longer lists, in the shape [`khub schema migrate`](#renaming-fields-relations-and-values) gives, and none of them stops the upgrade. The four are empty under `--no-schema`. Text prints `removed from your schema, renamed or changed in it:` with one indented line per change, then `left unread in its files: <kind> <name> (<n> entities)`, with the unreadable paths behind the count, and `dropped value <type>.<field> '<value>': <n> entities`.

When the workspace's schema does not resolve, its ontology and storage are compared without the policy, and only removals are listed. An invalid policy, a `policy.yaml` that does not parse and a type's own `status` from an older khub are judged that way.

When the ontology or the storage cannot be read either, khub cannot tell what would become unread. The upgrade then refuses (`upgrade_loss_unknown`, exit 2), with nothing written and `--dry-run` included. This covers:

- a key or a block khub does not know, as a newer khub may write
- an `ontology.yaml` or `storage.yaml` that does not parse or does not resolve
- a missing `ontology.yaml`
- no `storage` block beside a policy that does not resolve, when the preset ships one
- a `policy.yaml` that does not parse and mentions `ontology` or `storage`, or holds a backslash, because it may hold that block

The message gives the reason the schema does not load. When `.khub/generated/` holds the journal of an earlier run that stopped part way, that run is the likely cause, so the message names its journal and how to settle it, as [`doctor`](#diagnosing-the-workspace) does. Install the newer khub if one wrote the schema, or repair the file. `--accept-loss schema:unreadable` replaces the schema with the preset's instead. Each replaced file stays beside the new one as `<name>.bak`, and a `note:` on stderr says that nothing was compared. The value accepts none of the losses khub can name. An ontology in an Ossie version this khub does not read is refused as `schema_version_unsupported`, and no flag lifts that. `--no-schema` replaces nothing, so it refuses with the schema's own error.

### Collections

`layout: collection` stores every entity of a type as a row in ONE file (`format: json|jsonl|yaml`; `path` names the file, default `{type}.{format}`, and the format may be derived from the path's extension). Row identity: yaml/json collections are mappings keyed by slug; jsonl rows carry a reserved `slug` key. Rows may omit `type` (the schema binding supplies it; a disagreeing `type` makes the row a stray, reported as `path#slug`). Every verb and gate works on rows; `add`/`get`/`edit` JSON records additionally carry `locator: "path#slug"`, and a single `get --format raw` prints only the row. Collections use the workspace-wide mutation lock and the same atomic publication contract as item files. A missing or empty collection file is zero entities; any bad row makes the whole file malformed: no rows load, writes to the type refuse, and derivative dangling reports are suppressed into the malformed finding (`check` emits `suppressed_dangling`). Git semantics: `stale` and `recent` judge a row on its own `updated`, else its `created`; a row never takes the file's commit date; `backfill` skips collection types and says so. See `docs/collections-design.md` for the full contract.

### Storage migration

`khub layout migrate <type>` changes a type's `layout`/`format`/`path` in `.khub/storage.yaml` and moves its entities with it, so `file → collection`, `md → json` or `folder → file` is one validated change instead of a hand-run of `git mv` and a schema edit. A flag left out keeps the current value (`--to-format` names the storage format, since `--format` is the report's); `--path` left out keeps the type where it is: a directory layout keeps its directory, a collection becomes `<directory>.<format>`, and a collection unpacked into a directory drops its extension. A collection's `--path` must end in `.<format>`. The type's other storage keys (`id_prefix`, `id_date`, `template`, …) are kept, and the file keeps every other byte: the entry is spliced in place, in flow style when it was authored flow (`{ layout: collection, format: jsonl, path: repos.jsonl, id_prefix: rp }`).

The plan reads every entity as `edit` does and renders it under the destination: an md entity's frontmatter and body become a json/yaml document's keys and `body`, or a collection row (rows in scan order, `type` omitted since the binding supplies it); a row becomes a file opening with `type:`. A move that keeps the format (`--path`, or file ↔ folder) copies each file's bytes verbatim, so a hand comment, the author's quoting and a CRLF ending survive and git pairs the rename. Dates and timestamps are strings in json and jsonl, as they are for any json entity; a declared `date` or `datetime` attribute read back from json — at the top, inside a declared object or in a list of them, so `created`, OKF's `generated.at` and `verified[].at` alike — becomes a date or datetime scalar again on the way to md or yaml when the string reads as that scalar, and md adds no trailing newline on a migration, only on `add`. A body leaving md is carried as the graph reads it, without the blank lines before it and the blank space after its last line (its final newlines stay), because a review counts for the body as read. A migration is not a write: it stamps no `generated`, bumps no `updated` and leaves `status` as it is.

**`rewritten` lists every source file that moving back would not reproduce byte for byte**, so the operator decides before `--execute`. The plan finds out by making the return trip: it reads back the bytes it would write, turns them into the source's storage again and compares. The causes it meets are hand comments, quoting, block and flow style, CRLF, a fold at column 80, blank space around a body, a number in another spelling (`010` comes back as `10`), a date in a field the schema does not declare (json holds it as a string, and it stays one), a `slug:` field equal to the slug (a row's key carries it, and it is not restored), a collection's rows in an order other than its directory's listing, and a row whose `body` is not its last key.

**Other files in an entity's folder move with it.** When a `folder` type moves to another path and stays `folder`, the plan lists each file khub does not parse (a contract beside `_index.md`, a subdirectory of scans) under `attachments`, and the move takes it along. A path template that names a directory `{slug}` gives its entity a folder too, unless another type keeps an entity there. A file with no entity folder to go to refuses the move and is named (`migrate_unclean`): every such file when the destination has no folders, and one that lies in the storage directory outside any entity's folder when that directory changes. So does a symlink or a git repository inside a folder. Files that stay in a storage directory that stays, as in a format change in place, are not part of the plan. What lies in another type's storage, or in the folder of another type's entity, stays there too.

A `.DS_Store` or `.gitkeep` never refuses a move. In a folder that moves it goes along as an attachment, unless the destination has one already. Anywhere else it stays where it is, and so does the directory that holds it. khub never deletes one, and the plan does not list one that stays.

**What a move keeps of a file or folder.** Every file it writes takes the read, write and execute permissions of the file it came from, and a collection file the narrowest of its sources'. Every directory it creates in place of another, the storage directory and each folder inside an entity's folder, takes that directory's permissions; one that exists at the destination keeps its own. The permissions are set once every file is published. A folder that ends with the move (`folder` to `file` or `collection`) hands its permissions to nothing, so files a private folder protected are as open as their new directory. Modification times, owners, access control lists, extended attributes such as Finder tags, and the setuid, setgid and sticky bits are not carried over.

**A move holds every attachment in memory**, about twice their total size for a dry run and four times for `--execute`. Move folders of large files by hand, or on a machine with the memory for it.

**A move out of md removes the type's [body template](#body-templates)**, since only md entities read one and `check` fails on a template no type claims. `template_removed` names the file, and `edited` is `true` when its text is not the one the workspace's preset ships. An edited template is kept beside itself as `<name>.yaml.bak`, which `backup` names and which replaces an earlier one, as `khub upgrade` does. A template another md type reads stays. A `template` key in the type's storage entry goes too, listed in `storage_dropped`. `khub upgrade` and `khub init --force` leave the shipped template out while the type is not md, and the next `upgrade` after the type is md again brings it back.

A move changes where a relative link in a body points: a link to a moved file, and every relative link inside a file that moves to another directory. The plan rewrites no body. It lists each link that names a file today and nothing after the move as `dead_links`, and each link that names a different path after the move as `moved_links`, with the path it names today and the one it will name. A link to a file that moves along, and still names it, is in neither. A `moved_links` path may lead out of the workspace, where khub does not look. Both lists are in the order [`validate`](#dead-links) reports links; a link that is dead already is not listed, and neither is one in a body that leaves md, because `validate` reads the bodies of md files only.

The whole set is validated before anything is written: the plan is applied to a copy of the workspace, the schema must resolve there (so every rule the schema already enforces — the layout × format matrix, overlapping paths, control paths, device names — refuses the destination with its own `invalid_schema` text), the scan must find exactly the migrated entities, `validate` must report no error the live workspace does not already report, and `check` must gain no finding in a gating bucket. Execution recomputes the plan under the lock, stages originals and replacements in `.khub/generated/migrate-*` (one fsynced blob per file, which is where a large execute spends its time), then writes in this order: **the destinations first, `storage.yaml` and the template next, the sources last**; emptied directories are dropped and the index tail runs inside the same lock. A failure restores everything (`migrate_recovery_failed` retains the journal). So does SIGINT, SIGTERM or SIGHUP (a closed terminal), and on Windows Ctrl-C, Ctrl-Break, closing the console, a logoff or a shutdown: khub finishes the file it is on, puts everything back, reports `interrupted` and exits 130, 143 or 129. A run started with SIGHUP ignored, as `nohup` does, goes on. Once the last file is published the move stands.

A kill that cannot be caught (SIGKILL, a power loss) leaves the journal and the files as they were at that moment. Before `storage.yaml` is published the old storage still holds every entity. After it the new storage does, and `check` reports a source not yet removed as `misplaced`: an md file anywhere, a json or yaml file only inside a type's storage path. While a `.khub/generated/migrate-*/manifest.yaml` exists, [`doctor`](#diagnosing-the-workspace) fails and names it with the way out, and every plan refuses (`migrate_journal_present`) until the move is finished or restored by hand. The manifest lists the files in order, counted from 0. `N.original` is file N as it was and `N.replacement` as the run writes it, so put every file in one of the two states and remove the directory. A journal directory with no manifest published nothing and can be deleted.

Refusals (exit 2, nothing written): `migrate_unchanged` (the destination is the current storage), `migrate_singleton` (one fixed file has no layout to migrate; move it by hand), `migrate_target` (a layout or format the schema has no word for, a collection asked for `md`, a path template as a destination, a path that leaves the workspace or that `.khub/ignore` excludes, a collection path without its extension, or a templated type migrated without an explicit `--path` — a template is never rewritten in place), `migrate_target_exists` (a destination file that exists and is not what the plan writes, an attachment that would land on a file the plan writes, or a file where a directory layout needs a directory; an empty collection file is taken over), `migrate_unclean` (a malformed file, a stray or a templated duplicate in the type's storage, each of which `check` names, or a file with no entity folder to move with), `migrate_lossy` (every value that would not survive the move, named with its id and field: a float json cannot carry (`.inf`, `.nan`), a `body` frontmatter field on the way to a non-md format, a `slug` field disagreeing with the slug on the way to a collection, a Windows device-name slug on the way to a file; quote or rewrite each with `khub edit` first — and every review that counts today and would not after the move, because md cannot hold the blank space the reviewed body starts or ends with), `migrate_invalid` (the candidate would not re-parse as the same entities, or `validate` would gain an error — a path reference to a moved file is the usual cause), `migrate_check` (`check` would gain a finding, named with its bucket), `migrate_journal_present` (an earlier run's journal holds a manifest), plus `unknown_type` and the resolver's own `invalid_schema`.

`storage.yaml` keeps every other byte: the type's entry is spliced in place, opening with `layout`, `format` (written when the destination is off the `md` default, and kept as `md` only where the entry already spelled it, so a round trip restores the entry) and `path`, its other keys after them, in flow style when it was authored flow (`{ layout: collection, format: jsonl, path: repos.jsonl, id_prefix: rp }`). The entry's own comments and the alignment of its columns are not kept; `storage_dropped` lists each comment the rewrite loses. A CRLF file is spliced as LF and given its line ending back. A `storage` block authored in flow style, or a document the lexer does not reconstruct byte for byte, falls back to a whole-document re-emit behind its leading comment lines (the provenance header survives; inline comments and other entries' flow style do not).

Git sees a format change as a delete plus an add; a same-format move copies bytes, so `git log --follow` and rename detection pair it. `stale` and `backfill` never follow renames: an entity carrying `updated` is judged on it and is unaffected; one without a date reads as undated until the move is committed, and its git date is then the migration commit, which is what `backfill` would write — the plan's `stale_reset` counts them. Collection rows take no git date at all.

**`khub layout migrate --format json`** — `{type, from: {layout, format, path}, to: {layout, format, path}, entities, create, rewrite, remove, attachments, template_removed, rewritten, dead_links, moved_links, stale_reset, storage_yaml, storage_dropped, dry_run, index}`. `create` are the entity files the plan writes, `rewrite` the existing files it overwrites (same bytes, or an empty collection file), `remove` the entity files it deletes, `rewritten` the sources moving back would not reproduce, each workspace-relative in entity order; `attachments` the other files that move with their folder, each `{from, to}` and in none of those three lists; `template_removed` the body template that goes, `{path, edited, backup}` with `backup` `null` unless it is edited, or `null`; `dead_links` the body links the move breaks, each `{id, link}` with the link as written; `moved_links` the ones that name another path afterwards, each `{id, link, from, to}`; `stale_reset` the undated per-item entities whose git-derived date the move resets; `storage_yaml` is always `true` (a plan that changes nothing is refused); `storage_dropped` what `storage.yaml` loses, a `template` key as `template: <value>` and each comment as written; `index` is the index tail's action after `--execute` (`created`/`updated`/`unchanged`, with `index_error` beside it on failure) and `null` on a dry run.

```json
{"type": "note", "from": {"layout": "file", "format": "md", "path": "notes"}, "to": {"layout": "collection", "format": "jsonl", "path": "notes.jsonl"}, "entities": 3, "create": ["notes.jsonl"], "rewrite": [], "remove": ["notes/alpha.md", "notes/beta.md", "notes/commented.md"], "attachments": [], "template_removed": null, "rewritten": ["notes/commented.md"], "dead_links": [], "moved_links": [], "stale_reset": 1, "storage_yaml": true, "storage_dropped": [], "dry_run": true, "index": null}
```

### Body templates

`.khub/templates/<stem>.yaml` is a per-type body contract, read only by per-item and singleton `md` types (a `template:` name in storage picks the stem; `template: false` opts out). Top-level keys: `title`, `hint` (leads the scaffolded body as a `<!-- -->` comment), `sections`, `lenses`. `sections: []` declares no heading contract; a missing key is an error. Each section takes `heading` (required), `hint` (scaffolded as a comment), `text` (scaffolded literally), `optional` (scaffolded like any other, never required — and when absent, none of its rules are evaluated), `word_count: {min, max}`, `required_text` and `forbidden_text` (lists of literals, matched case-insensitively, or `{pattern: <regex>}`), and `code_blocks: [{lang, min, max}]` (a rule with neither bound is refused; `lang` absent counts every fenced block). `repeat`, `pattern`, `images`, `lists`, `tables`, `min_tokens`, `max_tokens`, `budget` are reserved and refused rather than ignored. Rules read prose only — HTML comments and fenced code are blanked — an empty section is skipped unless it holds a fenced block, and each CJK character counts as one word. Headings match as an ordered subsequence: a declared heading is a prefix of some body H2 (leading `1.`/`2)` numbering stripped, up to three spaces of indent allowed), a `##` inside a comment or a fence is not a heading, and an unmatched heading does not advance the cursor. A template's own scaffold satisfies every rule it declares.

`lenses` is a list of review prompts — `{code, instruction, name?, section?, when?, after?}`. khub never answers one: `validate <type/slug>` lists the lenses that apply, [`khub review`](#review) asks them as one prompt and records the answers, and only `check --require-lenses` turns an open lens into a finding. `when: {<field>: <value> | [<values>]}` limits a lens to entities whose frontmatter, with schema defaults resolved in, carries one of the values (compared as the scalars would be written to disk, so a bool meets a bool and a date meets its ISO string); the field must be one the type declares. `section` must name a declared heading. `after` names the lens codes this one follows; lenses are emitted in declaration order adjusted so every `after` holds (a cycle, an unknown code, a repeated code and an unknown key are all `template_invalid`). Findings: `body_shape` (a non-optional heading missing or out of order) is an error in `validate` and fails `check`; `body_rule` (`'## <heading>' <complaint>`) is a gap in `validate` and `thin` in `check` — reported, never gating.

### Dead links

`validate` reads every Markdown body with a file of its own — templated or not; a collection row and a `.json`/`.yaml` entity's `body` field are not read — and reports each relative link that names nothing in the workspace as a `body` gap: `dead link '<dest>' (no such file)`, with the destination as written. A file or a directory satisfies a link.

- **What counts as a link.** An inline link or image (`[t](dest)`, `![a](dest)`, `<…>` destinations included) whose `]` closes an unescaped `[`, or a reference definition (`[label]: dest`, optionally followed by a quoted or parenthesised title and nothing else) at the start of the body or after a blank line, a heading or another definition. A footnote (`[^1]: …`) is not a link, and neither is prose that opens with `[Note]:`. Links inside fenced code, indented code (outside a list), HTML comments and code spans are examples and are not read. Not read either: a destination on the line after `](`, and a definition inside a blockquote or a list item.
- **What counts as relative.** No scheme, not root-relative (`/…`), and not a bare `#anchor`. The fragment and query are dropped, backslash escapes of ASCII punctuation (`esc\(p\).md`) and then percent-escapes are decoded, and the path is cleaned and resolved from the entity file's directory, `/`-separated on every platform: a backslash that escapes nothing is an ordinary character, so `..\prd.md` is dead on Windows too. HTML entities are not decoded (`caf&eacute;.md` names that literal file).
- **Exact names.** Every component must match the name on disk byte for byte, so a link that differs only in case is dead on every platform, as it is in git and on a forge. Unicode normalisation is not applied either: an NFC link to a file stored under its NFD name is dead.
- **Never outside the workspace.** Bodies are untrusted text, so a gap must not reveal anything about the machine. A link that resolves above the workspace root, or through a symlink that leaves it (an absolute symlink target counts as leaving), is skipped — neither live nor dead — and nothing outside the root is touched. A workspace inside a larger repository may link `../../README.md` legitimately; khub does not judge it.

One gap per dead path per entity (`gone.md`, `./gone.md` and `sub/../gone.md` are one path), entities in id order and links in order of first appearance, listed after every other gap. `check` does not report them.

## Workspace

| Command | Args and options | Returns / does |
|---|---|---|
| `khub init <preset> [path=.]` | `--preset-source <path>`, `--name <name>`, `--force`, `--no-wire`, `--sample`, `--format <text\|json>` (json emits resolved provenance) | scaffold a workspace from a preset directory (`{ontology,policy,storage}.yaml` + `templates/`). A target that holds anything needs `--force` (`target_not_empty`), which modifies no file already there; one that holds only `.git`, as after `git init`, counts as empty. `--preset-source` is a local directory that holds preset directories. `.khub/config.yaml` and the JSON payload carry it as `source`: an absolute path as given, and a relative one rewritten relative to the workspace root, which is where `upgrade` reads it from. A relative source on another Windows drive than the target is recorded absolute. `.khub/ontology.yaml` is written as an Ossie ontology, whichever form the preset's own file is in; a preset in khub's own vocabulary with no Ossie form (no type, a type named like a built-in Ossie concept, an empty name) is refused (`invalid_schema`, or `empty_preset`). Then copy templates to `.khub/templates/`, create missing md singletons from their templates (creations only), wire the selected agent files, then write `index.md` (reported as `index`: `created`/`updated`/`unchanged`, or `index_error` with a stderr `index skipped:` note when the scan holds malformed files). `--no-wire` skips the wire tail. Prints how to install the agent skills (`skill_hint` in the JSON payload: `npx skills add endgame-build/khub`, behind `cd <path> &&` when the workspace is not the working directory, with the path quoted for the shell when it needs it); installs nothing. Re-running over an existing workspace preserves anything workspace-owned (`.khub/{ontology,policy,storage}.yaml`, `.khub/config.yaml`, `.khub/templates/*.yaml`) and reports it as `preserved`; only genuinely missing files are recreated. Refreshing from a newer preset is `khub upgrade`, not a scaffold. `--sample` also writes the built-in preset's sample entities, with every date in them set to the init date, and lists the files as `sample` in the JSON payload (the key is absent without the flag). They carry planted findings, so the target must be new or empty (`sample_needs_empty_target`, `--force` included). A run that fails part way removes what it wrote, so the target is empty again. A preset that ships no sample refuses with `no_sample`, and `--sample` with `--preset-source` is a usage error. The `firm-ops` sample is fourteen entities and one stray file, with one finding in each of `check`'s `incomplete`, `orphans`, `dangling`, `strays` and `cycles`; `validate` reports the dangling edge and nothing else |
| `khub upgrade` | `--dry-run`, `--no-schema`, `--no-wire`, `--unlock <name>` (repeatable), `--accept-loss <name>` (repeatable), `--format <text\|json>` | build and validate a candidate workspace before publishing. The candidate copies the workspace except `.git/`, `.khub/generated/`, vendored directories (`node_modules`, `.venv`, `venv`, `__pycache__`, `.kb`) and non-regular files, applies the selected schema/template/scaffold changes, and previews enabled tails. `--dry-run` creates no workspace files or lock. SIGINT, SIGTERM and SIGHUP roll a real run back as they do a [migration](#storage-migration). A real run syncs every file it stages and publishes, so a large first migration is bound by the disk: about two minutes for 4,500 migrated entities on a laptop SSD, against a few seconds for `--dry-run`. A file the copy cannot read refuses the run before anything is written (`os_error`, naming the file), because a candidate missing it would validate a different workspace. A real run recomputes under the workspace lock, stages originals and replacements in `.khub/generated/upgrade-*`, preserves file modes and backups, publishes `config.yaml` last, and runs the wire and index tails under that same lock (as `init` runs its wire and index tails), so no other writer can slip in between the core commit and the index that lists it. Failure restores prior files and removes only files it created; concurrent edits or incomplete rollback return `upgrade_recovery_failed` and retain the named journal for manual recovery. Crash material may remain for inspection; khub makes no automatic crash-recovery guarantee. The wire and index tails remain non-fatal after the core commit. `--no-schema` keeps `.khub/` and reports `schema_drift`. An ontology still in khub's own vocabulary is converted to an [Ossie ontology](schema.md#authoring-a-type) in both modes. Without `--no-schema` the shipped ontology lands, as for any workspace: `config[].action` is `converted` and `backup` is `null` when the workspace's file resolves to the same schema as the shipped one, since it held nothing of the workspace's own, and `replaced` with the original as `ontology.yaml.bak` otherwise. Under `--no-schema` the workspace's own file is translated in place, `action` is `converted`, and the original is `ontology.yaml.bak`. The translation is written whole, so the original's comments survive only in the `.bak`. There the schema is read before and after, and a difference refuses the run (`upgrade_conversion_mismatch`) with nothing written. Four shapes have no Ossie form, so `--no-schema` refuses them (`invalid_schema`) and names the fix: a `policy:` or `storage:` block inside `ontology.yaml`, an `ontology:` block inside `policy.yaml` or `storage.yaml`, a type named like a built-in Ossie concept, and an empty attribute or relation name. An ontology in an Ossie version this khub does not read is never replaced: the upgrade refuses (`schema_version_unsupported`). A preset that cannot be found refuses a plain upgrade (`unknown_preset`), which needs it: a workspace made from a `--preset-source` directory needs that directory at the path `.khub/config.yaml` records. `--no-schema` keeps the workspace's own schema, so it goes on without the preset: `schema_drift` is empty, and one stderr `note:` says the preset was not read. A type stays where the workspace stores it ([Locations and upgrades](#locations-and-upgrades)). An upgrade whose schema drops a type, field or relation that entities hold refuses ([Data an upgrade would leave unread](#data-an-upgrade-would-leave-unread)). Renames the schema declares are applied to entities, saved queries and templates in the same run, by the rules of [`khub schema migrate`](#renaming-fields-relations-and-values): an entity those rules cannot settle stops the upgrade with `rename_conflict` or `value_unmapped`, dry run included, as does an entity that a conflict in `migration_conflicts` would leave under a former name. A locked predicate renamed to another relation needs no `--unlock`. One that becomes a field does. `--no-schema` applies the renames of the workspace's own ontology. Beyond that, replacing `policy.yaml` and `storage.yaml` keeps the workspace's own per-type keys: a key or a type entry the shipped file lacks is always kept, and a value both files carry is kept only when the preset version has not moved, since across versions khub cannot tell an edit from the previous default (the shipped value wins and the edit stays in the `.bak`). Only types the shipped ontology declares are carried; `ontology.yaml` is replaced whole. A policy `waive` block is such a key, so check waivers survive an upgrade. A candidate schema that drops a type the current schema locks (policy `locked: true`) or one of its locked predicates (policy `locked_relations`) is refused before the entity migration and before anything is written, dry run included: `locked_removed` (exit 2) names each element still in the way, `type` or `type.predicate`, and the `--unlock` flags that allow it, and its `expected` lists every locked element the run removes. Each locked element is unlocked by name; a removed type's locked predicates need their own, and an `--unlock` name that matches nothing is ignored. A current schema that does not resolve still holds its locks: upgrade reads `locked` and `locked_relations` leniently from the raw layer files, and a layer file that does not parse and mentions `locked` refuses with `locks_unreadable` (exit 2) until it is fixed. A lock the workspace authored is a per-type policy key, so it is carried like any other while its type stays declared; a carried `locked_relations` naming a predicate the release dropped no longer resolves, so once that predicate is unlocked the key is reported in `dropped`. Each kept key is reported in `carried` (`{file, type, key}`), and text prints `kept <file> <type>.<key> from your workspace`. A carried key that is not part of a location never blocks the upgrade: when the schema it produces does not resolve (a key the new preset retired, say), the carried keys are kept one at a time, in order, while the schema still resolves, and the rest are reported in `dropped` (`{file, type, key, reason}`, the resolver's message) and printed as `dropped <file> <type>.<key> from your workspace: <reason>`; the edit stays in the `.bak`. The candidate also migrates legacy entity shapes in place, splicing so comments survive: `draft: true` becomes `status: draft` and a falsy `draft` is dropped; bare ids and paths in `sources` move to `references`; lens verdicts in `verified` (entries that carry `lens`, which `khub review --record` wrote there before 0.38.0) move to the end of `x-khub-lenses`, in their order, and a `verified` left empty goes; a `status` outside the base enum moves to the type's field whose enum holds it (adr `decision`) or maps `proposed`/`active`/`archived` to `draft`/`stable`/`deprecated`; a lifecycle value (`draft`, `stable`, `deprecated`) never moves, so `status: draft` on a type that narrows status to values without `draft` stays a draft. Under `--no-schema`, a type whose own `status` holds values outside `draft | stable | deprecated`, has another type, or a default outside those values has that attribute renamed to `state` before anything else; the migration then moves each value the base status lacks to `state`. The rename follows the attribute wherever the workspace names it: the ontology in either vocabulary (in Ossie, the relationship's name, the member of a presence rule, its subject spelled as written, the khub `optional` annotation, and a verbalization that names `status` once as a word of its own, not joined as in `status-code`; an anchored or tagged node keeps its anchor or tag), a storage path template's `{status}` and a by-value `id_prefix` on `status` (in whichever layer file holds `storage:`), and a lens `when` in the type's template that reads only values the base status lacks; a `when` on lifecycle values reads the base status and stays. Only the renamed tokens change: comments, flow style, quoting and line widths stay. Each changed file is reported first in `config`, `{name, action: "renamed", backup: "<name>.bak", types: [<type>…]}`, dry run included, and text prints `renamed <name>` and `status → state on <types>`; only a renamed record carries `types`. The `.bak` holds the file as it was before the run and replaces an earlier `.bak` of that file, as every backup the upgrade writes does; a conversion in the same run then reports `backup: null`. Three shapes refuse (`schema_error`) with the fix, rename `status` by hand and then run `upgrade --no-schema`: a type that already declares `state`, a lens `when` that mixes lifecycle values with the type's own, and a place the rename cannot edit in the file's own tokens, which names the file (an explicit `? key`, a value reached through an alias or a merge key `<<`, or a file the YAML lexer cannot rebuild byte for byte). A plain upgrade replaces the ontology with the preset's, so it renames nothing and drops a hand rename. A date-only `stale_after` is an OKF timestamp and is left as written. Each op detects its own shape, so a second run changes nothing. A `draft: true` beside a retired status wins (`status: draft`); beside `stable` or `deprecated`, or on a type that narrows status to values without `draft`, the entity is left as written and reported. JSON carries `carried` and `dropped` after `config`, and appends `dry_run`, `removed_types`, `migrated` (`{id, path, changes: [{op, field, from, to}], reemitted}`, where `op` is `rename_key`, `map_value`, `delete_key` or `move_entries` and `reemitted` means comments were lost, because the file or a list in it had to be written again) and `migration_conflicts` (`{id, path, field, reason}`; a file the migration cannot read has `reason` `unreadable: …`, and a file of several YAML documents whose rewrite would drop all but the first is left as written with `unwritable: …`, while the run goes on), `saved_queries` and `templates` (the rows of [`khub schema migrate`](#renaming-fields-relations-and-values)) and `reread` (`{id, path, changes: [{op, field, from, to}]}`, one record per Markdown entity, YAML entity or YAML collection row that khub 0.38.0 read differently: `from` is that reading and `to` [what khub reads](schema.md#how-a-value-is-read)). There `op` is `map_value` for a value, `rename_key` for a key, or `reorder_keys` for a nested mapping whose YAML merge (`<<`) keys now follow its own, where `from` and `to` list the keys in order. A value counts as different when its type changed or when it holds a tab, which 0.38.0 dropped. A field this run migrates is compared as the run writes it. The upgrade leaves the file as written, text prints `reads differently <id> (<path>): <field> <from> → <to>`, and the record goes once the value is quoted or rewritten. Two keys of one mapping that now read as the same key make the file unreadable, so it is a `migration_conflicts` record whose `field` is that key and whose `reason` names both. `locations_kept` ([its shape](#locations-and-upgrades)), then `schema_changes`, `losses` and `dropped_values` ([their shapes](#data-an-upgrade-would-leave-unread)) come last. |
| `khub schema` | `--format` | the full effective schema: types, fields, enums, relations, layout/format/nesting per type, and provenance (source preset + version). For an [Ossie ontology](schema.md#authoring-a-type) that carries constructs khub does not act on, a last key `unevaluated` lists each as `{concept, relationship, rule, reason}`, in document order; `concept` is `null` for a rule on the document and `relationship` is `null` for a construct on a concept. The key is absent when there is none. The table view prints the same rows as "kept, not evaluated" |
| `khub schema types` | `--format` | type list (view of the above) |
| `khub schema show <type>` | `--format` | one type's fields, enums, required, relations, layout, id scheme (`id_prefix`, `id_date`, and the rendered `id_shape` — `ad-YYYY-MM-DD-slug`; `null` on a singleton), and `when` — the moment to capture it (view) |
| `khub schema edges` | `--format` | the relation vocabulary (view) |
| `khub schema base` | `--format` | the effective base block every type inherits — embedded in the binary since the layer split, so no workspace file carries it (view) |
| `khub schema snapshot` | `--format` | record the current resolved schema at `.khub/schema.applied.yaml` as the baseline `schema diff` compares against, replacing any earlier one. The file is tracked in git and records the resolved form, not the layer files: per type its storage, id scheme, `required`/`orphan`, template, and every attribute and relation with its facets. Derived inverses, provenance, `when` and a policy `retention` rule are left out, since none of them decides validity — so `schema diff` does not show a retention change. `init` and `upgrade` never write it, so a preset upgrade shows up as pending. Returns `{path, types}` |
| `khub schema diff` | `--against <ref>`, `--format` | the schema changes since the snapshot: `{pending, changes: [{op, path, from, to}]}`, `op` one of `added`/`removed`/`renamed`/`changed`, `path` dotted (`types.component.attributes.lifecycle.enum`). A [declared rename](#renaming-fields-relations-and-values) is one `renamed` row at the current name, with the former name or value as `from`, and not a removal beside an addition. A path template that follows a renamed field is a `renamed` row at `types.<type>.paths`. Key order is not a change. Exits 0 whether or not changes are pending; `pending` says which. With no snapshot it refuses (`no_schema_snapshot`, exit 2) and names `khub schema snapshot`; an unreadable one refuses with `invalid_snapshot`. `--against` compares with the schema at a commit instead, needs no snapshot, and rates each change ([Schema changes since a commit](#schema-changes-since-a-commit)) |
| `khub schema migrate` | `--execute`, `--against <ref>` (default `HEAD`), `--accept-loss <name>` (repeatable), `--format <text\|json>` | move the entities, saved queries and template conditions to the names the schema declares with `renamed_from` and `renamed_values`. A dry run by default. See [Renaming fields, relations and values](#renaming-fields-relations-and-values) |
| `khub schema scaffold` | `--type <t>` (repeatable), `--format <text\|json>` | the resolved schema as the extraction contract an extractor outside khub fills in: `{provenance, envelope: {shape, supplied, rules}, types: [{name, when, id_shape, fields: [{name, kind, required, enum, pattern, default, items}], relations: [{name, to, many, required, path_refs}], body}]}` — stored relations only (no derived inverse), the base fields `add` writes itself (`type`, `created`, `updated`, `generated`) and the two ingestion sets on capture (`status`, since an ingested entity is a draft, and `author`, the source; [ingestion-conflicts.md](ingestion-conflicts.md#fields-ingestion-owns)) listed as `supplied` rather than asked for, an attribute holding an object or a list of objects (the base `generated`, `verified`, `sources` and `usage_window`) left out since `add` has no spelling for it, as is a list of lists and any field or relation no `add` option can set (one named like an option of `add`, which `check` reports as `flag_shadowed`, or one whose name holds a `-`, which `add` reads as `_`), `items` what each item of a list must be (`{kind, enum, pattern}`, `null` when the schema does not say), `path_refs` when the policy lets a value name a workspace file, and `body` `{template, sections: [{heading, optional, hint, rules}]}` for a templated md type, `rules` the section's body-content rules (`{word_count: {min, max}, required_text, forbidden_text, code_blocks: [{lang, min, max}]}`, keys only when declared, `null` for none; `sections: null` when the template does not parse; `body: null` when the type reads none). `text` is the same contract as a Markdown prompt: on a TTY, or on a pipe under an explicit `--format text`, as `review` prints its prompt. `--type` narrows it; a name the schema does not declare refuses (`unknown_type`). See [Ingestion](ingestion.md) |
| `khub schema conform <file\|->` | `--format` | score an extractor's envelope (`-` reads stdin; a leading BOM is dropped) against the schema and the live workspace, writing nothing: per entity the same field verdicts `validate` gives the file `add` would write, the id `add` would mint with every refusal it raises before writing, relation targets resolved the way every write resolves them (slug, then alias) with the unresolved ones reported rather than guessed, the body against the type's template, the required fields the record would leave empty as `gaps`, and the keys the type does not declare as `undeclared`. Exit 0 when every entity conforms, 1 otherwise (`errors` or `unresolved` on any entity; an undeclared key never fails it, and neither does a gap — capture is never blocked — with one exception: the type's slug source, `name` or `title`, which `add` cannot mint without, so its absence is an `id` error); an entry naming an undeclared type is that entry's error under field `type`, with the `unknown_type` message listing the declared types, and every other entry is still judged; an unreadable envelope (`invalid_envelope`) refuses with exit 2. Payload below |
| `khub status` | `--format` | counts per type, draft vs active, orphan and stale counts, the expired count apart from stale (`expired`: past an authored `stale_after`, or one that does not parse), the review tiers (`trust: {unverified, machine, human}`), and OKF 0.3 conformance (§11.1): `okf_conformant` and `okf_nonconformant`, the sorted workspace-relative paths that break it (text prints `not OKF-conformant: <path>` per file after the table). The tree is every `.md` file below the root except under hidden directories (`.khub/`, `.git/`, `.claude/`), vendored trees (`node_modules`, `.venv`, `venv`, `__pycache__`, `.kb`), `.khub/ignore` paths and symlinks, the same tree `check`'s misplaced walk reads. A file breaks it when its frontmatter does not parse as a YAML mapping, including a first `---` line that is never closed, or when it is too large to read. A file without frontmatter, or without a `type`, is no concept (§3.2) and is fine, so a `README.md`, a `docs/` page or the agent files `khub wire` writes never count. An `index.md` carries no frontmatter, except the root one, whose frontmatter is bundle metadata (§8.1: `okf_version`, `title`, `description`, `license` and extension keys), and holds only headings and list entries. A `log.md` carries no frontmatter, and its `##` headings are ISO dates. Broken links and strays never count |
| `khub layout` | `--format` | where each type's entities land: one row per type, `{type, layout, format, path}` (a templated type's `path` lists its templates) |
| `khub layout migrate <type>` | `--layout <file\|folder\|collection>`, `--to-format <md\|json\|yaml\|jsonl>`, `--path <dir or file>`, `--execute`, `--format <text\|json>` | move a type's entities to another layout, format or path on a live corpus. A dry run by default: the plan is printed and nothing is written or locked (the preview is the default here where the write verbs take `--dry-run`, because a migration is the one verb whose default must be the harmless one; there is no `--dry-run` flag on it). `--execute` performs it under the workspace lock, journaled like `upgrade`, then regenerates `index.md`. See [Storage migration](#storage-migration) for the plan, the refusals and the JSON shape |
| `khub doctor` | `--format` | diagnose the workspace itself, not its entities: git, schema, provenance, lock, storage layout, and whether `check` can read it all. Writes nothing on macOS and Linux; see [Diagnosing the workspace](#diagnosing-the-workspace) |

### Schema changes since a commit

`khub schema diff --against <ref>` compares the workspace's schema with the one a commit holds, and says what each change does to the entities in the working tree. `<ref>` is a branch, a tag or a commit. The changes are the rows a plain `schema diff` prints, with three more keys: `{op, path, from, to, rating, entities, unreadable}`. The payload ends with `against: {ref, commit}`. It exits 0 whether or not anything changed.

| `rating` | Rule | `entities` |
|---|---|---|
| `loses_data` | Entities hold data the current schema does not read: a removed type that has entities, a removed field, relation or object key that has a value, a key beyond the ones an object field now declares, or a type whose storage location changed while files stayed at the old one. What khub cannot read in the storage of a removed type, or at the old location, is rated so too | those entities. `unreadable` lists the paths khub cannot read there, and is empty on every other row |
| `needs_data` | The change breaks no reading, but `validate` or `check` reports something about an entity that the old schema did not: a required field left empty, a value outside an enum or a pattern, an id of another shape, a relation to a type it may no longer name, a cycle, a body without a heading its template asks for. A singleton that is now required and has no published file is rated so too, with 0 entities | the entities newly reported |
| `safe` | Neither applies | 0 |

A `renamed` row is `needs_data` while entities still use the former name or value, and `entities` counts them. A `note:` then names [`khub schema migrate`](#renaming-fields-relations-and-values). It is `safe` once none does, and so is a renamed path template, because no file moves. The other rows are rated as if the entities had moved.

A rating follows the data, so removing a field nobody filled is `safe`. A finding the old schema already raised is not counted. `check` looks for a cycle across all types, so a change to one type counts the entities of every type in a newly reported cycle. When several constraints of one field change, an entity counts under each one that reports it alone, or under all of them when only the combination does. A layout, a format and a path together name one place, so changes to them share one count. A changed `default`, `inverse` or `orphan` is always `safe`.

These limits apply. An edge is counted on no row when it dangles because the type it named was removed, or turns ambiguous because an added type has an entity of the same name. The base block and `.khub/ignore` are the current ones on both sides, so a change in either is no row. For a changed `template` the count is every entity whose body fails the template now, because the old template's text is not read. A newly reported cycle counts under each change that can bring one out for that relation name: a changed `acyclic`, `to` or `path_refs`, and an added relation or type. So several such changes in one diff may share one cycle.

The workspace may sit in a subfolder of the repository, as long as it sat there at that commit too. A schema still in khub's own vocabulary is read there. The command fetches nothing. The refusals, all exit 2:

| Code | When |
|---|---|
| `no_git_repository` | the workspace is in no git repository |
| `unknown_ref` | git resolves the name to no commit. A name that starts with `-` never reaches git and is refused this way |
| `ref_not_fetched` | a shallow clone does not have the commit, or a partial clone lacks its files. The message says what to fetch |
| `no_schema_at_ref` | the commit holds no `.khub/ontology.yaml` at the workspace's place in the repository |
| `schema_at_ref_unreadable` | the schema there does not resolve with this khub, as when a build-hub workspace of khub 0.30.0 or older gives a type its own `status`. The message carries the reason |

### Renaming fields, relations and values

The schema declares a rename with `renamed_from` and `renamed_values` ([Renaming](schema.md#renaming)). `khub schema migrate` then moves the entities to the names the schema has now. It is a dry run by default, and the plan is what a person reviews. `--execute` writes everything or nothing under the workspace lock, through the copy, the validation and the journal that a [storage migration](#storage-migration) uses. A second run changes nothing.

What it changes:

- **Entities**, in every layout and format. A renamed key takes its new name in place, and each former value of an enum becomes the current one, inside a list too. In Markdown and YAML every other line stays as it is, comments included. [What a rewrite changes besides](#what-a-rewrite-changes-besides) lists the exceptions.
- **Saved queries**, where a field filter, its value, `has` or `missing` uses a former name. The query stays as written and the plan lists it when the new name could give another answer:
  - It states no `type`, so the name may mean another type's field.
  - It uses a former name in `count` or `via`.
  - Several former names or values became the one it would use, or the compared schema had that one already. With no schema to compare with, or one that declares the rename already, every name or value declared as former counts.
  - The new name is a query option such as `tag`, or the query filters on the new name too.
- **The lens conditions (`when`) of body templates.**

Merging two names or values into one also changes the answers of the saved queries and template conditions that use the current name already, because more entities hold it.

`index.md` names relations and stays as it is, because a hand edit in it would be lost. A `note:` says when it lags, and `khub reindex` regenerates it.

What each entity ends up with:

| The entity holds | Result |
|---|---|
| the former name alone | the value moves to the current name |
| both names with the same value, or a former name with no value | the former key goes |
| both names, the current one empty | the current name takes the value |
| both names with different values | the run stops (`rename_conflict`) and names the entity and both values |
| in a field with a declared rename of its name or its values, a value that the compared schema allowed, also as a former value, the enum no longer lists and no rename maps | the run stops (`value_unmapped`) and names the value and the allowed ones |
| in such a field, a value that was invalid before the change too | it stays as it is, and `khub validate` reports it |
| a former value in a field that places the entity's file (a [path template](schema.md#nested-storage-path-templates)) | the run stops (`rename_conflict`), because the file would have to move |

One such entity or collection row stops the whole run with nothing written. `khub edit <id> <field> <value>` settles it, because writing the current name drops a former one. Without a schema to compare with, khub cannot tell a value that was valid before from one that never was, so every value in such a field that the enum does not list and no rename maps stops the run. Run `khub validate` and `khub check` afterwards.

#### What a rewrite changes besides

- A list that would hold one value twice, because it held the former value and the current one, is written again without the second. A former key that goes, because the current name holds the same value or takes it, goes with its lines. A comment inside such a list, or on the lines of such a key, is lost, and so is every comment of a file whose YAML khub cannot edit in place, such as one with an explicit `? key`. The entity then has `reemitted: true`, and the plan's line ends in `comments not kept`.
- Line endings become LF in a file that is rewritten, as in every khub write.
- A JSON or JSONL file that is rewritten is written whole in khub's layout, so its spacing changes and a number may be spelled another way (`1.50` becomes `1.5`).

**Names dropped without a rename.** The files alone cannot tell a dropped field from a free extension key, so the command compares the schema with the one at a commit. `--against <ref>` names it, and the default is `HEAD`, which covers an edit that is not committed yet. A pull request check passes its base branch. When entities hold a name the schema dropped since then and no rename declares, the run refuses (`undeclared_rename`, exit 2). The refusal names each one, how many entities hold it and the names its type gained. Declare the rename, or leave the data unread with `--accept-loss <type>` or `--accept-loss <type>.<name>`. khub never guesses which new name belongs to an old one.

A change that is committed already shows no difference against `HEAD`. So the command also lists the keys entities hold and no type declares, the rows `check` gives under [`undeclared_keys`](#reading-check-output), and a `note:` names `--against`. It never prints `nothing to do` while there are any. Without git, or without a commit, a `note:` says that dropped names were not checked, and the declared renames still apply. An explicit `--against` that cannot be read refuses as it does for [`schema diff`](#schema-changes-since-a-commit).

An enum value that got a new name with nothing declared stops nothing, because no name is lost. The plan lists each value entities hold that the compared schema allowed and the enum no longer does, with the number of entities, and a `note:` says to declare it in `renamed_values`. Free text or a relation that became the enum field allowed every value, so each one the enum does not list is there. In a field that had an enum and has a declared rename, such a value stops the run (`value_unmapped`). `khub upgrade` gives the same list and the same stop.

A compared schema that has the rename already cannot say whether a value went away with it. The run then goes on, and a `note:` gives the number of entities whose value the enum of such a field does not list. `khub validate` names them, and `--against <ref>` compares with the schema before the rename.

**Entities the path no longer reaches.** A type's `path` can change in the same edit as its fields. When the compared schema placed an entity in a file and the schema now does not read it there, the run refuses (`location_conflict`, exit 2) and names each entity and its file. Move the files, correct the path, or leave the entities unread with `--accept-loss <type>`. What `.khub/ignore` excludes is not counted.

**Uncommitted work.** The command reads and writes the files as they are on disk and never runs a git command that changes anything. An uncommitted edit is kept and stays uncommitted, and a file without a former name is not touched. When another program changes a file while the run publishes, the run stops (`migrate_recovery_failed`), puts its own changes back and keeps the other program's edit. The journal stays in `.khub/generated/migrate-*`, so the next run refuses (`migrate_journal_present`) until it is cleared as after an [interrupted run](#storage-migration). By then every file is in its original state or holds the other program's edit, and removing the directory is enough.

**An interrupted run.** SIGINT, SIGTERM and SIGHUP roll back. A kill that cannot be caught leaves the journal in `.khub/generated/migrate-*`, and the next plan refuses (`migrate_journal_present`) until the files are [settled by hand](#storage-migration). It can also leave one temporary copy named `.khub-write-…` beside a file. khub never reads it, and it can be deleted.

**Reviews lapse.** The revision a review records covers the field names, so a review of a migrated entity no longer counts (see [Trust](#trust)). khub does not write into a person's review. The plan lists the entities as `reviews_lapsed`, and each needs a new one. Their lens verdicts go stale the same way.

**`khub schema migrate --format json`** gives `{against, renames, values, migrated, reviews_lapsed, saved_queries, templates, losses, undeclared_keys, dropped_values, unreadable, dry_run}`:

| Key | Holds |
|---|---|
| `against` | `{ref, commit}`, or `null` when nothing was compared |
| `renames` | `{kind, type, from, to, entities}` for each declared rename an entity still needs. `kind` is `field` or `relation` |
| `values` | `{type, field, from, to, entities}` for each former value an entity still holds |
| `migrated` | the entities, in the shape `khub upgrade` gives |
| `reviews_lapsed` | the ids whose review counted before and does not after |
| `saved_queries`, `templates` | `{name, type, rewritten, changes}` and `{path, type, rewritten, changes}`. `rewritten: false` is one to edit by hand |
| `losses` | the accepted losses. A type that stays in the schema counts the entities its path no longer reaches |
| `undeclared_keys` | the rows of `check` |
| `dropped_values` | `{type, field, value, entities}` for each value the compared schema allowed, the enum no longer lists and no rename maps |
| `unreadable` | the entity files khub cannot read, which stay as they are |

In a refusal, `error.losses` holds the rows of an [upgrade refusal](#data-an-upgrade-would-leave-unread) with `added`, the names the type gained. `error.conflicts` holds `{id, path, field, reason, code}` for every entity that stops the run.

**After the rename.** A branch cut before it can still merge an entity under a former name. While the rename is declared:

- `khub validate` reports the former name or value as an error, without `--strict`, and names `khub schema migrate --execute`. `check` leaves the key out of `undeclared_keys`, so it is reported once.
- `add`, `edit`, `link` and `unlink` refuse a former name (`field_renamed`), and a former value is an `enum_violation`. Both give the current one as `suggestion`.
- `remove` counts an edge stored under a former relation name.

Once the rename is gone from the schema, `check` lists the key under `undeclared_keys` and nothing else reports it.

### Diagnosing the workspace

`validate` and `check` judge the entities of a workspace that works. `khub doctor` judges whether it works: run it first when other commands fail in ways their own output does not explain (an `os_error`, a `schema_error`, an `internal_path_error`). It runs eight checks, in this order:

| Check | Fails when | Warns when |
|---|---|---|
| `workspace` | no `.khub/` at or above the working directory (or `-C`), or the workspace is refused (a OneDrive-synced folder on Windows) | — |
| `git` | `git` cannot be started, or runs but `git --version` fails (`git_unavailable`): `stale`, `recent` and `backfill` need it | the workspace is not a git repository (`not_a_git_repository`), or its repository has no commit (`no_git_history`): dates are not derived from git until it has one |
| `schema` | the three layer files do not parse or resolve, or the ontology is still in khub's own vocabulary (the loader's own code: `schema_error`, `invalid_schema`, `schema_needs_upgrade`, …) | — |
| `provenance` | `.khub/config.yaml` is missing (`config_missing`, the refusal every command that reads it gives), or does not parse, or its `stale_days` is not a number (`provenance_unreadable`) | it records no `preset` or `version` (`provenance_incomplete`); its preset is one `upgrade` cannot find, in the recorded `source` or the presets this binary ships (`unknown_preset`, upgrade's own refusal); its version is newer than the one this binary ships (`provenance_newer`: upgrade khub first) |
| `lock` | a write could not create or open `.khub/generated/locks/workspace.lock` (`lock_unwritable`) | — |
| `journal` | an interrupted `layout migrate` or `upgrade` left its journal, one row each (`journal_present`), naming the directory and how to settle the files it lists; a run in progress has one too | — |
| `layout` | per type, one row each: a directory its storage path runs through, or the storage root itself, exists in the wrong shape — a file where a directory belongs, a directory where a singleton or collection file belongs (`layout_mismatch`); a write could not create an entry at the top of the type's storage (`storage_unwritable`); or the type's scan stops on a symlink or a permission error (`layout_mismatch`, or the refusal's own code such as `unsafe_path`) | — |
| `read` | `check`'s whole read — every entity, the stray and template sweeps, and the misplaced-file walk over the workspace — stops on an error (`read_error`, or the error's own code). Its findings are not doctor's: run `check` for those | — |

A check that cannot run reports `skip`: with no workspace every later check skips; with no schema `layout` and `read` skip; with a failed `layout`, `read` skips. A missing storage path is an empty type, not a finding.

**What doctor writes.** On macOS and Linux, nothing: whether a write would be allowed is asked of the kernel (`faccessat` with the effective user and group, the same answer a write gets), and an existing lock file is opened for writing and closed, never locked, so a running writer neither blocks doctor nor is blocked by it. On Windows that question cannot see the ACLs that deny a write, so when the lock file does not exist yet doctor creates one probe file in `.khub/generated/` or below it (gitignored) and removes it at once; when `.khub/generated/` does not exist either, the `lock` check is `skip`. Storage writability is not checked on Windows.

**What doctor does not see.** Write access below the top of a type's storage (inside a folder-layout entity's directory, or a templated type's subdirectories), and individual entity files a write would replace. A write that fails there still reports the `os_error` naming the path.

JSON: `{workspace, passed, checks: [{name, status, code, message}]}`. `workspace` is the root, or `null` when none was found; `status` is `ok`, `warn`, `fail` or `skip`; `code` is `null` on `ok` and `skip`. Text prints one `<status>  <name>  <message>` line per check, with a multi-line message (a YAML parse error's pointer) cut to its first line, then `Doctor passed`, `Doctor passed with N warnings` or `Doctor failed: N failed checks`.

Exit codes follow the rest of the CLI, with one deliberate difference:

- **0** — nothing failed. Warnings may be present; the workspace works, read them before relying on `stale`, `recent` or `upgrade`.
- **1** — a check failed. The workspace is what is wrong: fix what each `fail` row names (run `khub init <preset>`, install git, repair the schema or `config.yaml`, restore write access, move the misshapen path aside), then run `doctor` again.
- **2** — a usage error (an unknown flag, an extra argument). Correct the call.

The difference: every other command refuses outside a workspace with `no_workspace` and exit 2 — the call was wrong. `doctor` reports the same `no_workspace` code as a failed `workspace` row, exit 1, because the question it answers is what is wrong with the workspace, and its absence is the answer. Doctor never refuses for the workspace's sake.

## Author

| Command | Args and options | Does |
|---|---|---|
| `khub add <type>` | `--<field> <value>` (repeatable; schema or extension), `--id <slug>`, `--by <actor>`, `--draft`, `--body <text>`, `--body-file <path>` (`-` for stdin, refused past 4 MiB as a file is; not both), `--no-template` (start with an empty body; refused on a type whose template has a required heading, since the result would fail `validate` — use `--body` to supply your own sections), `--strict`, `--dry-run`, `--format text\|json` (emits the written record) | mint an id from `name`/`title` — `<prefix>-<YYYY-MM-DD>-<slug>`, prefix and date each per the type's `id_prefix`/`id_date`; an explicit `--id` is slugified and used as given; a taken slug refuses — write a well-formed entity (active by default, with no `status` written; `--draft` writes `status: draft`, and `--draft` with a `--status` that is not draft refuses, `status_draft_conflict`); a title's Latin accents are spelled out in the minted slug (`Café` and its decomposed form both mint `cafe`; `ß` mints `ss`); a slug whose file would be `index.md` or `log.md` refuses (`invalid_slug`), since OKF reserves both names for navigation; a templated md type seeds its body from `.khub/templates/<type>.yaml`; a singleton's slug is its type name; print its id |
| `khub get <id>...` | `--format json\|table\|raw`, `--edges`, `--path` | resolve all IDs against one scan. One ID preserves the single-object output; multiple IDs produce an array in argument order, including duplicates. Any missing or ambiguous ID refuses the whole batch before output. `--format raw` requires exactly one ID. `--edges` adds `edges` to every record, each `{predicate, target, derived}`: the stored forward edges in relation declaration order, then every inbound edge from another entity as `derived: true` with a qualified `type/slug` target. An inbound edge through a relation that declares `inverse` is named by that inverse; any other is named `<source type>.<predicate>`, the key `search` counts it under. A source lists once per relation, however many spellings of the target it stores, so the list matches `neighbors <id> --in`. A derived edge's name is a label: filter with the source relation's raw predicate (`query --has <predicate>`, `neighbors --predicate <predicate>`). `--path` reads each argument as a file path instead of an ID; see below |
| `khub edit <id> <field> <value>` | or `--<field> <value>` (repeatable), `--by <actor>`, `--body <text>` (`''` clears) / `--body-file` (not both), `--strict`, `--if-revision <token>`, `--dry-run`, `--format text\|json` (emits the updated record) | edit fields, bump `updated`, re-validate; `edit <id> status draft\|stable` moves the publish state and drops a retired `draft` key left beside it in the same write, and the retired `draft` field refuses (`draft_retired`); a value for an object or a list of objects refuses (`value_shape`) |
| `khub remove <id>` | `--force`, `--if-revision <token>`, `--dry-run`, `--format text\|json` (emits the removed record) | delete an entity; refuses while an inbound edge resolves to it, unless `--force` |
| `khub link <id> <predicate> <target>` | `--by <actor>`, `--if-revision <token>`, `--dry-run`, `--format text\|json` (emits the edge record) | add a schema-checked relation; idempotent, so read `changed` to tell a write from a no-op |
| `khub unlink <id> <predicate> <target>` | `--by <actor>`, `--if-revision <token>`, `--dry-run`, `--format text\|json` (emits the edge record) | remove a relation; idempotent, same `changed` key |
| `khub verify <id>` | `--by <actor>` (required), `--at <ISO 8601>` (default now), `--if-revision <token>`, `--commit`, `--format text\|json` | record a review as an OKF `verified` event `{by, at, rev}`; see [Trust](#trust) |
| `khub review` | `--changed <path>...`, `--record <file\|->`, `--by <actor>` (required with `--record`), `--dry-run`, `--format text\|json` | print the open review lenses of the entities a change touches as one prompt, or record the answers as lens verdicts; see [Review](#review) |

## Lookup

`khub get --path <file>...` turns a file path, such as a `grep` hit, into the entity stored there, and answers exactly as `get <id>` does (record shape, `--edges`, `--format`, batch order). A relative path is read from the current directory, as `--body-file` is (`-C` picks the workspace and leaves that base alone), so a path `grep` printed from a subdirectory works as printed; an absolute path stands alone. Either must land inside the workspace, which an absolute path may reach through a symlink outside it (macOS `/tmp`). A backslash separates as a slash does. The mapping reads each type's storage from the schema: an entity's own file resolves to it, and a folder-layout entity also owns its directory and every file under it. Paths match byte for byte as scanned; a file found under another case answers with the spelling khub scanned. A symlink inside the workspace is refused as `unsafe_path`, never followed. An empty argument is a usage error. Each refusal is exit 2 and refuses the whole batch: `path_outside_workspace`; `path_not_entity` for a path that does not exist, a directory, a malformed file, a file `.khub/ignore` excludes, or a file no type stores an entity in; and `path_is_collection` for a collection file, which holds one row per entity, so the message lists its first ten ids and names `khub get <id>` and `khub query --type <type>`.

Every command that takes an entity ID (`get`, `edit`, `link`, `unlink`, `remove`, `neighbors`, `impact`, `history`, and `query --under`) resolves it the same way: the exact slug, then the slug case-insensitively, then an entity's `aliases` (a base attribute, a list), case-insensitively. A real slug always wins, so an alias never shadows one. Aliases are free text, so case never picks between claimants: an alias two entities claim, in any spelling, refuses as `ambiguity_error` and must be qualified, `type/alias`. Matching folds case but does not normalize Unicode, the same as slugs.

| Command | Args and options | Does |
|---|---|---|
| `khub query` | `--type <t>`, `--draft` / `--active`, `--orphan`, `--stale`, `--trust <unverified\|machine\|human>`, `--<field> <value>`, `--tag <tag>`, `--has <name>`, `--missing <name>`, `--under <id> --via <predicate>`, `--count <name><op><n>`, `--in-count [<op>]<n>`, `--out-count [<op>]<n>`, `--limit <n>`, `--receipt`, `--save-as <name>`, `--replace`, `--format json\|table\|ids` | filter entities by frontmatter; includes drafts and carries `title` plus `orphan`/`stale` flags by default. `--under <id> --via <predicate>` scopes to everything that reaches `<id>` over `<predicate>`, any number of hops; the anchor is never in its own scope. A stored predicate runs from the contained entity up to its container (`--under sys-shop --via system`: every component whose `system` is the shop; over `depends_on`, every transitive dependent), the same walk as `impact <id> --reverse --predicate <predicate>`. A declared inverse walks a hierarchy stored on the parent: `--via superseded` follows `supersedes` down from the anchor, so `--under <adr> --via superseded` is every record that ADR replaced, directly or not; like `--has`, it follows only the edges of the types that declare that inverse, and a stored predicate of the same name wins. The two flags come together, or the call refuses with a usage error (exit 2); a `--via` that is neither a declared relation nor a declared inverse refuses with `unknown_predicate`, listing both, and an unresolvable `--under` with `lookup_error`. `--has`/`--missing` take a relation, a declared inverse, OR an attribute — for an attribute, absent/null/empty counts as missing, so `--missing repo` surfaces the gap. A `--<field>` filter reads any unwritten attribute as its schema default, so `--status stable` matches an entity that never wrote a status. Rows stay minimal and carry no `status` field; `draft` is derived from it. A name the schema does not declare refuses (exit 2): `--type` with `unknown_type`, a `--<field>` or `--has`/`--missing` name with `filter_error`, both listing the declared names. An unmatched value, or an unused `--tag`, is a legitimate empty result at exit 0. `--count` bounds how many entities an entity is joined to under one relation or declared inverse (`--count depends_on=0`, `--count 'depends_on>=2'`); `--in-count`/`--out-count` bound every inbound or outbound edge (`--out-count 0` lists leaves, `--in-count '>=5'` hubs). The op is one of `=`, `!=`, `<`, `<=`, `>`, `>=`; quote a bound that holds `<` or `>`, which the shell otherwise reads as a redirect. `--in-count`/`--out-count` read a bare `n` as `=n`. Each flag repeats and every bound ANDs, so `--count 'x>=2' --count 'x<=5'` is a range. Counts read the graph `--has`/`--missing`/`--orphan` read: self-references excluded, unresolved values not counted. `--count` counts distinct neighbours, so one reached both by a forward edge and through an inverse counts once; a degree counts edges, so two predicates to one neighbour count twice. So `--count 'x>=1'` is `--has x`, `--count x=0` is `--missing x` (a type that cannot carry `x` is skipped, not counted as zero), and `--in-count 0 --out-count 0` is the edge-less set before a type's `orphan: true` exemption. Like `--has`, counts include edges to and from drafts whatever the draft scope, so `--active --in-count 0` is not `check`'s orphan view, which reads the active subgraph only. A `--count` name that is no relation or inverse of the type (an attribute included) refuses as `filter_error` listing the countable names; a malformed bound is a usage error. Both exit 2. `query`'s own options (`--type`, `--tag`, `--has`, `--missing`, `--under`, `--via`, `--count`, `--in-count`, `--out-count`, `--trust`, `--limit`, `--receipt`, `--format`, and the switches) take precedence over a schema field of the same name, so such a field cannot be filtered with `--<field>`. A field with an underscore keeps its own spelling (`--in_count 1` filters a field `in_count`); a field named `count` cannot be filtered by query, and a malformed `--count` names that clash |
| `khub run <name>` | `--receipt`, `--format json\|table\|ids` | replay a query saved with `query --save-as <name>`: the same rows, in the same shape, as `khub query` with the saved flags run now, byte for byte. `--format` and `--receipt` belong to each run, as on `query`, and are never saved. An unknown name refuses (`unknown_saved_query`, exit 2) listing the saved ones; a hand-edited definition of the wrong kind refuses (`invalid_saved_query`) naming the key. See [Saved queries](#saved-queries) |
| `khub retrieve [text]` | `--id <id>` (repeatable; instead of text), `--type <t>`, `--plain`, `--expand <predicate>[:<depth>]` (repeatable), `--in` / `--out` (default both), `--depth <n=1>`, `--limit <n>` (default 20 for a search, every `--id`), `--max-entities <n>`, `--max-bytes <n>`, `--no-body`, `--format text\|json` | one-call bounded context assembly — the read an agent otherwise composes from `search`, `get` and `neighbors` while managing its own budget. **Seeds** are exactly one of a search (the same FTS5 MATCH text as `search`, `--plain` honoured, `--type` narrowing the corpus) or explicit ids (resolved like every other id, argument order kept, duplicates folded); `--limit` caps them *before* expansion. **Expansion** is a breadth-first walk from every seed over the derived graph — stored forward edges and derived inverses, the adjacency `neighbors` walks — following an edge of predicate `p` at hop `h` only when `h <= depth(p)`: `--expand p:n` sets a predicate's depth, a bare `--expand p` takes `--depth`, and with no `--expand` every predicate is followed to `--depth` (`0` returns the seeds alone); a node joins once, on first reach. `--expand` names the stored predicate, as `neighbors --predicate` does: a derived inverse `get --edges` prints (`serves`, `consumed_by`) is followed under its forward name (`served_by`, `consumes`), inbound. **Caps** trim the periphery first — the deepest first, then the greatest `(type, slug)` within a depth, then the least relevant seed: `--max-entities` counts entities after expansion, `--max-bytes` counts the bytes of the printed JSON document (newline included; `wc -c` of the piped output never exceeds it, down to the floor: once every entity is gone the omitted id list shrinks from its tail, and the irreducible document — `count: 0`, `entities: []`, `omitted` with `ids: []`, under 150 bytes — is the answer to any cap below it, every count still exact). No token budget: a tokenizer is model-specific, and bytes are what every caller can measure. **Output** is one document, `{count, entities, omitted}`: seeds in relevance (or argument) order, then the expansion in walk order (hop by hop, each node's out-edges then in-edges in insertion order); each entity is the `get --edges` record with `title`, the `draft`/`orphan`/`stale` flags `query` reports and `reason` placed ahead of the frontmatter — `{kind: "seed", depth: 0, score, snippet}` (score and snippet only for a search seed) or `{kind: "expanded", depth, predicate, direction, from}`, the first path the walk found; like every read row, it ends with `trust`; `--no-body` drops `body`. `omitted` is `{limit, max_entities, max_bytes, ids, truncated, insufficient}`: a count per cap; `ids` names at most 20 of them, the cap-trimmed first (`--max-entities`' in trim order, then `--max-bytes`', what no other call can name again) and the seeds `--limit` dropped only while room remains (`search` or the id list names those); `truncated` when any count is non-zero, and `insufficient` when a cap could not hold the seeds themselves — the seeds are the last to go and never go silently: the result is still exit 0, and a `note:` line on stderr says what to change. The same `note:` convention as `search` covers seeds the limit dropped (hits or ids), no hit, unparseable files, a cut `--plain` query and every trim. Refusals (exit 2): an unknown `--expand` predicate (`unknown_predicate`, listing the declared ones), an unresolved `--id` (`lookup_error`), no seed at all (`no_seed`); text together with `--id`, `--type` or `--plain` with `--id` (they shape a search), a negative depth or a malformed `--expand` are usage errors |
| `khub search <text>` | `--type <t>`, `--limit <n=20>`, `--plain`, `--also <text>` (repeatable), `--receipt`, `--format text\|json\|ids` | full-text over title, body, and every scalar frontmatter value (SQLite FTS5, BM25-ranked, in-memory projection built per call, never stale). Raw MATCH syntax passes through: terms, `"phrases"`, `OR`, `NEAR`, `prefix*`. `--plain` takes plain words instead: each distinct word (case-insensitive) is quoted, prefix-matched from three characters, and ORed with the rest, up to 64 words; punctuation never becomes syntax, and text with no words returns no hits. Ranking weights a title match five times a body match. Records add `title`, the `draft`/`orphan`/`stale` flags `query` reports, `score` (lower = better; the same weighted value that orders the hits), `snippet`, `section` when the snippet excerpts the body under a Markdown heading (the ATX heading path to the snippet's first match, or to where the snippet opens when it opens inside a phrase longer than itself, outermost first, such as `["Design", "Write path", "Locking"]`; absent for a title match, a frontmatter value, text before the first heading, or a body with no headings; a `#` line in a fenced code block is not a heading, and an empty `#` closes the headings below its level without naming one; setext headings (text underlined by `===` or `---`) are not read, and a `#` line inside a raw HTML block such as `<div>` is read as a heading; when the snippet's text occurs more than once in the body, the first occurrence decides; it describes the hit and never changes ranking), `path`, and `edges`: `{"out": {<predicate>: n}, "in": {"<source type>.<predicate>": n}}`, non-zero counts only, out-keys in relation declaration order and in-keys sorted. Under `--plain`, each record also carries `match` and `title_match` after `score`: the share of the query's distinct words the hit contains anywhere and in its title, each word weighted by inverse document frequency, 0..1 to three decimals; a `title_match` of 0 means only the body matched. Each `--also <text>` adds a query group: `<text>` and every `--also` are ranked separately (under `--plain`, each as its own plain words), every match of every group takes part, and the rankings are merged by reciprocal rank fusion: an entity scores the sum of `1 / (60 + rank)` over the groups that hit it, so an entity that both an intent group (`"auth flow"`) and an exact-anchor group (`'"ForbiddenError"'`) reach usually outranks one only a single group ranks first (always, while it ranks within the first 61 of both), where one `OR` query would let the common words bury the rare one. The fused list is ordered best first, exact ties on `type` then `slug`, then `--limit` cuts it and the `note:` lines report on it. A fused record carries `fused` (that sum, printed like `score`, higher = better) and `groups` (how many groups hit it) after `score`. Compare rows on `fused`: `score`, `snippet`, `match` and `title_match` are the hit's values from one group per row, the group where it ranks best (the earlier group, in sorted order, on a tie), and BM25 values from different queries do not compare. A repeated group counts once: two texts are one group when they differ only in the whitespace between words, or under `--plain` when they yield the same distinct words, lowercased, in the same order (a `--plain` text with no words is no group); the groups' order never changes the result, and one distinct group is a plain search, with its bytes. A malformed group is `bad_search_query`, naming that group. When a result should not be taken at face value, one `note:` line goes to stderr before the output, in every format: rows `--limit` dropped (with the total), no match at all (with the entities searched and the verbs to try instead), files that could not be parsed, or a `--plain` query cut at 64 words |

### Receipts

`--receipt` on `query`, `run` and `search` wraps the JSON output so an agent can see what its call actually did: which filters applied, how many entities matched before `--limit`, how many came back, and whether `--limit` dropped any. The records under `results` are what the call prints without the flag, and under `query` and `run` each also carries `revision` before `trust` (see [Guarded writes](#guarded-writes---if-revision)); without `--receipt` the output is the bare array, unchanged. The flag shapes JSON only: a table on a TTY and `--format ids` ignore it.

```json
{
  "receipt": {
    "query": {"type": null, "fields": {"kind": "service"}, "tag": null, "has": null, "missing": null,
              "under": null, "via": null, "count": [], "in_count": [], "out_count": [],
              "orphan": false, "stale": false, "draft": false, "active": false, "trust": null, "limit": 1},
    "matched": 2,
    "returned": 1,
    "truncated": true
  },
  "results": [{"id": "component/cmp-api", "type": "component", "slug": "cmp-api", "title": "API", "draft": false, "orphan": false, "stale": false, "revision": "2d942cf61e6a", "trust": "unverified"}]
}
```

- `query` (and `run`, for the filters it replays) echoes every filter, each key always present: an option left out is `null` (`false` for a switch), `fields` holds the `--<field> <value>` filters in the order given (`{}` when none), `count`, `in_count` and `out_count` list the bounds in the order given as `<name><op><n>` and `<op><n>`, a bare `n` written `=n` (`[]` when none), and `limit` is `null` when no `--limit` was passed.
- `search` echoes `{"text", "also", "match", "plain", "type", "limit"}`. `text` is the argument as given and `also` the `--also` texts as given (`[]` when none). `match` lists the FTS5 expression each distinct group ran, in the order the groups were processed: the text itself, or under `--plain` the ORed, quoted, prefix-matched terms built from it (so a query cut at 64 words shows its cut). A plain search shows one entry, and a `--plain` group with no word runs nothing and adds none. `limit` is the `--limit` value as given (default 20); zero or negative returns no hits, so a receipt with `limit` ≤ 0 shows `returned: 0` and is truncated whenever anything matched.
- `matched` counts every match before `--limit`; `returned` is the length of `results`; `truncated` is `returned < matched`. A negative `query --limit` keeps Python's slice meaning (`-1` drops the last match), so it also reads as truncated.

### Saved queries

`khub query … --save-as <name>` runs the query and, when it succeeds, saves its filters under `<name>`; `khub run <name>` replays them. The query runs first, so a filter set it refuses (an unknown type or field) is never saved. stdout carries the query's rows exactly as `khub run <name>` will; one `note:` line on stderr says what the save did (`saved`, `replaced`, or `already in …, unchanged`).

- **Where.** `.khub/queries.yaml`, a mapping of name → definition, tracked in git (only `.khub/generated/` is ignored) so saved queries travel with the corpus and change in review like the schema does. `khub upgrade` and `khub schema migrate` rewrite only the former names and values in it ([Renaming](#renaming-fields-relations-and-values)). A save takes the workspace lock and publishes atomically, like every write. Only a missing file is written whole. An existing file is spliced as `khub edit` splices frontmatter, so every byte the save need not touch survives: a new name is appended after the last line, and a replaced definition changes only the pairs that moved, keeping the comment on its key line and its standalone comment lines. A save that cannot leave the rest of the file intact (a flow-style file, a replace of an entry written inline as `{…}`, or a replace that would break an alias another entry holds) refuses with `saved_query_unspliceable`, exit 2, and writes nothing; the file is then edited by hand.
- **What.** A definition holds every filter `khub query` takes, each under its flag's own name: `type`, the `--<field>` filters in command-line order, `tag`, `has`, `missing`, `under`, `via`, `count`, `in-count` and `out-count` (each a list of bounds in the order given, written `<name><op><n>` and `<op><n>`, a bare `n` as `=n`), the switches that are on (`orphan`, `stale`, `draft`, `active`) as `true`, `trust`, then `limit`. Never `--format` or `--receipt`: they shape one run's output, so `run` takes them itself. Field values are strings, so the file is hand-editable and reads back exactly. The definition is checked against the schema at each run, not frozen at save time: a type, field or predicate the schema later drops refuses the run with the code `khub query` would report (`unknown_type`, `filter_error`, `unknown_predicate`) and its `field`, `expected` and `suggestion`, its message prefixed with the saved query's name and suffixed with the fix (save it again with `--replace`, or edit the file). A hand-edited value of the wrong kind refuses with `invalid_saved_query`, `field` naming the key; `under` without `via`, or `via` without `under`, is one.
- **Names.** Lowercase letters, digits, `-` and `_`, starting with a letter, and not a word YAML 1.1 reads as a boolean or null (`null`, `true`, `false`, `yes`, `no`, `on`, `off`, `y`, `n`), so a name reads the same to any YAML tool; anything else refuses with `invalid_query_name`.
- **Overwrite rule.** Saving the same definition under its own name again is a no-op (exit 0, nothing written). Saving a *different* definition under a name already taken refuses with `saved_query_exists` (exit 2, nothing written), naming `--replace` as the way through; `--replace` overwrites. `--replace` without `--save-as` is a usage error.
- **Removing one** is a hand edit of `.khub/queries.yaml`; there is no verb for it yet. A file that does not parse, or is not a mapping of names to mappings, refuses every save and run with `invalid_saved_query` (quoting the parser's reason and `[line:column]`) until it is fixed by hand, so a save never clobbers a file it cannot read.

## Traversal

| Command | Args and options | Walk / family |
|---|---|---|
| `khub neighbors <id>` | `--predicate <p>`, `--in` / `--out` (default both), `--depth <n=1>`, `--format` | one-hop adjacency; each row ends with the neighbor's `trust`; `retrieve` walks the same adjacency from several seeds at once and returns the entities, not the edges |
| `khub impact <id>` | `--predicate <p>` (default `depends_on`), `--reverse`, `--format tree\|json` | transitive forward (blast radius), `--reverse` for ancestors |
| `khub history <id>` | `--predicate <p>` (default `supersedes`), `--limit <n>`, `--format` | the supersession chain (decision history), newest first; `supersedes` is a base relation every type inherits, stored on the replacement, and a type may redeclare it |

## Integrity

| Command | Args and options | Does |
|---|---|---|
| `khub validate [target=all]` | `--strict`, `--format` | per-entity well-formedness and referential integrity over the declared subset (default: whole workspace). JSON `{count, errors, gaps, body, lenses}`: `errors` alone gate (exit 1); `gaps` are body-rule findings (`'## <heading>' <complaint>`) then dead relative links (`dead link '<dest>' (no such file)`), reported and never gating; `body` (`{words, sections: [{heading, words}]}`, prose word counts with comments and fenced code excluded) and `lenses` (`[{code, name, section, instruction}]`, the review prompts that apply, in template order) are filled only for a single `type/slug` target of a templated md type — `null` and `[]` otherwise. Text: `<id>: <field>: <reason>` per error, `<id>: - <field>: <reason>` per gap, then `Validated N entities; E errors, G gaps`, then `Body: N words (Heading n, …)` and one `Lens <code> [## <section>]: <name>` per lens with its instruction indented two spaces beneath. Never writes — repairing a missing date is `khub backfill` |
| `khub check` | `--strict`, `--stale`, `--require-verified`, `--tier <machine\|human>` (default `machine`), `--require-lenses`, `--changed <path>...`, `--mentions`, `--format` | graph-wide: relations resolve, required-completeness for `active`, no stray files (non-entities inside a type layout), no stray templates (`.khub/templates/*.yaml` no type claims — the renamed-template case, which would otherwise silently disable scaffolding and the body contract; a `template: false` type claims its conventional stem, so the opted-out file is not a finding), no missing declared templates (a storage `template:` name whose file does not exist — `missing_templates`; the same hole from the claiming side, kept a `check` finding so a broken link never blocks capture), no misplaced entities (a file outside every layout whose frontmatter names a declared type — reference docs carrying no `type` are skipped, and one whose type the schema does not know is only listed, under `unknown_types`), no edge cycles. Orphans (zero relations) are always reported but fail the gate only under `--strict`: a fully disconnected entity can be legitimate (a dormant client whose engagements were archived). A type declaring `orphan: true` in the schema is exempt from the sweep entirely — edge-less is its expected state, so it is never reported and never fails `--strict` (build-hub's two narrative singletons, `prd` and `arc42`, declare it; without it a freshly scaffolded workspace could not pass `--strict` at all). The same rule governs `query --orphan` and the `status` orphan count. `--format json` reports `strict` so a consumer can tell an informational orphan list from the reason the gate failed. Singletons are reported in two disjoint lists: `missing_singletons` (a `required: true` type with no file) and `draft_singletons` (any singleton present but unpublished — including a non-required one, which otherwise leaves the active subgraph with no signal at all). Only `draft_required_singletons`, the subset of the latter, fails the gate. Bodies are read too, over every templated md type: `template_invalid` (a template that exists but does not parse — one row per type, `{id: "<type>/*", type, slug: "*", reason}`) and `body_shape` (a non-optional heading missing or out of order, `{id, type, slug, reason}`) fail the gate; `thin` (a section rule the prose does not satisfy, same shape) is informational — never consulted by `passed`, `--strict` included — and comes after `strict`, followed by `superseded_verifications` (a review that saw an earlier version of the content, `{id, type, slug, event, by, rev, reason}`), informational too, then `retention` (an entity past its type's policy `retention` rule, `{id, type, slug, date, age_days}`, where `date` is `updated`, else `created` — the first that parses; unlike `stale` there is no git fallback, so an undated entity is never listed and bumping `updated` keeps one — and `age_days` its age on the day `check` runs), then `shared_names` (a name two entities of one type hold), both informational the same way. `--stale` adds an `expired` bucket, the active entities whose `stale_after` has passed, and fails the gate on any; without the flag the bucket is absent. `--require-verified` adds a `below_tier` bucket, the active entities whose `trust` ranks below `--tier` (`unverified` < `machine` < `human`), and fails the gate on any; without the flag the bucket is absent and `--tier` changes nothing. `--require-lenses` adds a `lenses` bucket, one row `{id, type, slug, lens, state}` per applicable lens of an active entity whose state is not `pass` (see [Review](#review)), and fails the gate on any; `--changed <path>...` limits it to the entities stored at those paths, resolved as `get --path` resolves them, so old debt elsewhere never fails a pull request; a path that names no entity is not judged and is named on stderr (see [Review](#review)). `--changed` with no path judges nothing; `--changed` without `--require-lenses` is a usage error. Without the flag the bucket is absent and the output and exit code are what they are without lenses; text prints `lens <id> <code>: <state>, pass asked for` after the `below tier` lines. Text prints `template_invalid <type>/*: <reason>` and `body_shape <id>: <reason>` after the declared-template lines, and `thin <id>: <reason>` last (`… (informational)` before `Graph check passed` on the passing path), followed by the superseded-verification lines and `retention <id>: dated <date>, <n> days old, past its type's retention (informational)`, which carries the marker on both paths. A policy `waive` entry ([schema.md](schema.md#workspace-gates-policyyaml)) accepts one entity's `incomplete`, `orphans`, `dangling`, `body_shape` or `thin` finding with a reason: the finding leaves its bucket, stops counting against `passed`, and is listed under `waived` (text: `waived <bucket> <id>: <what it says> (reason: <reason>)`, after the `retention` and `shared name` lines). Last come two informational lists of what the schema does not know, `undeclared_keys` and `unknown_types` (see [Reading check output](#reading-check-output)). A waiver that matches no finding is listed under `stale_waivers` and fails the gate (text: `stale waiver <bucket> <id>: matches no finding — remove it from policy.yaml`, or `…: type '<type>' declares orphan: true, so it never has an orphan — …` for an `orphans` waiver on an exempt type). An `incomplete` waiver on an entity that is a draft is dormant — neither waived nor stale — because drafts are exempt from completeness, so drafting or publishing an entity never moves the gate by itself. `--mentions` adds the opt-in mention audit, see [Payload shapes](#payload-shapes) |
| `khub stale` | `--days <n>` (default: the workspace `stale_days`, 90 in firm-ops), `--format` | entities past an `updated` threshold, and every entity whose authored `stale_after` has passed, or does not parse, whatever its age; dates backfilled from `git log`. Each row ends with `reason`: `expired` for such a `stale_after`, else `age`. An entity whose date does not parse (`2026-02-30`) is listed first with that value as written and `age: null`. When git fails to read some of the history, as in a partial clone that may not fetch, `stale` and `recent` print a `note:` to stderr that dates from git may be missing |
| `khub recent` | `--days <n=7>`, `--limit <n>`, `--format` | entities touched within the last `n` days, newest first; ties in (type, slug) order. Judged on the same effective date as `stale`: `updated`, else the file's last commit (`git log`; never for a collection row), else `created`; an entity with none, or whose date does not parse, is skipped. So an edit made outside khub that is neither committed nor stamped with `updated` does not show. An entity dated after today has a negative `age` and sorts first. Records: `{id, type, slug, title, draft, effective_date, age, source}`, with `age` in days and `source` one of `updated`, `git log`, `created`. `--limit` means what it means to `query`: absent is no cap, `0` returns nothing, `-n` drops the last `n`; a cut prints `note: showing N of M recent entities; pass --limit M for all` to stderr. A negative `--days` is a usage error (exit 2) |

`stale`, `recent` and the `stale` flag on `query`, `search` and `status` rows do not read the same date yet. The two commands fall back to the file's last commit when `updated` is absent; the row flag does not read git, and goes from `updated` straight to `created`. An entity with no `updated`, an old `created` and a recent commit is therefore flagged `stale: true` by `query` while `recent` lists it and `stale` does not. Trust the commands for a date judgement; the flag is the cheap per-row hint.

### What khub asks of git

`stale`, `recent`, `backfill`, `doctor`, `serve` and `verify --commit` start `git`.

- **A read runs no program that git configuration names.** Signature programs, file system monitors, pagers, external diffs, text converters and hooks stay off, whatever the repository's config or the user's own says.
- **A read fetches nothing.** In a partial clone that lacks part of the history, `stale`, `recent` and `backfill` print `note: git could not read the whole history, …` to stderr. They leave out an entity that only git can date, or for `backfill` its date, rather than fall back to `created`. `git fetch --refetch --no-filter` gets the rest.
- **A repository found inside another one's files is refused**, with git 2.38 or later. A clone can hold a folder that git would take for a bare repository, and khub reads such a workspace as having no git history. A linked worktree or a `.git` file is unaffected.
- **`verify --commit` runs what `git commit` runs**, which is the repository's hooks, its filters and the signing program.

### Reading check output

Every finding carries a stable location — the `field` on a `validate` row, the bucket on a `check` payload. Other tools key on these, so they do not change without a release note. The body findings are defined under [Body templates](#body-templates).

| finding | severity | in `validate` | in `check` | what it means, and what to do |
|---|---|---|---|---|
| `frontmatter` | error | yes | `malformed` | the file's frontmatter could not be parsed (a broken fence, unparseable YAML); the rest of the workspace still resolves — fix the file |
| `id` | error | yes | no | the slug disagrees with the id scheme its type declares: no prefix this type mints, a prefix that disagrees with the deciding attribute, no date on an `id_date` type, or the retired `NNN-` ordinal — the message names the shape; `git mv` the file, then fix references to it |
| `<attribute>` | error | yes | no | an enum, `pattern`, scalar-type or empty-string violation (`'x' is not a valid kind (a, b)`, `'x' does not match the pattern for repo (…)`, `'x' is not a valid date for as_of`, `kind is empty; omit the field or write null, not ''`) — `khub schema show <type>` shows what is allowed |
| `<predicate>` cardinality | error | yes | no | `single-valued relation has multiple values` — `unlink` the extra |
| `<predicate>` dangling | error | yes | `dangling` | `no <type> '<x>' to satisfy relation '<predicate>'` — create the target, or `unlink` |
| `<predicate>` ambiguous | error | yes | no | `'<x>' is ambiguous — qualify as type/slug (candidates: …)` — a hand-written bare slug naming entities of two types; the write path already refuses it |
| `<key>` renamed | error | yes | no | `'x' is now 'y'` — the schema declares `x` as a former name of `y`; [`khub schema migrate --execute`](#renaming-fields-relations-and-values) renames it. A former enum value is an `<attribute>` error that gives the current one |
| `<key>` undeclared | error under `--strict` | yes | no | `undeclared key rejected under --strict` — a typo, or drop it; a key inside an object field is named by its path (`addr.zip`), once for a whole list; without `--strict` it is a free extension, and `check` lists it under `undeclared_keys`; for `x-` keys see [rule 4](#validation-and-open-schema) |
| `template` (`template_invalid`) | error | yes | `template_invalid` | the type's template does not parse; the message names the key. One row per type (`<type>/*`) — that type's bodies go unjudged until it is fixed, and `add` seeds an empty body |
| `body` (`body_shape`) | error | yes | `body_shape` | a non-optional `##` heading is missing or out of declared order — `missing or out-of-order section '## X' (template x.yaml requires its headings in order)` |
| `body` (`body_rule`) | gap | yes, in `gaps` | `thin` | a section rule is unmet — `'## X' 4 words of prose, at least 15 asked for`, `'## X' says nothing matching 'we chose'`, `'## X' uses /\btbd\b/`, `'## X' 0 mermaid block(s), at least 1 asked for`. Never fails a gate, `--strict` included |
| `body` (`dead_link`) | gap | yes, in `gaps` | no | a relative link in a Markdown body names no file — `dead link '../decisions/old.md#context' (no such file)`. Fix the path or drop the link. Never fails a gate, `--strict` included. See [Dead links](#dead-links) |
| self-link | refused on write | no | no | `add`/`link` refuse an entity linking to itself (exit 2); a hand-authored one resolves and passes, which is one reason writes go through the CLI |
| `strays` | error | no | yes | a file inside a type layout whose `type:` disagrees or is missing (a collection row reports as `path#slug`); it is not in the graph at all. A missing `type:` in a file that has frontmatter is repaired by `khub backfill --infer-type`. `index.md` and `log.md` are OKF navigation at any depth, never an entity and never a stray |
| `stray_templates` | error | no | yes | a `.khub/templates/*.yaml` no type claims — usually a renamed template; rename it back or point a storage `template:` at it |
| `missing_templates` | error | no | yes | a storage `template:` name whose file does not exist |
| `misplaced` | error | no | yes | a file outside every layout whose frontmatter names a declared type — Markdown anywhere in the workspace, `.json`/`.yaml` only inside a declared storage tree (a root-level `data.json` is a data file, never a claim); no command can see it; move it under the layout the row names as `expected` |
| `cycles` | error | no | yes | one deterministic real cycle witness per cyclic strongly connected component for each predicate declared `acyclic`, including self-loops — `unlink` one edge |
| `missing_singletons` | error | no | yes | a `required: true` singleton has no file — `khub init` or `khub upgrade` scaffolds it |
| `draft_singletons` | gap; error for `draft_required_singletons` | no | yes | a singleton present but `status: draft`; only a required one fails the gate — `edit <type> status stable` publishes |
| `incomplete` | error | no | yes | an active entity with a required field or relation empty (`missing_fields`, `missing_relations`) — legal to write, wrong to publish; fill it, or `edit <id> status draft` |
| `orphans` | gap; error under `--strict` | no | yes | no relation in or out; a type declaring `orphan: true` is exempt and never listed, and an entity its type's policy `waive`s is listed under `waived` instead |
| `alias_conflicts` | error | no | yes | an alias naming more than one entity, `{alias, claimants}`: two entities declare it (matched case-insensitively, as lookup matches), or it is another entity's slug. An ID lookup through it is ambiguous or lands on the slug's owner; drop or change the alias on one claimant. Drafts count, since lookup resolves their aliases too |
| `thin` | informational | no | yes | the corpus-wide `body_rule` gaps, `{id, type, slug, reason}`; never affects `passed` |
| `flag_shadowed` | error | yes, one row per field against `<type>/*` | yes, `{id, type, field, flag, commands}` (`id` is `<type>/*`) | a schema field shares its name with a flag of `add` or `edit`, so `--<field> <value>` never reaches it (`khub edit <id> <field> <value>` does) — rename the field |
| `generated` / `verified` actor | gap | yes, in `gaps` | no | `generated.by 'Ilya P' follows no actor convention (<scheme>:<id> such as human:<name>, or <producer>[/<version>])`, for `generated.by` and each `verified[].by`. An actor string is an assertion khub records, never a write it refuses |
| `supersedes` target | gap | yes, in `gaps` | no | an entity `supersedes` one that is not `status: deprecated` (`supersedes 'adr/old', which is not deprecated: OKF reads it as current until …`, naming the `khub edit` that deprecates it). OKF counts a replaced concept current until it is deprecated, so the supersession reaches a bundle only then |
| `sources` footnote | gap | yes, in `gaps` | no | a body footnote naming no `sources[].id` (`footnote [^x] names no sources entry`), or a `sources[].id` no footnote cites, or a `sources[].id` an earlier entry already took (`sources[2].id 'a' repeats sources[0].id`). A footnote on an entity without `sources` is a gap too. Fenced code, inline code and comments cite nothing; a body without footnotes and without `sources` is not checked |
| `expired` | error under `--stale` | no | only under `--stale` | an active entity whose authored `stale_after` has passed, or is no OKF timestamp, which OKF 0.3 §5.5 never reads as fresh (a date alone is midnight UTC; null or empty is no date). Text prints `expired <id>: its stale_after has passed` or `… does not parse` — renew the date, or retire the entity |
| `below_tier` | error under `--require-verified` | no | only under `--require-verified` | an active entity whose `trust` is below `--tier`, `{id, type, slug, trust}` — review it with `khub verify`, or mark it `status: draft` |
| `lenses` | error under `--require-lenses` | no | only under `--require-lenses` | an applicable lens of an active entity not in state `pass`, `{id, type, slug, lens, state}` (`state` is `fail`, `stale` or `unreviewed`) — answer it with [`khub review`](#review), change the body, or mark it `status: draft` |
| `superseded_verifications` | informational | no | yes | a `verified` event that saw an earlier version of the content, `{id, type, slug, event, by, rev, reason}` (`event` is its index in `verified`; `rev` is null when the event recorded none). `reason` is `rev` when its recorded `rev` no longer matches, else `generated` when its `at` is before `generated.at`. Text prints `superseded verification <id>: verified[<i>] by <by> saw rev <rev>, and the content has changed since`, or `… by <by> predates generated.at, so it no longer counts`. Run `khub verify` again; never affects `passed` |
| `retention` | informational | no | yes | an entity past its type's policy `retention` rule, `{id, type, slug, date, age_days}` — a candidate for removal a human decides on; khub never deletes it. Dated by `updated`, else `created` (no git fallback, unlike `stale`): bump `updated` to keep one. Never affects `passed`, `--strict` included. Not `expired`: see [`docs/schema.md`](schema.md#workspace-gates-policyyaml) for the rule and what `no_outbound` counts as an outbound edge |
| `shared_names` | informational | no | yes | a name two or more entities of one type hold, at least one of them as its `name` or `title`, `{type, name, entities}`: `name` as the first holder writes it, `entities` the ids. Compared as [`add` compares a new name](#write-semantics). Text prints `shared name '<name>': <id>, <id> (informational)`. If the entities are one thing, keep one, move the others' edges to it and remove them; two things may carry one name, such as two meetings called "Weekly sync". Never affects `passed`, `--strict` included, because no lookup goes through a name. A name held only as an alias is an `alias_conflicts` row instead, and a type with `id_date` is never listed. Drafts count |
| `stale_waivers` | error | no | yes | a policy `waive` entry no finding matches, `{id, type, slug, finding, reason, cause}`, in ontology declaration order and then the order the waivers are written. `cause` is `no_match` (the finding was fixed, the entity renamed or removed, or the slug mistyped) or `orphan_exempt` (an `orphans` waiver on a type declaring `orphan: true`, which never has one); delete the entry from `.khub/policy.yaml`. An `incomplete` waiver on a draft is dormant, never stale |
| `waived` | informational | no | yes | findings a policy `waive` entry accepts, `{id, type, slug, finding, reason, record}`: `finding` names the bucket the row left and `record` is the row as that bucket held it (an orphan's is its id). Never affects `passed`, `--strict` included |
| `undeclared_keys` | informational | no | yes | keys entities hold and their type does not declare, one row per type and key, `{type, key, entities, ids}`: a typo, a free extension, or what a schema change left behind. It covers top-level keys and keys inside an object field that declares its keys, where `key` is dotted (`addr.zip`). An `x-` key is never listed, nor is a former name the schema declares, which `validate` reports once with the current name. `validate --strict` rejects the same keys ([rule 4](#validation-and-open-schema)). `entities` is the full count, and `ids` holds the first ten. Rows run in `type` order, then `key` order. Text prints `undeclared key <type>.<key> on <n> entities: <ids>`. Never affects `passed`, `--strict` included |
| `unknown_types` | informational | no | yes | `type` values the schema does not declare, one row per value, `{type, files, paths}`: Markdown files anywhere in the workspace, and the files and collection rows inside a type's layout, which are `strays` too. A repository may hold Markdown of its own that has a `type`, so a row may be no fault at all; `.khub/ignore` leaves a folder out. `files` is the full count, and `paths` holds the first ten. A `.json` or `.yaml` file outside every layout is not read. Text prints `unknown type '<type>' in <n> places: <paths>`. Never affects `passed`, `--strict` included |
| `mentions` | suggestion, only under `--mentions` | no | yes | a body names another entity the two share no edge for — `khub link <id> <predicate> <target>` with one of `predicates`, or leave it: prose may name what it does not relate to. Never affects `passed` |

**Exit codes.** `0` clean · `1` the gate failed · `2` a refusal or a usage error. `check` returns 0 when only gaps remain, which is what makes it safe to run on every commit; `--strict` makes orphans fail too, `--stale` makes expired entities fail, `--require-verified` makes entities below the tier fail, and `--require-lenses` makes open lenses fail; each flag adds exactly its own finding. `body_rule` stays informational under `--strict` on purpose: otherwise every rule a template gained would turn a green corpus red on upgrade, and nobody would declare one.

### Payload shapes

**`khub validate --format json`** — `{count, errors, gaps, body, lenses}`. `field` is the frontmatter key at fault, which is what a caller has to act on. The exit code follows `errors` alone; `body` and `lenses` are populated only when `validate` was given a single `<type>/<slug>` of a templated md type, and are `null` / `[]` otherwise — a whole-corpus run would put hundreds of section counts and a repeated checklist in front of someone who asked about one file.

```json
{
  "count": 1,
  "errors": [
    {
      "id": "repo/rp-001-api",
      "type": "repo",
      "slug": "rp-001-api",
      "field": "id",
      "reason": "slug uses the retired '001-' ordinal scheme; this type mints rp-slug — `git mv` the file to drop the ordinal, then fix references to it"
    }
  ],
  "gaps": [
    {
      "id": "adr/ad-2026-01-15-use-postgres",
      "type": "adr",
      "slug": "ad-2026-01-15-use-postgres",
      "field": "body",
      "reason": "'## Decision' 4 words of prose, at least 15 asked for"
    }
  ],
  "body": {
    "words": 8,
    "sections": [{"heading": "Context", "words": 4}, {"heading": "Decision", "words": 4}]
  },
  "lenses": [
    {
      "code": "alternatives",
      "name": "A real alternative, not a strawman",
      "section": null,
      "instruction": "A decision with one option on the table is a description, not a decision. …"
    }
  ]
}
```

**`khub check --format json`** — gate on `passed`, or on the exit code. `incomplete` rows carry `{id, type, slug, missing_fields, missing_relations}`; `dangling` `{id, type, slug, predicate, target}`; `misplaced` `{path, type, expected}`; `template_invalid`, `body_shape` and `thin` `{id, type, slug, reason}` (a `template_invalid` row's id is `<type>/*`). `retention` rows carry `{id, type, slug, date, age_days}`; `stale_waivers` `{id, type, slug, finding, reason, cause}`; `shared_names` `{type, name, entities}`; `waived` `{id, type, slug, finding, reason, record}`. `undeclared_keys` rows carry `{type, key, entities, ids}`; `unknown_types` `{type, files, paths}`. `thin`, `superseded_verifications`, `retention`, `shared_names`, `waived`, `undeclared_keys` and `unknown_types` come last, after `strict`, because they never affect `passed`. `expired` (a list of ids) appears before `strict` only under `--stale`, `below_tier` (`{id, type, slug, trust}`) after it only under `--require-verified`, `lenses` (`{id, type, slug, lens, state}`) after that only under `--require-lenses`, and `flag_shadowed` (`{id, type, field, flag, commands}`) and then `stale_waivers` always sit just before `strict`, like every other bucket.

```json
{
  "passed": false,
  "incomplete": [],
  "orphans": ["requirement/req-settle-within-300ms", "repo/rp-api"],
  "dangling": [
    {
      "id": "requirement/req-settle-within-300ms",
      "type": "requirement",
      "slug": "req-settle-within-300ms",
      "predicate": "realized_in",
      "target": "cmp-public-api"
    }
  ],
  "strays": [],
  "stray_templates": [],
  "missing_templates": [],
  "template_invalid": [],
  "body_shape": [],
  "misplaced": [],
  "malformed": [],
  "cycles": [],
  "suppressed_dangling": 0,
  "missing_singletons": [],
  "draft_singletons": [],
  "draft_required_singletons": [],
  "alias_conflicts": [],
  "flag_shadowed": [],
  "stale_waivers": [],
  "strict": false,
  "thin": [
    {
      "id": "adr/ad-2026-01-15-use-postgres",
      "type": "adr",
      "slug": "ad-2026-01-15-use-postgres",
      "reason": "'## Decision' 4 words of prose, at least 15 asked for"
    }
  ],
  "superseded_verifications": [],
  "retention": [],
  "shared_names": [],
  "waived": [
    {
      "id": "component/cmp-legacy-billing",
      "type": "component",
      "slug": "cmp-legacy-billing",
      "finding": "orphans",
      "reason": "Retired; kept as the audit trail of the 2025 migration.",
      "record": "component/cmp-legacy-billing"
    }
  ],
  "undeclared_keys": [
    {"type": "component", "key": "onwer", "entities": 1, "ids": ["component/cmp-public-api"]}
  ],
  "unknown_types": [
    {"type": "post", "files": 2, "paths": ["blog/launch.md", "blog/roadmap.md"]}
  ]
}
```

**`khub check --mentions`** — the opt-in mention audit. A relation is the only thing that feeds the graph, and a name in body prose stays navigational only; this makes the gap visible without writing anything. Each entity answers to its `title`, its `name`, each alias and its slug, matched in every other entity's body. Only prose is read: fenced code, HTML comments (a template's hint comments among them) and the `##` heading text the type's template declares are scaffolding, not mentions. Matching is case-insensitive under simple case folding (`ÉCOLE` matches `École`; a full folding such as `STRASSE`/`Straße`, the Turkish dotted `İ`, and Unicode normalization are not applied) and on word boundaries: `-` joins words, so `Initech-wide` does not name `Initech`, while `_` and `*` are emphasis, so `_Initech_` does. A run of whitespace in a name matches any run in the body, so a name wrapped across a line still matches. A name shorter than three characters, or with no letter, is never matched. Of overlapping matches the leftmost wins, then the longest starting at that word: `Initech POV` names the opportunity, not the client `Initech`, and in `Big Initech POV` a name `Big Initech` wins over `Initech POV`. A match is suggested when the two entities share no edge in either direction and the mentioning type has a relation that could carry one; drafts are read on both sides, since linking to or from a draft is legal. Suggestions come from the mentioning side only: when the precise edge is the target's (a use case's body naming the component whose relation points back at it), the row offers the mentioning type's own predicates, and the better edge may be `khub link <target> <predicate> <id>`. The payload gains a last key, `mentions`, after `unknown_types` and absent without the flag: one row per mentioning entity and target, `{id, type, slug, target, text, predicates}` — `target` the qualified id named, `text` the first spelling the body used with its whitespace collapsed, `predicates` the relations that could link it (those naming the target's type first, then the `to: any` ones, in declaration order; a single-valued relation already filled is left out). Rows run in `id` order, then `target` order. Text prints `mention <id>: '<text>' names <target> with no edge (link as <predicates>)` last, after the `thin`, superseded-verification, `retention`, `waived`, undeclared-key and unknown-type lines. Suggestions never affect `passed` or the exit code, `--strict` included, and nothing is written.

**`khub schema conform --format json`** — the envelope it reads is `{"entities": [{type, fields, relations, body, source, confidence}]}`: `type` a declared type; `fields` an object of attribute values as JSON scalars or lists (a declared predicate among them is read as a relation, the statement `--<predicate>` makes on `add`); `relations` an object of predicate to a target or a list of targets, each a slug, a qualified `type/slug` or an alias; `body` the Markdown prose; `source` the passage the record came from; `confidence` a JSON number from 0 to 1 (a numeric string is not one). `body`, `source` and `confidence` are optional and may be `null`; a blank `body` is no body (`add` seeds the template either way). Any other key, at the top or on an entity, a non-object entity, a confidence outside its range or a non-JSON document is `invalid_envelope` (a syntax fault names the byte it stopped at). An envelope past 4 MiB, from a file or from stdin, is `malformed_entity`, as any text document past that cap is. Values are judged as the JSON kinds they are — a bool is `true`, a number is a number — the way `validate` judges a file, not the way `add` coerces a CLI string (`--active 1` coerces; `"active": 1` is an error). A blank declared attribute (`""`) reads as `null`, as `add` stores it, so a required one is a gap rather than an error. A relation with no targets (`[]`, `""`, `null`) is absent (a gap when required), where `--<predicate> ""` on `add` is `empty_relation_value`. A supplied key (`type`, `created`, `updated`, `generated`, `status`, `author`) among `fields` is an error, as is the retired `draft` (`add` refuses it as `draft_retired`; an ingested entry is added with `--draft`) and an object-valued attribute (`add` refuses it as `value_shape`; `null` or a blank is absent, as on `add`). So is a key that is an option of `add` (`id`, `by`, `format`), which the option would take, and `body`, whose text belongs in the entry's `body`.

A key under `fields` or `relations` is read as `add` reads the option it becomes, with every `-` as `_`. So `stale-after` is judged as `stale_after`, `depends-on` is the relation `depends_on`, and `undeclared` lists an undeclared `head-count` as `head_count`. Two keys in one object that become the same name are an error, and so are a key holding `=` and a name the type itself declares with a `-`, which no option can set.

A value `add` cannot carry is an error too. `add` splits a list on commas, so a list item holding a comma, a blank item, and an item that is null, a list or an object are refused; the other items are judged trimmed, and one string for a list field is read as `add` reads it, split on commas. A list or an object under a field that takes one value is refused, and so is one under an undeclared key, which `add` stores as text. A relation target holding a comma is `unresolved`, even when it is an alias. A NUL character is refused in a key, a value or a target, because no command line carries one.

The report has one record per entity, in envelope order. `id` is the qualified id `add` would write the entry under — minted by the write path's own code from `name` then `title` in the type's scheme, a dated type dated today — or `null` when it cannot be, with the reason `add` would give under `errors` as field `id`, its advice worded for an entry, which has no `--id`: `no_slug_source`, `invalid_slug` (over-long, a reserved device name, or a slug whose file would be an OKF navigation name, `index` or `log`), `slug_taken`, `alias_taken`, `name_taken`, `id_prefix_undecided`, `singleton_exists`, `slug_taken` again for a file at the entry's path, or a row under its slug, that holds no entity of the type, `malformed_entity` (the type's collection file does not parse), `path_ignored` (a file `.khub/ignore` excludes), a second entry minting an id an earlier entry already claimed (`envelope entry #N mints type/slug as well`), an entry of another type whose file an earlier entry already takes, a slug an earlier conformant entry holds as an alias (`alias_taken`, naming that entry), and a name an earlier conformant entry holds (`name_taken`, the same way). `ok` is false when `errors` or `unresolved` is non-empty. A target resolves as a write resolves it, against the workspace and the conformant entries before it, because the `add`s run in envelope order and write those first. So a bare slug or an alias that names two entities, one or both of them from the envelope, is `unresolved` with the `ambiguity_error` text; qualify it as `type/slug`. A bare target a later entry makes ambiguous is an error on the entry that holds it, since `validate` would fail the edge once both are added, and an entry pointing at that one is then `unresolved`. A path (on a type with `path_refs`) to a collection file that only an earlier entry would create is `unresolved` too: name the row by its id. When only an entry that does not conform answers to a target, it is `unresolved` and the reason adds `envelope entry #N mints type/slug, which does not conform`. A later entry is never a target: it does not exist yet when the `add` runs, so name it after the entries it points at. This is narrower than the planned importer, which resolves a reference to a later record in a second pass ([ingestion-conflicts.md](ingestion-conflicts.md#field-values)). `gaps` names the required attributes and relations the written record would leave empty (an unresolved target counts as empty, so a required one lands in both). `undeclared` lists the `fields` keys the type does not declare, as `add` names them, in envelope order: `add` stores each as text, so a misspelt field shows here and nowhere else. `confidence` echoes the entry's own number, `null` when it gave none. `score` is `conformant / entities` rounded half up to three decimals, `1.0` for an empty envelope. Text prints `#<index> <type>: <field>: <reason>` per error, `#<index> <type>: <predicate> -> '<value>' unresolved: <reason>` per unresolved target, `#<index> <type>: - missing <a>, <b>` per entity with gaps, `#<index> <type>: - undeclared <a>, <b>` per entity with undeclared keys, then `Conformed N entities; C conformant, score S`. What `validate` reports as gaps after the write — body rules, dead links, actor and footnote gaps — is not evaluated here; `validate <type>/<slug>` after the `add` is where they show.

```json
{
  "entities": [
    {"index": 0, "type": "client", "id": "client/globex", "ok": true, "errors": [], "gaps": [], "undeclared": ["segment"], "unresolved": [], "confidence": 0.9},
    {
      "index": 1,
      "type": "project",
      "id": "project/globex-rollout",
      "ok": false,
      "errors": [{"field": "source", "reason": "'carrier-pigeon' is not a valid source (referral, outbound, inbound, partner, event, existing-client)"}],
      "gaps": ["owner"],
      "undeclared": [],
      "unresolved": [{"predicate": "owner", "value": "nobody", "reason": "No person 'nobody' to satisfy relation 'owner'"}],
      "confidence": null
    },
    {
      "index": 2,
      "type": "client",
      "id": null,
      "ok": false,
      "errors": [{"field": "id", "reason": "Type 'client' has no name or title to mint an id from; give the entry a name or a title"}],
      "gaps": ["name"],
      "undeclared": [],
      "unresolved": [],
      "confidence": null
    }
  ],
  "summary": {"entities": 3, "conformant": 1, "score": 0.333}
}
```

### Review

A template's lenses are review questions about a body ([Body templates](#body-templates)). `khub review` asks every open one of the entities a change touches as one prompt, and `khub review --record` keeps the answers as lens verdicts that go stale when the content or the question changes. `check --require-lenses` gates on them. khub calls no model: an agent, a person or a script answers the prompt.

| Command | Args and options | Does |
|---|---|---|
| `khub review` | `--changed <path>...`, `--format text\|json` | read-only. The targets are, with `--changed`, the entities stored at the paths that follow, resolved exactly as `get --path` resolves them (relative to the working directory), drafts included; without it, every active entity of a templated type with at least one applicable lens. A path that names no entity (`path_not_entity`, `path_is_collection`, `path_outside_workspace`: a deleted file, a file beside the workspace, a collection file), a stray, and an entity with no applicable lens go to `skipped`, in argument order; any other path refusal (`unsafe_path`) refuses the call. Two paths that name one entity name it once. `--changed` with no path reviews nothing. Exit 0 |
| `khub review --record <file\|->` | `--by <actor>` (required), `--dry-run`, `--format text\|json` | append one lens verdict per reply verdict, all or none. `-` reads stdin, refused past 4 MiB as a file is |

Each target carries its `rev` (as [Trust](#trust) defines it) and its applicable lenses exactly as `validate <type/slug>` lists them: the template's lenses whose `when` holds, in template order. Each lens carries `q`, the question hash: the first 12 hex digits of a SHA-256 over the lens's `instruction` exactly as the JSON prints it, the template's string with leading and trailing newlines dropped (the template is read with line endings normalized to `\n`, so a CRLF checkout hashes the same). Each lens has one `state`, read from the events in `x-khub-lenses` whose `lens` is its code. An event counts only when its `verdict` is `pass` or `fail` and its `by` and `at` are well formed, as [Trust](#trust) requires of a review. Of the events with the current `rev` and the current `q`, the last in the list decides, so content reverted to an earlier rev finds its verdict again:

| state | when |
|---|---|
| `pass` | the deciding event's verdict is `pass` |
| `fail` | the deciding event's verdict is `fail` |
| `stale` | events exist, but none has both the current `rev` and the current `q`: the body or the question moved after the answer |
| `unreviewed` | no event |

**JSON** (`--format json`, or a pipe without `--format`) lists every target with every lens, in every state, then the skipped paths:

```json
{"entities": [{"id": "requirement/req-invoice-totals", "type": "requirement", "slug": "req-invoice-totals",
               "path": "knowledge/requirements/req-invoice-totals.md", "rev": "15dfd18b9df0",
               "lenses": [{"code": "single", "name": "One statement", "section": null,
                           "instruction": "Does the body state exactly one thing? …", "q": "651318ff2db7", "state": "unreviewed"}]}],
 "skipped": ["README.md"]}
```

**Text** (a TTY, or an explicit `--format text`, which prints the prompt on a pipe too, as `get --format raw` prints a file) is the prompt: a header that says what to do and gives the exact reply shape and the record command, then, for each target with a lens not in state `pass`, a line `== <id>  path <path>  rev <rev>`, each such lens as `Lens <code> [## <section>]: <name> (<state>, q <q>)` with its instruction indented two spaces beneath, and the body verbatim between `----- BEGIN <id> rev <rev> -----` and `----- END <id> rev <rev> -----`. A skipped path prints `skipped <path>: no entity with a review lens` last. With no open lens it prints one `Nothing to review: …` line. The body is untrusted text and is printed as written; the markers carry the id and rev so a reader can tell where it ends.

**The reply** is one JSON document:

```json
{"verdicts": [{"id": "req-invoice-totals", "lens": "single", "rev": "15dfd18b9df0", "q": "651318ff2db7", "verdict": "pass"},
              {"id": "req-invoice-totals", "lens": "measurable", "rev": "15dfd18b9df0", "q": "7795032b7267", "verdict": "fail",
               "note": "No number: say the bound and where it is measured."}]}
```

`id` is any id the entity answers to (slug, `type/slug`, alias). `rev` is the rev the reviewer saw, and `q` the question hash. `verdict` is `pass` or `fail`; `note` is required for `fail` and optional for `pass`. A reply answers each lens of an entity at most once. Other keys are ignored. Each verdict appends one event to the entity's `x-khub-lenses` list, in reply order:

```yaml
x-khub-lenses:
- by: human:ana
  at: 2026-01-15T00:00:00Z
  rev: 15dfd18b9df0
  lens: measurable
  verdict: fail
  q: 7795032b7267
  note: 'No number: say the bound and where it is measured.'
```

`at` is the clock, as `verify` writes it. `x-khub-lenses` is an OKF extension key (§4.1), not `verified`, because OKF reads every `verified` entry as a review of the whole concept (§5.3). The key is undeclared, so it is no content: a record is not a write of content, and it bumps no `updated`, stamps no `generated`, and moves no `rev`. A verdict written to `verified` before 0.38.0 is covered under [Trust](#trust). A record takes the workspace lock, scans once, checks every verdict, and writes each entity's file once, atomically; a write that fails restores the files the batch already wrote, and when a restore fails too it refuses with `review_write_failed`, naming the files still holding the new verdicts. `--dry-run` runs every check, takes no lock and writes nothing. In a session a real record prints the [write warnings](#write-warnings-per-session). JSON returns `{recorded: [{id, type, slug, path, lens, verdict, rev, q, by, at}]}`, plus `changed` and `"dry_run": true` on a dry run; text prints `Recorded <verdict> on <id> lens <code> (rev <rev>)` per verdict (`Would record …` on a dry run).

**Refusals** refuse the whole batch, exit 2, nothing written:

| code | when |
|---|---|
| `invalid_reply` | the reply is not JSON, not an object, has no `verdicts` list, or a verdict lacks a non-empty string `id`, `lens`, `rev`, `q` or `verdict`, or has a `note` that is not a string |
| `invalid_verdict` | a `verdict` that is neither `pass` nor `fail` (`expected` lists both) |
| `note_required` | a `fail` with no note, or a blank one |
| `invalid_actor` | `--by` follows no actor convention (the rule `verify --by` applies) |
| `lookup_error`, `ambiguity_error` | an `id` that names no entity, or two; the message names the verdict's position |
| `lens_not_applicable` | a lens the entity's template does not declare, or whose `when` does not hold for it now (`expected` lists the applicable codes) |
| `stale_reply` | a `rev` that is not the entity's current rev: the content changed after the prompt, or a `q` that is not the lens's current question hash: the question changed after the prompt (`field` is `rev` or `q`). Run `khub review` again |
| `duplicate_verdict` | two verdicts for one lens of one entity, under any of its ids |

`--record` without `--by`, `--record` with `--changed`, `--by` or `--dry-run` without `--record`, and paths without `--changed` are usage errors (exit 2).

A typical gate, in CI:

```bash
khub check --require-lenses --changed $(git diff --name-only origin/main...HEAD)
```

`git diff --name-only` prints paths from the repository root, and a relative path is read from the working directory, so run the gate from the repository root and name a workspace in a subdirectory with `-C` (`khub -C <dir> check …`). From another directory the paths name no entity and are not judged, and `check` names them on stderr: `note: <n> of <m> --changed paths name no entity and were not judged (paths resolve from the working directory): <paths>`. Code files outside the workspace are named the same way. A path that names a draft is not judged either, since the gate covers active entities, and is not named.

## Trust

`khub verify <id> --by <actor>` appends a review event `{by, at, rev}` to the entity's OKF `verified` list. `--by` is required, with no default: a review khub stamped itself would claim a tier nobody asserted. Any `<scheme>:<id>` is an actor (`human:ana`, `process:ci`, `team:fpa`), as is a `<producer>[/<version>]` token. A `--by` that follows no actor convention (`human:` alone, `human:Ana Ruiz`, a bare word with a space) is refused as `invalid_actor` and nothing is written, since no read would count it. `at` defaults to the clock and must be ISO 8601 with a `T` and an offset (`t` and `z` are accepted and kept as written, as on every OKF datetime field). A bare `verified` mapping is one event, and becomes a list on the next verify. A review is not a write of content: it bumps no `updated` and stamps no `generated`.

`rev` is khub's one extension to the OKF shape. It is the first 12 hex digits of a SHA-256 over the entity's declared domain attributes, its `status` and its relations, by name in sorted order, plus its body with line endings normalized to `\n` and trailing newlines dropped. It leaves out identity and bookkeeping: `type`, `author`, `created`, `updated`, `generated`, `verified`, `tags`, `aliases` and `stale_after`. So a tag edit leaves a review standing, and a body, field or status edit supersedes it. Undeclared keys are not content. The same definition decides when a write stamps `generated` (see [Write semantics](#write-semantics)).

Every read derives `trust` from the current events (OKF §5.3), and nothing writes it. An event counts only when its `by` follows the actor convention (`<scheme>:<id>` with a non-empty id, or `<producer>[/<version>]`) and its `at` is an OKF timestamp (a date-time with a `T` and an explicit offset, either letter in either case, or a date alone, which is midnight UTC). So `human:` alone, an offsetless `2026-11-01T00:00:00` or a missing `at` never counts. An event is current when its `at` is at or after the entity's `generated.at`, compared as instants, or when there is no `generated.at`; a `generated.at` that is no timestamp leaves no event current. An event carrying a `rev` must also match the current content. So an event another tool wrote, without a `rev`, counts until the content's next meaningful change, and a `rev` lets khub tell that the content moved on even when `generated` was not restamped. A current event whose `by` starts `human:` makes the tier `human`; any other current event, whatever its scheme (`process:`, `team:`, a producer), makes it `machine`; otherwise it is `unverified`. `query`, `get`, `search`, `retrieve` and `neighbors` rows end with `trust`, `query --trust <tier>` filters on it, `status` counts each tier, `check` lists superseded events in `superseded_verifications`, and `check --require-verified` gates on it.

Lens verdicts, which `khub review --record` appends, live under `x-khub-lenses`, never in `verified` (see [Review](#review)). Each answers one review question about the body; none is a review of the entity, so no tier counts one. An event in `verified` that carries a `lens` key was written there before 0.38.0: no tier counts it either, whatever its `by` and `rev`, so it moves no `trust` field, no `query --trust` filter, no `status` count and no `check --require-verified` gate, and it is never a `superseded_verifications` row (whose `event` index still counts every entry of `verified`). `validate` names it, and [`khub upgrade`](#workspace) moves it to `x-khub-lenses`.

An entry in `verified` is a claim, not proof. Anyone who can write the file can put `human:ilya` in it, and nothing in the format detects that. `verify --commit` adds the proof: after writing the event, it makes a signed commit (`git commit -S`, SSH or GPG as git is configured) of that entity's file alone. Before writing anything it checks that the workspace is in a git work tree, that the file sits inside it, that the file has no uncommitted changes (a per-item file git does not track yet is fine), and that git can sign, by signing a throwaway commit object. Any failed check refuses (`commit_refused`, exit 2). The write and the commit run under the workspace lock. If the commit still fails, khub restores the file's bytes, unstages it, and refuses; it never commits unsigned. git runs with no stdin and `GIT_TERMINAL_PROMPT=0`, so a passphrase prompt fails instead of hanging. A collection row's file holds every row, so its commit carries the whole file.

```json
{"id": "requirement/req-holds", "type": "requirement", "slug": "req-holds", "path": "knowledge/requirements/req-holds.md", "by": "human:ilya", "at": "2026-01-15T00:00:00Z", "rev": "f7af90fb1d23", "commit": null}
```

`commit` is the new commit's hash under `--commit`, else `null`.

## Projection and output

| Command | Args and options | Does |
|---|---|---|
| `khub reindex` | `--dry-run`, `--check` | regenerate the root OKF 0.3 `index.md` from the graph: its frontmatter, then one `# <type>` section per type with an entity, in schema order. The frontmatter is the bundle's metadata (OKF §8.1) and is kept: every key, comment and quoting reindex does not change stays as written, and `okf_version` is set to `'0.3'` in place, or appended when absent; an index without frontmatter, or none at all, gets `okf_version: '0.3'` alone. Each entry is `* [Title](path) - description`, the path a percent-encoded URI reference (OKF §6), slugs sorted, with the entity's `description` folded onto one line and left off when it has none. Each resolved outbound edge follows as an indented sub-bullet, `  * <predicate> → [Title](path)`. An empty workspace gets the frontmatter alone. Only the root index is written. `--dry-run` prints the diff against the current file and writes nothing. `--check` is that diff as a gate: it writes nothing, prints `index.md is up to date` and exits 0 when the file matches, and otherwise prints the diff, names the corrective `khub reindex` on stderr and exits 1, a missing `index.md` included. It compares with universal newlines, so a CRLF checkout of a current index passes. Unlike `--dry-run` it refuses (exit 2) whatever `reindex` would refuse: an entity file that does not parse (`malformed_projection`), frontmatter in `index.md` that does not parse as a mapping, or is never closed (`malformed_index`, which a real `reindex` refuses too rather than drop it, and a `--dry-run` previews over), and an `index.md` that is a symlink (`unsafe_path`), a directory or unreadable (`os_error`). The two flags are a usage error together |
| `khub export` | `--okf <dir>` (required), `--force`, `--dry-run`, `--format <text\|json>` | write the workspace as an OKF 0.3 bundle in `<dir>`. Only entities are exported, from the scan: `.khub/`, the agent files, the workspace's own `index.md`, reference docs and ignored paths stay out, and strays are listed (`skipped_strays`), never dropped silently. One md concept per entity at a path mirroring the workspace. An md entity is copied as written, frontmatter comments and formatting included, since it is already an OKF concept. A `status: deprecated` entity that exactly one exported entity `supersedes` gains OKF `superseded_by: /<path>.md` naming it (§5.4), spliced in so the other frontmatter bytes stay; that derived value replaces any `superseded_by` the entity carries. An entity two or more exported entities supersede gets no derived value, since the field holds one path, and keeps any `superseded_by` it carries as written. `x-khub-lenses` is copied as written. Lens verdicts a workspace not yet upgraded keeps in `verified` (entries that carry `lens`) move to the end of `x-khub-lenses`, in their order, and a `verified` left empty is dropped, since OKF counts every `verified` entry as a review of the concept (§5.3). A json or yaml entity becomes `<path>.md` and a collection row `<collection path without its extension>/<slug>.md`, with the entity's fields as frontmatter in the safe profile (width 4096: a long scalar stays on one line, which a foreign parser was seen to lose when folded) and its `body` as the body. The type's declared relations are appended as one `# Related` section, `- <predicate>: [Title](/bundle/path.md)` per resolved target in declaration and value order; a value that resolves to no concept is listed as plain text; inverse edges are not written. Every directory gets an `index.md` (`# <type>` sections of `* [Title](file.md) - description`, then `# Subdirectories`), with titles and descriptions Markdown-escaped; only the root one has frontmatter: the frontmatter of the workspace's own `index.md` as `khub reindex` keeps it (bundle metadata such as `title` or `license`, `okf_version: '0.3'` stamped), plus `x-khub-ontology: /ontology.yaml` unless it holds that key. The workspace's Ossie ontology, `.khub/ontology.yaml`, is copied byte for byte to `ontology.yaml` at the bundle root; it holds the domain alone, since the base block every type inherits is embedded in khub. Link destinations are percent-encoded URI references (OKF §6). No `log.md`. The bundle is built in a staging directory beside `<dir>` and swapped in at the end, so a failed export leaves `<dir>` as it was. Every export also writes `.khub-export` at the bundle root, a YAML file listing the bundle's own files; OKF readers skip it, since it is not Markdown. `<dir>` must be absent or empty, or, with `--force`, a bundle khub exported before, which is replaced whole. `--force` replaces `<dir>` only when it holds `.khub-export`, holds no `.khub/` and no `.git/`, and holds no file the marker does not list, so a workspace, a repository or a file someone added is never deleted. Refusals, exit 2 and nothing written: a non-empty `<dir>` without `--force` (`export_target_not_empty`), `--force` on a directory without the marker (`export_target_not_bundle`), `--force` on a bundle that holds `.khub/`, `.git/` or a file the marker does not list, named in the message (`export_target_unsafe`), a file (`export_target_not_directory`), a `<dir>` that is the workspace, inside it or holds it, judged by the filesystem, so a path through a link or spelled in another case on a case-insensitive volume counts (`export_target_overlaps`), two concepts on one path (`export_path_collision`), a malformed file (`malformed_projection`), and frontmatter of the workspace's `index.md` that does not parse (`malformed_index`), and an md entity whose frontmatter only the scan's looser split reads, such as a `----` fence or one with trailing spaces (`malformed_entity`, naming the file). A `<dir>` that is a symlink is replaced where it points, and the link stays. Once the new bundle is in place, a replaced one that will not delete is listed in `cleanup_left` and left for the user; the export still succeeds. JSON returns `{path, concepts, indexes, assets, okf_version, skipped_strays, cleanup_left, dry_run}`, `assets` being `["ontology.yaml"]`; `--dry-run` lists the same paths and writes nothing |
| `khub import` | `--okf <dir>` (required), `--type-map <file>`, `--by <actor>`, `--dry-run`, `--format <text\|json>` | read an OKF bundle into the workspace as drafts, the permissive consume side (OKF §11). Every `.md` under the bundle except `index.md` and `log.md` is a concept; hidden directories are skipped; a bundle root reached through a symlink is read, and any link inside the bundle, to a file or a directory, is reported (`symlink`) and never followed. A concept's OKF `type` lands in the khub type the `--type-map` YAML names (`Metric: capability`), else a declared type of that name or its slug; anything else is skipped (`unmapped_type`), never invented. The id is minted by the type's scheme around the file's stem, as `add` mints one (its prefix, by-value or literal, and its date from `created`, else today); a stem that already follows the scheme is kept, and otherwise the stem is added to `aliases`, so a lookup or a link by the old name resolves. A stem that a slug or alias of the workspace, or of another imported concept, already answers to is not added, since a lookup by it would be ambiguous, and is reported as `alias_dropped`. A folder entity's `<slug>/_index.md` takes its folder's name. A taken, invalid or reserved id, or a by-value prefix whose deciding attribute is unset, is skipped, never suffixed or merged. A name or title another entity holds skips nothing: the concept lands, and `check` lists the pair under `shared_names`. Frontmatter is kept as written, unknown keys, nested values and key order included, spliced so its formatting and comments survive. Import changes four things: `type` becomes the khub type, and a differing OKF type is kept as `okf_type`; `status` becomes `draft`; the bundle's `verified` moves to `okf_verified`, verbatim and never counted by trust, so an imported concept reads `unverified`; and a relation value no entity answers to moves to `okf_unresolved: {<field>: [values]}`, so no dangling edge is written. `generated` stays as the producer's provenance claim, and is stamped from `--by` (then `KHUB_ACTOR`, then `agent/claude-code` under Claude Code, then `khub/<version>`) only when absent. A body link or a `sources[].resource` that names another imported concept (bundle-absolute `/x.md` or relative, anchor and query dropped, percent-escapes decoded) becomes a `references` edge to its id; the body and `sources` stay as written. export's `# Related` section, when every entry is in export's form and every predicate is declared on the type, is read back into those relations and stripped; any other section is the producer's prose and stays, its links read as ordinary links. An OKF `superseded_by` on a `status: deprecated` concept that names another imported concept becomes a `supersedes` edge on that concept, when its type carries the relation, and the key is dropped once that edge names the concept, since khub derives it. On any other concept, or when the edge cannot be written, the key stays as written and links nothing. Two spellings of one target are written once. Per concept, a document with no frontmatter (`no_frontmatter`), malformed YAML (`malformed_frontmatter`), no `type` (`missing_type`), a key import must write that the concept already carries (`quarantine_taken`, naming `okf_verified` beside `verified`, `okf_type` when its type maps to another name, or `okf_unresolved` when a value is unresolved) or a refused write is skipped and never stops the others; broken and external links are counted, never fatal. The run refuses whole, exit 2 and nothing written, for a bundle that is not a readable directory (`import_bundle_unreadable`), a bundle and workspace that overlap, judged as export judges its target (`import_bundle_overlaps`), and a type map that is not a mapping of strings or names an undeclared type (`import_type_map_invalid`). A real run holds the workspace lock from the first read to the last write. Every concept is planned first, to a fixed point: a concept refused leaves the plan, so a value or a link naming it is unresolved or broken, never a dangling edge. The concepts that land are then written all or none: a write that fails removes or restores every file the run wrote and returns its own error (`os_error`, exit 2), or `import_write_failed` naming any file it could not undo. JSON returns `{bundle, imported: [{concept, id, path, okf_type, alias, alias_dropped, status_was, verified_quarantined}], skipped: [{concept, reason, message}], unresolved: [{concept, field, value}], references_added, links: {resolved, broken, external}, dry_run}`; a completed run exits 0 even with skips; `--dry-run` plans the same and writes nothing |
| `khub viz` | `--out <file.html=viz.html>`, `--open`, `--type <t>`, `--aspect <instances\|schema\|both>` | self-contained Cytoscape HTML over the typed graph. `--aspect instances` (the default) draws the entities, byte-identical to a bare `viz`. `--aspect schema` draws the resolved ontology and reads no entity file: one box per declared type listing its own attributes as `name: type [multiplicity]` (an enum shows its values, quoted where a value holds `|`, a brace, a quote or edge spaces; a `list` attribute's upper bound is `*`), an `any` box carrying the base block's attributes and relations, and one edge per declared relation and target type, labelled `predicate [multiplicity]` (UML: `[1]`, `[0..1]`, `[1..*]`, `[0..*]`), followed by ` / <inverse>` when the relation declares one (the inverse is derived from that edge, so it is named there rather than drawn as a second edge), solid when required and dashed when optional; a `to: any` relation lands on `any`. `--aspect both` draws the two together, laid out with the types above the entities, plus a dotted instance-of edge from each entity to its type. `--type` keeps the type's outbound frontier in every aspect: in the schema half, the type's box, its relations, and the boxes they reach — the base relations then leave the type for `any`. A value outside the three is a usage error (exit 2). The printed counts include every node and edge drawn |
| `khub serve` | `--port <n=7777>`, `--aspect <instances\|schema\|both>` | read-only review page over HTTP on `127.0.0.1`, described under [The served page](#the-served-page). Every request rebuilds from the live files, so no cache can go stale. The live counterpart to `viz`, which stays the static, shareable, printable artifact. `--aspect` is accepted for compatibility and still printed on the URL as `?aspect=<value>`; every value opens the ontology diagram. An invalid `--aspect` is a usage error, checked before the TTY gate. Blocks until interrupted, so it refuses on a non-terminal stdout (`TTY_COMPATIBLE=1` overrides); a port already in use is a refusal naming `--port`, never a silent hop. No write endpoints: every mutation stays on the validated CLI path |
| `khub mcp` | | serve the read commands as MCP tools on stdin and stdout, for a host that has no shell, described under [MCP server](#mcp-server). Runs until stdin closes |
| `khub backfill` | `--type <t>`, `--infer-type`, `--dry-run` | add missing frontmatter and dates from `git log`. `--infer-type` repairs a stray (see `strays` under [Reading check output](#reading-check-output)) whose frontmatter has no `type`, or a null or empty one: it writes `type:` from the one type whose layout holds the file, so the file becomes an ordinary entity that `validate` and `check` judge on its merits (a missing required field leaves it `incomplete`; nothing is blocked). The stamp goes through the same writer as `edit` and the rest of `backfill`: comments, key order and untouched values are kept and the key is appended (an empty frontmatter block is written fresh), but line endings come out as LF, and a document the writer cannot change in place (flow-style frontmatter, any `.json`) is re-emitted in khub's canonical form. The decision reads the file as that writer does, so an authored `type` is never overwritten. The stamped file is backfilled like any other entity in the same run, and `--dry-run` lists it as `<id>: type, …`. It covers `file`, `folder` (the `<slug>/_index.<fmt>` file) and `singleton` layouts. These strays are left, and each is printed as `Left stray <path>: <reason>`: a Markdown file with no frontmatter (`no frontmatter to stamp`; adopting a foreign file is not a stamp), a file starting with a UTF-8 byte-order mark (the scan cannot read past it and the writer would drop it), a file whose `type` names another type (`type is 'x', the layout holds 'y'`, or `type is not a type name, …` for a non-string; a disagreement is fixed by hand), a collection row (a row with no `type` already reads as its collection's type, so a row stray has another or a null `type`), and a path more than one type claims (the resolver refuses overlapping storage, so this is a guard). The real run prints `Stamped type on N strays` (`1 stray`). Like the rest of `backfill`, the stamp writes no `generated`. A write that would replace a value already present refuses with `would_overwrite` (exit 2) and stops the run |
| `khub wire` | `--target <claude\|agents\|both>`, `--dry-run` | inject a managed khub block into the workspace's agent files. Bare `wire` writes both `CLAUDE.md` and `AGENTS.md`, creating either that is missing; `--target` creates a specific file. `CLAUDE.md` gets `@.khub/{ontology,policy,storage}.yaml` imports; `AGENTS.md` (no import directive) gets schema pointers. Both carry the command surface, so an agent reasons in the workspace ontology even without running khub. Both end with an install hint: the khub plugin for Claude Code in `CLAUDE.md`, and `npx skills add endgame-build/khub` in `AGENTS.md`. Idempotent, minimal-diff |

`index.md` is never regenerated on a write. To keep a committed one current, gate on it in CI or in a pre-commit hook:

```bash
khub reindex --check   # exits 1 while index.md lags the graph; run `khub reindex` and commit
```

`khub init` and `khub upgrade` both run `wire` and the index write as tails. khub installs no skills. They ship in the Claude Code plugin and through `npx skills add endgame-build/khub` (see [Agent skills](../README.md#agent-skills)). khub also leaves alone the skill copies that khub 0.27.0 and earlier wrote under `.claude/skills/`, `.agents/skills/` and `.opencode/skills/`; delete those folders and their `.gitignore` lines by hand.

### The served page

`khub serve` opens on what a reviewer has to look at. Each view has its own
address in the URL fragment, so a reload, back/forward or a pasted link restores
it. Back and forward also restore the place in it: the scroll, the rows drawn,
the diagram's zoom.

| Address | View |
|---|---|
| `#/` | Review: how many entities are unreviewed, incomplete, changed since review, expired, orphan, draft and stale, by type; the findings `check` fails on; what changed in the window (`?days=`, 7 by default; the newest 50, or up to 1,000 on request); each type with its review share and its largest gap (the relation in use that fewest of its entities have, leaving out inherited relations and those that only join a type to itself); the saved queries with their counts |
| `#/types` | Every declared type with its capture cue, its count, its review share and its markers |
| `#/type/<name>` | One type's entities as rows |
| `#/entity/<type>/<slug>` | One entity |
| `#/query/<name>` | The rows of a saved query, as `khub run` lists them |
| `#/marked/<marker>` | The entities of every type carrying one marker (`incomplete`, `superseded`, `expired`, `orphan`, `draft`, `stale`), or `unverified`: at most 1,000 rows, the count whole. The headline numbers of the review home each open one |
| `#/ontology` | The diagram of the types and their relations (`?sel=type:<name>` or `?sel=rel:<from>.<predicate>`, `?focus=<type>`, `?map=1`) |

**Every view.** The header carries the workspace's name, a search box and the
time the view was read; `?` lists the keys and what each marker and tier means. Search finds an exact id or alias first, then runs
`khub search` in plain mode over titles and text. A file that does not parse is
named in a banner; the counts and markers on the page leave it out. A view reads
the workspace again when the window comes back to the front (unless it did so in
the last five seconds), on Refresh and on `r`. Nothing polls. A reading that found
nothing new leaves the page alone (a list of more than 5,000 rows is redrawn), and
one that failed leaves what is on screen and says it was not refreshed.

**Markers.** `draft`, `stale`, `orphan` and `incomplete` are as `query` and
`check` define them. `expired` is past its own `stale_after`. `changed since
review` means its newest review no longer matches its content; `check` lists
every such review under `superseded_verifications`. Trust is the review tier.

**A type's list.** One row per entity with its markers, its trust, its own
attributes (a base attribute it redeclares included), one count of distinct
linked entities per relation, outgoing and incoming (counted off the graph
`query --count` and `get --edges` read), the date staleness is judged by
(`updated`, else `created`) and who wrote it. Each count opens what it
counts. Any column sorts. Rows are drawn 300 at a time. Attributes that are
empty or repeat the title or the date, the inherited `related`, `references`,
`depends_on` and `supersedes`, and the relations no row uses fold away until asked for (`base=1`).

Facets stand beside the rows: trust, markers, who wrote it, attributes with an
enum or at most 12 values, and each relation as none or one and more. A facet
counts its values over the rows the other filters leave. Values of one facet add
up, facets narrow each other, and Shift-click leaves a value out. The rows also
filter by free text over title, id and attribute values, and, under More, by one
linked entity. The rail folds below 1100 px. The filters in force show as chips, with the matching `khub query`
command to copy where the CLI can say it. They are in the address: `q`, `rel` +
`to`, and `attr=<name>=<value>`, `count=<bound>` (`query --count`'s spelling,
`in:requirement.realized_in=0`), `status=<marker>`, `trust=<tier>`,
`by=<writer>` and `not=<kind>:<value>`, which may repeat, beside `sort` and
`dir`.

**The side panel.** A click on a row, on a change or finding of the review home,
or on a link of an entity page, reads that entity beside the view (`?open=<id>`). `j` and `k` move to the next and previous
row, or link of an entity page, Enter opens the page, Esc closes. A page opened
from a list keeps that list's breadcrumb and goes through it with `]` and `[`,
and Back leaves it in one step. Below 900 px a link opens the page.

**Marks.** Space marks the entity open beside a list for sign-off, and Mark for
sign-off is beside its verify command, there and on its page. Marks hold across
the workspace's lists: the marked bar counts them, says how many the view on
screen holds, and copies one `khub verify` line for each, under the reviewer's
name. A mark holds the content revision that was read: copying
asks for every revision again, and an entity that changed is left out and named.
Marks last as long as the browser tab, through a reload, and one goes once a
person's review holds.

**An entity.** It leads with its description. A review bar says the tier, who
reviewed it and when, who wrote it and why it carries each marker, and copies
the `khub verify` command. The page asks for the reviewer's name the first time
(one word, since `khub verify` refuses a name with a space) and keeps it in
the browser's local storage; that and the tab's marks are all it keeps. Where a review no longer holds, the page shows the
fields and body lines that changed since the version reviewed (more than 8 lines
of the body fold), or says why git cannot tell. The body is rendered from a block tree the server parses (a `mermaid` fence is drawn as a diagram in a sandboxed frame, its source one click below; a source that does not parse shows why): raw HTML
and comments are shown as text, only `http`, `https` and `mailto` links are
kept, a relative link to another entity's file becomes a link inside the page,
and so does a word or code span that is exactly an entity's id, or a slug only
one entity has, when it holds a `-` or a `/`. Links are listed
by relation and direction, each with its title, its one-line summary (its
`description`, else the opening of its body), its markers and its trust. Below
them, what is reached through other entities (as `neighbors` walks every relation,
two and three links out, both ways). Beside them, the attributes and the commits that touched the file,
each with the fields it changed against its parent (the newest 50 commits; git
fetches nothing). Text to paste into a terminal is quoted for the shell, and a
value holding a control character is not offered.

**The diagram.** Types joined by relations are framed together, with relations
running downward (sideways where one type is shown alone and that reads larger),
and types not linked to another type are gridded apart. A
relation to any type is drawn to the types it reaches, and to its own "any type"
box while it reaches none. A base relation is drawn where it is used. A relation
from a type to itself is a `↻` tag beside it. No box, tag, relation label or
frame overlaps another. A schema that cannot be drawn whole at a readable size
opens on the selected type, else the most connected one, with its neighbors;
Full map (or Esc) shows everything. Selecting a type or relation shows its
details (a type: its capture cue, its attributes and relations, the incoming
relations that declare no inverse, the inherited base folded away; a relation:
its declaration and its coverage) and fades everything outside its
neighborhood. Double-clicking a type opens its list. An address
`#/?sel=…` opens the diagram too.

The page loads nothing from the network and never writes.

## MCP server

`khub mcp` serves one workspace to an MCP host over stdin and stdout. It is for
a host that cannot run a shell, such as the Claude Desktop chat, or for an agent
that is given no shell on purpose. An agent with a shell uses the CLI.

The host starts the server. In a configuration that takes `mcpServers`:

```json
{
  "mcpServers": {
    "khub": { "command": "khub", "args": ["-C", "/path/to/workspace", "mcp"] }
  }
}
```

A desktop app may not see the shell's `PATH`; give `command` as an absolute path
if it does not start.

**Tools.** Each of these read commands is one tool, named `khub_<command>`:
`khub_status`, `khub_get`, `khub_review`, `khub_query`, `khub_run`,
`khub_search`, `khub_retrieve`, `khub_neighbors`, `khub_impact`, `khub_history`,
`khub_validate`, `khub_check`, `khub_stale`, `khub_recent`, `khub_layout`,
`khub_schema`, `khub_schema_types`, `khub_schema_show`, `khub_schema_edges`,
`khub_schema_base` and `khub_schema_diff`. No tool writes, and each says so with `readOnlyHint`. The
options that write on a read command (`query --save-as` and `--replace`;
`review --record`, `--by` and `--dry-run`) are not offered, and neither is
`doctor`, which [writes a probe file on Windows](#diagnosing-the-workspace).
`schema scaffold` and `schema conform` are not offered, because an extraction passes
its result as a file.

**Arguments.** An option is an argument under its own name with `_` for `-`
(`--max-bytes` is `max_bytes`), and a positional is one under its name in the
usage line (`id`, `text`, `type`, `name`, `target`, `path`). A repeatable one
takes a list. `khub_query` takes the `--<field>` filters as one object, `fields`,
whose keys the workspace's schema declares. A relative path resolves from the
workspace root.

**Results.** Each call runs khub with `--format json` in the workspace root, so
the answer is what the command prints.

| khub | The tool's result |
|---|---|
| exit 0, or exit 1 for a gate that failed | `structuredContent` holds the JSON document, and a text block holds the same bytes as printed. A failed `check` has `passed: false` and is no error |
| a `note:` or `warning:` line on stderr | one more text block each |
| exit 2 | `isError: true`, with the [error envelope](#failures) as text, or a usage error's message on its own |

An argument the tool does not take refuses as `unknown_argument`. One that is
missing, has the wrong shape or type, holds a NUL character or is too long for a command
line refuses as `invalid_argument`. khub does not run for either. A name that is
no tool is JSON-RPC error -32602.

Each tool declares an `outputSchema`. The records' `frontmatter` names the fields
the schema declares and leaves their values open, because khub returns a value
the schema refuses. A `tools/list` reads the schema again, so an edit to it shows
without a restart. A schema with so many fields that the list would pass 1 MiB leaves
their names out of it.

**Limits.** An answer larger than 1,048,576 bytes (1 MiB) is refused as
`answer_too_large`. When the tool has arguments that make the answer smaller, the
message names them, and it says to leave out `mentions` when a `khub_check` call gave
it. `khub_query`, `khub_recent` and `khub_search` take `limit`, `khub_retrieve` takes
`max_bytes`, and `khub_schema_show` is one type where `khub_schema` is all of them.
As many calls run at once as the machine has CPUs, and at most 8. The rest wait
their turn.

**Messages.** A message to the server is one line. The server answers a line it cannot
use with a JSON-RPC error and reads on.

| The line | The error |
|---|---|
| is not one JSON value, as when a message does not end on its line | -32700 with a null ID |
| is a batch (several messages in one array) | -32600 with a null ID, and none of its calls run |
| is no JSON-RPC 2.0 message, or nests more than 1,000 levels deep | -32600 with the ID the line gives, or null |
| has the ID of a request that waits for its answer | -32600 with a null ID |

**Protocol versions.** 2026-07-28 and the `initialize` versions back to
2024-11-05, without the batches that 2024-11-05 and 2025-03-26 have. A version before
2026-07-28 carries objects alone, so there a command that prints a list answers with
text only, and a tool whose result can be a list has no `outputSchema`. A request is on
2026-07-28 only when its own `_meta` says so; `initialize` opens 2025-11-25 at the
latest.

**Lifetime.** The server answers every request it has read, then exits 0 when
stdin closes. A request on 2026-07-28 that the client cancels gets no answer, as
that version asks. A cancelled call stops, along with the git it started, and so does
every call when the server gets SIGINT, SIGTERM or SIGHUP. The server then exits, even
when the client no longer reads. The server opens no socket. It refuses when stdin is
a terminal, and outside a workspace, with the reason on stderr and exit 2; stdout
carries protocol messages alone.

## Shell completion

`khub completion <bash|zsh|fish|powershell>` prints a completion script for that shell on stdout. It reads no workspace.

```bash
# bash 4.1+ with bash-completion v2 (macOS: brew install bash bash-completion@2)
d="${BASH_COMPLETION_USER_DIR:-${XDG_DATA_HOME:-$HOME/.local/share}/bash-completion}/completions"
mkdir -p "$d" && khub completion bash > "$d/khub"    # loaded on demand by every new bash
eval "$(khub completion bash)"                       # or: this session only (~/.bashrc for every one)

khub completion zsh > "${fpath[1]}/_khub"            # zsh, with compinit enabled
khub completion fish > ~/.config/fish/completions/khub.fish
khub completion powershell | Out-String | Invoke-Expression   # add to $PROFILE to keep it
```

**bash 3.2.** The script needs bash-completion, which macOS's stock `/bin/bash` 3.2 does not ship. There, `source <(khub completion bash)` silently loads nothing (bash 3.2 cannot source a process substitution), and even the `eval` form fails at the first TAB without bash-completion. Use a Homebrew bash 4.1+ as above.

The script holds no list of commands: at TAB time it runs `khub __complete <words…>`, so what it offers is always what the installed binary accepts. Nothing it offers is read from a workspace.

| TAB after | Offers |
|---|---|
| `khub`, a group (`schema`) | command and subcommand names, with their one-line help |
| `-` | the command's options |
| `-C`, `--workspace`, `-C<dir>` | directories |
| `--format` | the command's closed set: `text`/`json`, plus `ids` (`query`, `search`), `table`/`raw` (`get`); `tree`/`json` for `impact` |
| `wire --target` | `claude`, `agents`, `both` |
| `query --trust` | `unverified`, `machine`, `human` |
| `check --tier` | `machine`, `human` |
| `viz --aspect`, `serve --aspect` | `instances`, `schema`, `both` |
| `init` | the packaged presets, then a directory for PATH |
| `completion` | `bash`, `zsh`, `fish`, `powershell` |
| `--body-file`, `viz --out`, `import --type-map`, `schema conform` | files |
| `init --preset-source`, `export --okf`, `import --okf` | directories |
| anything else: types, ids, predicates, field values, numbers | nothing, and no file names |

Workspace-defined values (type names, ids, predicates) are not completed: that would read the workspace on every TAB. Candidates carry each command's one-line help; `KHUB_COMPLETION_DESCRIPTIONS=false` (or cobra's global `COBRA_COMPLETION_DESCRIPTIONS=false`) drops them. khub emits no cobra "active help", so `KHUB_ACTIVE_HELP` has nothing to turn off. `__complete` is hidden plumbing for the scripts, not a command to call: its output is cobra's line protocol (candidates, then `:<directive>`), it takes no `--format`, and it reads no workspace. `--install-completion`, which Typer apps carry, stays a usage error.

*Planned verbs (not yet shipped): `path`, `build`, `diff-preset`, `rename`. See the repo for status.*
