# Schema

**How a khub workspace is configured: author it once, extend it as the work demands.**

A schema is three layer files under `.khub/`. The domain layer is an [Apache Ossie](https://github.com/apache/ossie) ontology, a vendor-neutral format other tools read too. The other two are khub's own:

| File | Layer | Carries |
|---|---|---|
| `ontology.yaml` | the domain | the types, their fields, relations and rules, as an Ossie ontology |
| `policy.yaml` | this workspace's gates | `required`, `orphan`, `path_refs`, `retention`, `waive`, `locked`, `locked_relations` |
| `storage.yaml` | where bytes land | `layout`, `path`, `format`, `id_prefix`, `id_date`, `id_ordinal`, `template` |

`khub init` copies a preset's three files into `.khub/`; you edit them directly, and they carry no runtime tie to the hub. The three reunite at load time into one resolved contract every command reads. `policy:` and `storage:` merge on their **top-level keys**, never on filenames, so one file may carry both. The Ossie ontology is a document of its own: an Ossie object accepts no key the specification does not define, so it holds no policy or storage block. Ontology declares which types exist; policy and storage only annotate them, and an entry for a type ontology never declared is a resolve error. See [`concepts.md`](concepts.md) for why the schema is the contract.

The split keeps `ontology.yaml` purely the domain: no paths, no gates, no khub plumbing. That is what lets it be a standard file. What khub knows and Ossie has no word for sits under `annotations.khub`, which the specification leaves open and asks other tools to keep as written.

## The base block is embedded, not copied

Every entity inherits these base attributes:

- `type` (text, required): the discriminator each kind pins its value on.
- `status` (`draft | stable | deprecated`, default `stable`): the OKF lifecycle. `status: draft` is the manual publish flag. An absent status reads as `stable` and is never written; any other value reads as unpublished (see [the CLI reference](cli.md#global-options)). A type may narrow `status` to some of these values or make it required, but a type that adds a value of its own, gives `status` another type, or sets a default outside these values is refused when the schema loads (`schema_error`): the fix is [`khub upgrade --no-schema`](cli.md#workspace).
- `author` (text): the creator, set once. `created` (date, required) and `updated` (date).
- The OKF fields `title`, `description` and `resource` (text; `resource` is the canonical URI, khub's link-out), plus `tags` (list) and `aliases` (list: other names an ID lookup resolves to, after every slug lookup misses; see [Lookup](cli.md#lookup)).
- The OKF provenance and trust families, all objects or lists of objects: `generated` (`{by, at}`, the last writer), `verified` (a list of `{by, at, rev}` review events; a single mapping counts as a one-item list), `stale_after` (a datetime), `sources` (a list of `{resource, id, title, author, usage_count, last_modified, usage_window}`, what the concept was derived from) and `usage_window` (`{from, to}`). khub writes `generated` on every content change it makes (see [Write semantics](cli.md#write-semantics)), `khub verify` appends to `verified` (see [Trust](cli.md#trust)), and a passed `stale_after` makes the entity stale whatever its age. A `sources[].id` and a body footnote `[^id]` cite each other, and `validate` reports either one alone as a gap.

An OKF timestamp (`generated.at`, `verified[].at`, `stale_after`, a source's `last_modified`, either window bound) is an RFC 3339 date-time with a `T` and an explicit offset, `Z` or `+hh:mm`, or a date alone, which means the start of that day in UTC (OKF 0.3 §5); `add` and `edit` store it as written. khub itself stamps `generated.at` and `verified[].at` as date-times, since a read compares the two (see [Trust](cli.md#trust)). A plain `datetime` field a preset declares keeps accepting a value without an offset, and a write still normalizes it. Four universal relations complete the base: `related`, `references`, `depends_on` and `supersedes`, each `to: any` and `many: true`, with `depends_on` and `supersedes` acyclic by contract. `supersedes` is OKF's `superseded_by` (§5.4) stored the other way round, on the replacement, so the graph keeps one forward edge; export writes `superseded_by` on the entity it replaces and import reads it back (see [`khub export` and `khub import`](cli.md#projection-and-output)). An OKF source entry is metadata, never an edge; a reference the graph should walk belongs in `references`.

The base is khub's own plumbing, not domain modelling, so it ships **embedded in the binary** (`presets/core/ontology.yaml`) and is supplied to every resolve — it is never written into a workspace, which keeps `ontology.yaml` purely the domain. Read the effective base with `khub schema base`. An authored `ontology.base` is **rejected** with a located error: the base is not an authoring surface (redefining it whole would silently change what `check`, `stale`, and the graph walks read), and the override mechanism is per-type, below.

A type overrides a base attribute by redeclaring it as a relationship of its own, or with a rule that names it: make `updated` required, make `title` required, relax `created` to optional. `status` keeps its lifecycle values (above). An override facet-merges (an unstated facet is inherited; an explicit `required: false` beats an inherited true); a redeclared `fields` or `items` replaces the base's whole, and so does a redeclared relation. One name cannot be both an attribute and a relation on a type; the schema refuses to load.

## Authoring a type

`ontology.yaml` is an Ossie ontology document, version `0.3.0.dev0`. A type is a concept of type `EntityType`. Each field and each relation is a relationship of that concept, and a rule says what is required.

```yaml
version: 0.3.0.dev0
name: demo
ontology:
  - concept: Trigger
    type: ValueType
    extends: [String]
    requires:
      - Trigger IN ('human', 'scheduled')
  - concept: use-case
    type: EntityType
    requires:
      - '"use-case".trigger'
    relationships:
      - name: trigger
        roles: [{ concept: Trigger }]
        multiplicity: ManyToOne
        verbalizes: ['{use-case} is triggered by {Trigger}']
      - name: served_by
        roles: [{ concept: component }]
        verbalizes: ['{use-case} is served by {component}']
        annotations:
          khub: { inverse: serves }
    annotations:
      khub: { when: someone describes what a user does end to end }
```

khub reads a profile of Ossie:

| Ossie | khub reads it as |
|---|---|
| `concept` with `type: EntityType` | a type |
| `concept` with `type: ValueType` | a named value type. It gives an attribute its scalar type through `extends` (`String` is `text`, `Integer`, `Decimal` and `Float` are `number`, `Date`, `DateTime` and `Boolean` are `date`, `datetime` and `bool`), an `enum` through `requires: X IN ('a', 'b')` and a `pattern` through `requires: REGEXP_LIKE(X, '…')` |
| relationship with one role played by a value type | an attribute. `multiplicity: ManyToOne` or `OneToOne` makes it a scalar. Without a multiplicity it is a `list`, with `items` unless the role is `String` |
| relationship with one role played by an entity type | a relation to that type. Without a multiplicity it is `many` |
| relationship with one role played by `Any` | a relation `to: any` |
| `requires: 'concept.name'` on the concept | `required` on that attribute or relation. It may name a base attribute the type does not redeclare. A name that matches nothing on the concept is refused (`invalid_schema`), and so is a base relation, which the type redeclares to require |

khub's own facets sit under `annotations.khub`, which Ossie leaves open:

| Where | Key | Meaning |
|---|---|---|
| concept | `when` | the capture cue |
| concept | `optional: [name, …]` | `required: false` over a base attribute |
| relationship | `attribute: { type, fields, items, … }` | the relationship is an attribute with this declaration, in the [attribute grammar](#khubs-own-vocabulary) of khub's own vocabulary. It is how an `object`, or a `list` with declared `items`, is written |
| relationship | `default` | an attribute's default |
| relationship | `to: [a, b]` | the types an `Any` role accepts, a union edge |
| relationship | `renamed_from` | the former names of the field or relation ([Renaming](#renaming)) |
| value type | `renamed_values` | the former values of its enum ([Renaming](#renaming)) |
| relationship | `inverse`, `acyclic` | as on a [relation](#khubs-own-vocabulary) in khub's own vocabulary |
| document | `version` | a preset's own version. The top-level `version` is the Ossie specification's |

A regular identifier in a rule matches without regard to case, and a double-quoted one matches exactly, so a name with a hyphen is written `"use-case"`. A pattern keeps khub's semantics, so the whole value must match.

A type may be spelled like a built-in except for case, such as `string` or `date`. khub quotes the name in every rule, so it reads back as the type. Another Ossie tool may still take it for the built-in, so rename such a type if other tools read the file.

Any other construct stays in the file as written and is not acted on, and [`khub schema`](cli.md#workspace) lists each one with the reason:

- a rule in another form, and a rule declared on the document or on a relationship
- `derived_by` anywhere, and `extends` and `identify_by` on an entity type
- a value type's supertypes after the first
- a relationship on a value type, and a relationship with no further role or with more than one
- a presence rule that names one of those relationships, or any relationship of a concept that has a supertype

What khub refuses:

- A key the Ossie specification does not define, and an unknown key under any `annotations.khub`, are `raw_linkml_smuggled`. Other annotation keys belong to other tools and are left alone.
- A concept declared twice, or named like a built-in, is `duplicate_type`.
- A document that states another specification version, or none, is `schema_version_unsupported`.
- A value type that extends no value type, a relationship declared twice on a concept, a base attribute redeclared as a relation (or the reverse), and a pattern RE2 cannot compile are `invalid_schema`.

## Renaming

A rename in the schema alone would hide what entities hold under the old name. Declare the rename, and khub moves the data.

| Where | Key | Meaning |
|---|---|---|
| relationship | `renamed_from: [owner, lead]` | every former name of this field or relation |
| value type | `renamed_values: { lib: library }` | each former value of the enum and the current value it became. It covers every field that uses the value type |

Both keys sit under `annotations.khub`. A field declared through `annotations.khub.attribute` takes them inside that declaration.

In this ontology `component` had a field `owner`, a relation `system` and a kind `lib`. They are now `team`, `platform` and `library`:

```yaml
- concept: ComponentKind
  type: ValueType
  extends: [String]
  requires: ["ComponentKind IN ('service', 'library')"]
  annotations: { khub: { renamed_values: { lib: library } } }
- concept: component
  type: EntityType
  relationships:
    - name: team
      roles: [{ concept: String }]
      multiplicity: ManyToOne
      verbalizes: ['{component} has team {String}']
      annotations: { khub: { renamed_from: [owner] } }
    - name: kind
      roles: [{ concept: ComponentKind }]
      multiplicity: ManyToOne
      verbalizes: ['{component} has kind {ComponentKind}']
    - name: platform
      roles: [{ concept: system }]
      multiplicity: ManyToOne
      verbalizes: ['{component} runs on {system}']
      annotations: { khub: { renamed_from: [system] } }
```

Preview the move, then run it:

```console
$ khub schema migrate
field component.owner → team: 1 entity
relation component.system → platform: 1 entity
value component.kind lib → library: 1 entity
migrated component/web (components/web.md): owner → team, kind lib → library, system → platform
saved query mine: owner → team
template .khub/templates/component.yaml: kind lib → library
reviews that lapse with the new names (1): component/web
dry run — nothing written; pass --execute to migrate

$ khub schema migrate --execute
```

The entity changes in three lines, and its comment stays:

```diff
-owner: ana # on call
-kind: lib
-system: core
+team: ana # on call
+kind: library
+platform: core
```

What the command does with each case, its options and its output are in [`cli.md`](cli.md#renaming-fields-relations-and-values). `khub upgrade` applies the renames a preset ships in the same way.

- **Rename again** by adding to the list. `renamed_from: [owner, team]` on `squad` covers entities under either name, and each old value maps straight to a current one.
- **Keep the declaration** until every branch cut before the rename is merged. While it is there, `validate` reports an entity that still uses the old name.
- **Change by hand** what else names the element: a path template, a `default`, a by-value `id_prefix`, `requires` and `optional`, and `locked_relations` in the policy. khub refuses to load the schema until each one has the current name. An upgrade changes them [by itself](cli.md#locations-and-upgrades) where it keeps the workspace's own.
- **Upgrade khub first.** khub 0.39.0 and older refuse a schema that holds either key, so everyone who works on the workspace needs a newer khub before the rename is merged. A plain `khub upgrade` with such a khub does not refuse. It puts the preset's ontology in place and leaves the edited one in `.khub/ontology.yaml.bak`.

khub refuses to load a schema whose rename could be read two ways (`schema_error`):

- a former name or value that the type or the enum declares again. So two names cannot swap in one step
- a former name that two elements of a type claim
- a former name that khub declares on every type, such as `description`. Move its values by hand
- a former value mapped to one the enum does not list
- a rename on a key inside an object field. khub renames only the fields and relations of a type

A type cannot be renamed this way, and no value changes its data type.

## How a value is read

khub types an unquoted value by the YAML 1.2 core schema, plus the additions the table marks, in every file and on every command. Quotes always make it text.

| Written | Read as |
|---|---|
| `true`, `false` | a boolean |
| `yes`, `no`, `on`, `off` | text |
| `0777` | the number 777. An octal is written `0o777` |
| `1e5`, `.5`, `.5e3` | a number |
| `1:30`, `_1` | text |
| `1_000` | the number 1000. The core schema reads text |
| `0b11` | the number 3. The core schema reads text |
| `-0x1F`, `-0o17` | the numbers -31 and -15. The core schema takes no sign there and reads text |
| `-.5e3`, `+.5e3` | text. The core schema reads a number; write `-0.5e3` for one |
| `2026-01-15`, `2026-01-15T10:00:00Z` | a date, a datetime. The core schema reads text |

A key follows the same rules, except that a decimal key such as `12e4` or `1.50` keeps the name it is written with. A whole number is named by its value, so `010:` and `10:` are one key, and a mapping that holds both does not parse.

A `date` or `datetime` attribute takes the quoted spelling too. A `bool` attribute takes `yes`, `no`, `on`, `off`, `1` and `0`, and `query --published true` and a lens `when` read `published: yes` as true, while `get` shows the word as written.

**A number, a boolean or a date in a `text` attribute is valid.** `title: 2026` is a title, and neither `validate` nor `check` reports it. A filter compares its printed form, so `query --title 2026` matches it. Quote the value to have `get --format json` answer a string.

When khub writes a string that YAML 1.2 or the older YAML 1.1 would read as another type, it quotes the string, so every YAML reader gets the text back. khub 0.38.0 and older read some values, keys and merges otherwise, most of them in Markdown frontmatter, and [`khub upgrade --dry-run`](cli.md#workspace) lists each one.

## khub's own vocabulary

khub also reads a domain layer written in its own vocabulary. Four places use it:

- **A workspace made by a khub older than 0.36.0.** Other commands [refuse it](cli.md#failures) until [`khub upgrade`](cli.md#workspace) converts it to Ossie. A workspace that declares types of its own converts with `khub upgrade --no-schema`, which keeps them; plain `khub upgrade` puts the shipped ontology in place, as it does for any workspace, and [refuses](cli.md#data-an-upgrade-would-leave-unread) when entities hold what that would drop.
- **A preset given with `--preset-source`.** `khub init` translates it, so the workspace always gets an Ossie ontology.
- **`annotations.khub.attribute`** in an Ossie ontology, which declares an object or a list's items in the attribute grammar below.
- **The embedded base block.**

khub tells the two forms apart by the `ontology` key. A list of concepts is Ossie, and a mapping with `entities` is khub's vocabulary. A workspace declares its types in one form, in one document.

A type is declared under `ontology.entities`, keyed by its name, carrying only domain semantics:

`attributes:` is a map keyed by name → `{ type?, required?, default?, enum?, pattern?, renamed_from?, renamed_values? }`. `type` is one of `text | number | date | datetime | bool | list` (default `text`). `enum` is a list of allowed values. `pattern` is a regex the whole value must match: Go RE2 syntax, anchored at both ends and case-sensitive. RE2 has no lookaround or backreferences, so a pattern using either refuses when the schema loads; in exchange a match runs in linear time, whatever the pattern.

An attribute's value may nest. `type: object` declares a mapping, and `fields:` declares its keys with the same grammar as `attributes:`, to any depth. `items:` on a `type: list` declares the list's element: a scalar spec, or an object with its own `fields`. `fields` applies only to an object and `items` only to a list; anywhere else the schema refuses to load. `validate` checks each declared nested key for `required`, `enum`, `pattern` and `type`, accepts keys the object does not declare unless `--strict` is set, and names a failure by its path, as in `verified[0].by is required`. A bare mapping where a list of objects is declared counts as that list's one element, so `verified: {by: human:ilya}` reads as `verified: [{by: human:ilya}]`. A list without `items` is unchecked, as before. One command-line string cannot spell a mapping, so `add` and `edit` refuse a value for an object or a list of objects with `value_shape` (exit 2) and leave the file alone; write those values in the entity file. A value for a list of scalars is split on commas and each element is checked against `items`.

```yaml
attributes:
  generated: { type: object, fields: { by: { required: true }, at: { type: datetime } } }
  verified:  { type: list, items: { type: object, fields: { by: { required: true }, rev: {} } } }
```

`relations:` is a map keyed by predicate → `{ to, many?, required?, inverse?, acyclic?, renamed_from? }`. The field name *is* the predicate. `to` names a single type, a list of type names (a union edge), or `any` (polymorphic). A relation is single-valued by default; `many: true` makes it multi-valued. `required: true` makes it a completeness requirement, enforced by `khub check` over the active graph. `acyclic` lives here, on the predicate, because it is a property of the domain — a hierarchy edge is acyclic by meaning, not by workspace preference.

The firm-ops preset, as it was written in this vocabulary, shows the shape:

```yaml
# ontology.yaml
ontology:
  entities:
    client:
      attributes:
        name:     { type: text, required: true }
        industry: { type: text }
        updated:  { required: true }          # override base: make updated required
      relations:
        partner:  { to: partnership }
    project:
      attributes:
        active: { type: bool, default: true }
        external_repo: { type: text, pattern: '^[a-z0-9-]+/[a-z0-9-]+$' }
      relations:
        client: { to: client,  required: true }
        owner:  { to: person,  required: true }
        team:   { to: person,  many: true }

# storage.yaml
storage:
  client:  { layout: file,   path: clients }
  project: { layout: folder, path: projects }   # projects/{slug}/_index.md
```

## Storage config (`storage.yaml`)

Per type, keyed by the type's name. khub reads these directly.

- `layout` — `file` (one entity per file, `{path}/{slug}.md`), `folder` (one entity per folder, `{path}/{slug}/_index.md`), `collection` (every entity of the type is a row in ONE file), or `singleton` (exactly one fixed file, 0..1 entity; the slug IS the type name, so `khub get prd` resolves it).
- `format` — `md` (the default: YAML frontmatter + prose body), `json`, or `yaml`. Collections take `json | jsonl | yaml`. A non-md entity is a single mapping; prose rides in a reserved `body` field.
- `path` — the inventory directory, relative to the workspace root (or the file, for a collection/singleton). A `file` type may give a path template, or a list of them, instead — see [Nested storage](#nested-storage-path-templates). A path or template whose file is `index.md` or `log.md` refuses when the schema loads, because OKF reserves both names for navigation.
- `id_prefix`, `id_date`, `id_ordinal` and `template` — below.

A type with no storage entry at all takes the default: one file per entity under a directory named for the type (`layout: file`, `path: <type>`), so an ontology-only schema resolves and runs. An entry that **does** exist must state its `layout` — a path with no layout is a half-statement, and silently defaulting it to `file` would turn a forgotten `layout: collection` into a directory of strays. A collection with no `path` stores at `{type}.{format}`; a singleton always needs its `path` — the exact file it lives at.

To change where a type with entities is stored, run [`khub layout migrate`](cli.md#storage-migration). It edits this file and moves the entities in one step.

## Nested storage (path templates)

A `file` type whose entities live below more than one directory gives `path` as a template: literal directories, `{name}` directory segments, and a file name.

```yaml
storage:
  epic:  { layout: file, path: ["work/{slug}/{slug}.md", "projects/{project}/work/{slug}/{slug}.md"] }
  story: { layout: file, path: ["work/{epic}/{slug}.md", "projects/{project}/work/{epic}/{slug}.md"] }
  blueprint: { layout: file, path: "spokes/{spoke}/architecture/{slug}.md" }
  spec:  { layout: file, path: "spokes/{slug}/spec.md" }          # the slug is the directory
```

- `{slug}` is the entity's slug and must appear at least once; placed twice, both places hold the same value. Every other `{name}` is a field of the entity. A template that ends in a directory gets `{slug}.<format>` appended, so `work/{epic}` means `work/{epic}/{slug}.md`.
- A segment is a whole placeholder or a literal, and the template starts with a literal directory. A placeholder never matches a hidden name (`.x`) or a vendored tree (`node_modules`).
- A list gives every place the type's entities may live. A slug is unique per type across all of them: a second file under a slug another file holds is `misplaced`, naming the holder.
- **A templated type claims a file only when its frontmatter `type` names that type.** Templates may therefore overlap — an epic and its stories share `work/<EP>/`, and a file there of some other type belongs to neither. A template may not overlap a plain layout, which claims every file in its directory whatever the file says; that is a resolve error.
- `add` fills each field placeholder from the entity's own field (`khub add story --title … --epic EP-1`); a relation value qualified as `type/slug` places its slug. Of the templates whose fields are all given, the one naming the most fields wins, the first declared on a tie. A missing field refuses with `path_field_missing` (exit 2, naming the flags); a value that cannot be one directory name (`..`, `a/b`, a hidden or device name) refuses with `invalid_path_value`.
- `check` reports an entity whose directory disagrees with a field its template names as `misplaced`, with `expected` where the field puts it. A field the entity leaves unset places nothing and is never a finding. Nothing moves files: after `edit --epic`, `git mv` the file.
- `khub schema` prints the template as `path` and every template as `paths`.

## Excluded paths (`.khub/ignore`)

`.khub/ignore` lists paths no scan reads, so an example corpus or test fixtures that declare a known `type` stay out of the graph: never an entity, a stray, or a misplaced finding. One pattern per line, a subset of gitignore:

```gitignore
# a directory, anchored at the workspace root
docs/examples/
# a file at the root
/notes.md
# no inner slash: a name at any depth
fixtures/
# `**` spans any number of directories
platform/**/phase8/
# `*`, `?` and `[…]` match within one name
*.draft.md
```

A `#` starts a comment only at the beginning of a line.

A trailing `/` matches directories only, and a matched directory excludes everything below it. Blank lines and `#` comments are skipped; negation (`!`) is refused rather than half-supported, as is a `..` segment or a malformed glob (`schema_error`, naming the line). The list is read with the schema, so every verb sees the same workspace. `add` refuses to write where the list excludes (`path_ignored`, exit 2), because the scan would never read the entity back. A path reference (`path_refs`) to an excluded file still satisfies a `to: any` relation — the file exists; it is just not an entity.

## Workspace gates (`policy.yaml`)

Per type, keyed by the type's name — what `check` demands of it in *this* workspace, and what `upgrade` may not take away.

- `required` — singleton-only: `check` reports a missing required singleton (e.g. a workspace without its `prd.md`).
- `orphan` — `orphan: true` declares that edge-less is this type's *expected* state, so `check` stops reporting its entities as orphans, `--strict` stops failing on them, `query --orphan` stops flagging them and the `status` count stops including them. Default `false`. Use it for a narrative root nothing points at by design: build-hub declares it on its two narrative singletons (`prd`, `arc42`), because every stored edge in that preset points *up* the durability ladder and the documents sit above its top — so orphan-ness there is a finding no authoring could ever close, and without the flag `check --strict` could not go green on a correct workspace. Unlike `required` this is **not** singleton-only: any type whose members are legitimately unwired may declare it, and a singleton that *does* carry relations is still swept. It removes no signal — a missing required edge is still reported by required-completeness, which names the field.
- `path_refs` — `path_refs: true` lets this type's relation values name a workspace file by its path (`references: [system/prd.md]`), for a corpus whose documents cite each other by path. A value that resolves as an id still does; one that does not is read as a workspace-relative path, an `#anchor` and a leading `./` dropped. If it is an entity's file, it is an edge to that entity, subject to the relation's targets. Otherwise, on a `to: any` relation, any existing file or directory satisfies it without an edge (`manifest.yaml`, `docs/guide.md`). A path to nothing dangles, and a write naming one is refused, as for an id.
- `retention` — `retention: { days: N, no_outbound: true }` is this type's end-of-life rule. `check` lists in its `retention` bucket every entity of the type whose date is more than `N` days old. The date is `updated`, else `created` — the first of the two that parses, so an impossible or empty `updated` falls back to `created` rather than hiding the entity. Unlike `stale`, retention reads no git history: an entity with neither date is never reported, and the way to keep one is to bump its `updated`. `days` is required, an integer of at least 1; `no_outbound` defaults to `false` and reads `yes`/`true` as every other schema boolean does. With `no_outbound: true` only an entity with no outbound edge is listed. Outbound means an edge stored on the entity that resolves — to any entity, a draft included, or through a path reference to an entity's file. An inbound edge does not count (its inverse is derived, never stored here), and neither does a self-loop, a value that dangles, or a path reference to a file that is no entity. Drafts are swept too, as for orphans, and so are collection rows. The bucket is informational, `--strict` included: the clock alone moves an entity into it, and a gate that turned red with no change to the workspace would fail every CI run the day a meeting turned `N` days old. khub never deletes anything — the `retention` bucket is a list for a human to act on, with `khub remove`. `khub schema show <type> --format json` prints the rule; the schema snapshot leaves it out, so `schema diff` does not show a retention change. `khub upgrade` keeps a `retention` rule the shipped `policy.yaml` lacks, as it keeps every per-type key of the workspace's own (see [`docs/cli.md`](cli.md#workspace)).

  Retention is not expiry: `stale_after` is a date an author writes on one entity, and `check --stale` can gate on it (`expired`); `retention` is an age rule the workspace declares for a whole type, and it never gates.

  ```yaml
  policy:
    meeting: { retention: { days: 90, no_outbound: true } }   # a meeting that recorded nothing, after a quarter
  ```

- `waive` — per-entity exemptions from `check`, each with the reason it is accepted. Keyed by the entity's slug, then by the `check` bucket it waives: `incomplete`, `orphans`, `dangling`, `body_shape` or `thin` — the findings that belong to one entity. A reason is required and may not be blank; any other bucket, a reason that is not a string, an entity naming no bucket (`x: {}` or `x:`), or an empty key (a plain `null:` or `~:`) is an `invalid_schema` refusal. Quote a slug YAML would read as something else — `'2024':`, `'0x10':`, `'true':` — or it is read as a number or boolean and turned back into text (`0x10:` is the slug `16`), and the waiver comes back stale.

  ```yaml
  policy:
    component:
      waive:
        cmp-legacy-billing:
          orphans: Retired; kept as the audit trail of the 2025 migration.
          dangling: Its owner team was dissolved; the edge is history.
  ```

  A waived finding is never hidden: it leaves its bucket, stops counting against `passed` (`--strict` included), and is listed under `waived` with the reason and the finding itself. A waiver covers its whole bucket for that entity — every dangling edge it holds, every body finding — so name the narrowest bucket that fits. A waiver that matches no finding is listed under `stale_waivers` — in ontology declaration order, then the order the waivers are written — and **fails** the gate: fix the finding and the waiver must go too, so an exemption cannot outlive what it was written for, and the file stays the list of what is deliberately accepted. Its `cause` is `no_match`, or `orphan_exempt` for an `orphans` waiver on a type declaring `orphan: true`. One exception keeps a draft toggle from moving the gate: an `incomplete` waiver on an entity that is present but `status: draft` is dormant — neither waived nor stale — since drafts are exempt from completeness; it applies again when the entity is published. `khub upgrade` keeps every `waive` block for each type the new ontology still declares, as it keeps every per-type key the shipped `policy.yaml` lacks. `waive` is `orphan: true` at entity granularity, and it changes `check` only — `query --orphan`, `status` and `validate` still report what they see. Findings with no single owning entity (strays, misplaced files, cycles, alias conflicts, the template and singleton buckets) cannot be waived.

- `locked` / `locked_relations` — load-bearing schema elements. `locked: true` holds the type; `locked_relations: [<predicate>, …]` holds predicates the type itself declares (a name listed twice counts once; a name it does not declare, a base edge included, is a `schema_error`). `khub upgrade` refuses a new schema that removes a locked element (`locked_removed`, exit 2, nothing written) unless the run names it: `--unlock <type>` or `--unlock <type>.<predicate>`. A removed type's locked predicates need their own unlock, so every locked element a migration drops is named. Only removal is held: a kept element whose facets change, or which the new release no longer locks, passes. An `--unlock` name that matches nothing is ignored. An unlock does not accept the loss of data: a removed element that entities hold also needs [`--accept-loss`](cli.md#data-an-upgrade-would-leave-unread). The lock reads the schema being replaced, so a preset marks what it ships as locked and a workspace may lock its own additions. A workspace-authored lock is a per-type key the shipped `policy.yaml` lacks, so `upgrade` carries it while the new ontology still declares the type (see [`khub upgrade`](cli.md#workspace)). A current schema that does not resolve keeps its locks: they are read leniently from the raw layer files, and a file too broken to parse that mentions `locked` refuses the upgrade (`locks_unreadable`). A hand edit of the layer files is not a migration and is never refused.

## Capture cues (`when`)

A type may declare `when` under `annotations.khub` of its concept — one line of domain language naming the moment to capture it ("a choice is made, rejected, or revisited between real alternatives"). `khub wire` renders every one of them into the managed block in `CLAUDE.md` / `AGENTS.md`, so an agent knows *when* to record without running the CLI; `khub schema show <type>` prints it too.

A cue is **pure domain language — never a file path**. For a singleton (edited, never added to), `wire` derives the edit target from the type's storage path at render time and appends it to the rendered cue (`— edit [knowledge/prd.md](knowledge/prd.md), never add a second`), so a moved file can never strand a stale link in the ontology. A test holds every shipped cue to embedding no markdown link.

## Ids (`id_prefix`, `id_date`, `id_ordinal`, in storage)

A minted id is `<prefix>-<YYYY-MM-DD>-<slug>`, with the prefix and the date each declared per type and each optional:

```text
<prefix>-<slug>                when the type declares id_prefix
<prefix>-<YYYY-MM-DD>-<slug>   … and id_date: true
<slug>                         when it declares neither
```

The slug is the slugified `name`, else `title`. Minting is a **pure function of the schema, the type, the frontmatter and that title** — it reads no siblings. The ordinal it replaced (`ad-004-…`) was `max(existing) + 1` over a directory scan, a read-modify-write that two branches, worktrees or agents each won: the filenames differed, so git merged both cleanly, `add` never saw a collision and `check` reported nothing. Now the same title mints the same id, which `add` refuses (exit 2, naming `--id`), and which git surfaces as an add/add conflict on one filename rather than two files that quietly coexist.

`id_date` exists because only a decision legitimately recurs under one title — "use Postgres" is decided, superseded and revisited, which is what `supersedes` is for. A registry of what currently holds (requirements, components, repos) is the opposite: a repeated title *is* a duplicate. So `add` refuses a name another entity of the type holds ([Write semantics](cli.md#write-semantics)), and exempts a type with `id_date`. The date is the day the id was minted (an explicit `--created` on the `add` dates it, so an imported decision keeps its real day) and it stays that; nothing checks it against `created`, which `edit` can rewrite — such a check would fire on every legitimate edit and on every `--id`.

`id_prefix` takes either a literal token, or a mapping that picks one by the value of another attribute; `id_date` is a flat sibling, so the two compose:

```yaml
# storage.yaml
storage:
  adr:
    id_prefix: ad                  # ad-2026-01-15-use-postgres
    id_date: true
  requirement:
    id_prefix: req                 # req-pay-by-card
  component:
    id_prefix: { by: kind, map: { service: svc, library: lib, external: ext } }
# ontology.yaml declares the deciding attribute:
#   component: { attributes: { kind: { enum: [service, library, external], required: true } } }
```

The by-value form puts the kind in the filename, which is where a mislabelled entity becomes visible. Its `by` must name an attribute of that type declaring an `enum`, and its `map` must cover exactly that enum's members — otherwise a legal value would mint no prefix, and the schema is rejected at resolve time rather than failing later on one unlucky entity. The cost is that the deciding attribute is no longer freely editable (khub has no rename), and that `add` **refuses to mint** while it is unset (`needs --kind <…>`; pass it, or name the entity with `--id`). That is why the shipped presets collapsed `requirement` to a literal `req`: `kind` became an ordinary field. Either key on a singleton is a schema error — its id is its type name, so it mints nothing.

An explicit `--id` is slugified and written as given. It is *not* exempt from the gate below, so on a type that declares a scheme an `--id` outside it is written and then reported. That is khub's standing split: writes capture, gates report. A type with neither `name` nor `title` and no `--id` refuses: the type-name fallback went with the ordinal, because without one it mints a single id per type.

`validate` holds every non-singleton entity to its type's scheme, one finding per slug on field `id`, three arms in order:

1. **prefix** — the slug must start with a prefix the type mints (declared prefixes tried longest first), and for the by-value form with the one its deciding attribute chose: a `svc-` file whose `kind` says `external` is `slug says 'svc-' but the schema mints 'ext-' for kind 'external'`. That disagreement is invisible to every other gate — the enum is legal, the relations resolve, nothing dangles. An unset deciding attribute reports nothing here; `check` names it as incomplete.
2. **date** — when `id_date`, the rest must open with `YYYY-MM-DD-`. Presence only, never absence: a title like "2026 07 28 audit" legitimately mints a date-shaped opening on an undated type.
3. **retired ordinal** — a surviving `NNN-` from the old scheme is rejected with a message naming `git mv`, unless the title itself slugifies to start with those digits ("404 handling" → `cmp-404-handling` is fine; "Public API" does not produce the `001-` in `cmp-001-public-api`), or the type declares `id_ordinal: true`.

`id_ordinal: true` is for a corpus whose ids are ordinals by its own convention (`system/decisions/001-n-repos-one-hub.md`) and whose references would all have to move with a rename. It only accepts: nothing mints an ordinal, so `add` still names the entity by its title or `--id`. The shape it prints is `[NNN]-slug`. Like the other id keys it is refused on a singleton.

The shape every message quotes (`ad-YYYY-MM-DD-slug`, `req-slug`, `svc|lib|ext-slug`, `slug`) is the same one `khub schema show <type>` prints as `id_shape`, so a reader fixing a slug against one is never told something different by the other.

build-hub declares the prefixes its docs use in prose (`cap-`, `act-`, `uc-`, `req-`, `ad-`, `sys-`, `cmp-`, `api-`, `rp-`) and dates only `adr`; firm-ops declares neither, so its ids are bare slugs.

### Migrating an ordinal corpus

`khub validate` reports every surviving `NNN-` id as an `id` error, so a corpus that has not been migrated fails the gate rather than drifting. There is no `khub migrate-ids`: a renamer cannot fix prose references, and it cannot fix external spec files whose frontmatter points in — both of which the docs actively encourage. Three loops cover the two presets; run them from the workspace root.

**firm-ops** strips the ordinal from every id. Folder-layout types (opportunity, project, partnership) are directories, so the directory moves:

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

**Decisions** (build-hub `knowledge/decisions/ad-`) substitute the ordinal with the file's own `created` date. On a dated type an unmigrated `ad-001-x` reports `slug carries no date — this type mints ad-YYYY-MM-DD-slug`, not the `git mv` message, because the date arm runs before the ordinal arm; this loop fixes both in one move:

```bash
for f in knowledge/decisions/ad-[0-9][0-9][0-9]-*.md; do
  [ -e "$f" ] || continue
  d=$(sed -n 's/^created: //p' "$f" | head -1)
  git mv "$f" "$(dirname "$f")/$(basename "$f" | sed -E "s/^ad-[0-9]+-/ad-$d-/")"
done
```

**Every other prefixed type** strips the ordinal, and requirements also rewrite their three prefixes to one — the only move that changes the leading token:

```bash
for f in knowledge/components/cmp-*.md knowledge/capabilities/cap-*.md; do
  [ -e "$f" ] || continue
  git mv "$f" "$(echo "$f" | sed -E 's#/([a-z]+)-[0-9]+-#/\1-#')"
done
for f in knowledge/requirements/{fr,cst,br}-[0-9][0-9][0-9]-*.md; do
  [ -e "$f" ] || continue
  git mv "$f" "$(echo "$f" | sed -E 's#/(fr|cst|br)-[0-9]+-#/req-#')"
done
```

None of these fix references. After renaming, `khub check` names every edge that no longer resolves — fix those with `khub link`/`khub unlink` (or `khub edit`), run `khub reindex`, then grep your prose and any external spec frontmatter for the old ids yourself. Two ids that differed only by ordinal (`fr-001-x` and `cst-001-x`) collapse onto the same `req-x`; the second `git mv` refuses rather than clobber, and you decide which title to change.

## Body templates (`template`, in storage)

A template is small YAML in `.khub/templates/`. One file is both the scaffold `add` seeds from and the contract `validate` and `check` hold the body to, so the two cannot drift apart:

```yaml
title: PRD                      # optional; the init-created singleton's title
hint: one statement             # optional; leads the body as a comment — for a type with no headings
sections:
  - heading: Vision             # required unless `optional: true`
    hint: one paragraph         # rendered as an HTML comment placeholder
    word_count: {min: 25, max: 200}
  - heading: Alternatives
    optional: true              # may be absent; fails nothing
    hint: what else was on the table
  - heading: Decision
    text: |                     # optional literal pre-filled markdown
      Nothing here yet.
    required_text: ["we chose"]                 # a literal, matched case-insensitively
    forbidden_text: [{pattern: '\btbd\b'}]      # or a regex
  - heading: Building Block View
    code_blocks: [{lang: mermaid, min: 1}]      # omit `lang` to count every fenced block
lenses:
  - code: alternatives
    name: A real alternative, not a strawman
    instruction: |
      Name what else was genuinely considered and what it would have cost.
```

`khub init` flattens the preset's `templates/` dir into `.khub/templates/` (an editable workspace copy, like the schema files themselves; `khub upgrade` refreshes it, backing an edited copy up to `<name>.bak`; both leave out a template no type of the workspace reads), creates every missing md singleton from its template, and `khub add` seeds new bodies from it — every section, optional ones included, each heading followed by its hint as a comment, the top-level `hint` leading (`--no-template` opts out, and is refused on a type whose template has a required heading). A type with no template, or one declaring `sections: []`, has no heading contract and any body passes; the `hint` and the lenses are what such a file carries instead.

Which template a type reads is settled in storage:

```yaml
storage:
  rfc:  { layout: file, path: rfcs, template: decision }   # explicit name
  adr:  { layout: file, path: adrs, template: decision }   # two types, one template
  memo: { layout: file, path: memos, template: false }     # explicitly untemplated
```

- `template: <name>` names the file stem (`.khub/templates/<name>.yaml`) — a **name, never a path**, so templates stay in one directory and two types can share one. A declared name pointing at nothing is a `check` finding (`missing_templates`), naming the type and the file — capture is never blocked, so a broken template link never takes `add` down with it.
- The key belongs only where a body does: declaring `template` (or `template: false`) on a collection or non-md type is a schema error — nothing ever reads a body template there, so the config would be dead weight `check` could never act on.
- Undeclared keeps the standing convention: a file named for the type (`adr` → `adr.yaml`) templatizes it, and its absence just means "not templated".
- `template: false` opts out even if a conventionally named file exists — the opted-out type still claims its conventional stem, so keeping the file around is not a finding.
- A template file **no** type claims — usually a renamed one, which would otherwise silently disable both scaffolding and the body contract — is a `check` finding (`stray_templates`) and fails the gate.

### Shape is an error, content is a gap

**The heading contract is presence and order of the non-optional declared headings, and nothing else.** A gate that fires on ordinary writing gets routed around instead of fixed, so all of these pass: extra `##` sections anywhere; anything deeper than `##`; numbering (`## 1. Context` and `## 2.1) Context` both satisfy `Context` — the separator is what makes it numbering, so `## 2026 goals` keeps its digits and can be declared verbatim); a heading that says more than asked (a declared `Context` is satisfied by `## Context and scope`); any prose, code or fenced blocks between headings. A `##` inside a code fence or an HTML comment is content, not structure — it satisfies nothing and displaces nothing. Two things fail, both `body_shape`: a required heading that is **absent**, and declared headings **out of declared order**. Shape means the document is not what it claims to be, so it is an error in `validate` and fails `check`.

A section may also say what belongs under it: `word_count: {min, max}` (prose only), `required_text` / `forbidden_text` (literals matched case-insensitively, or `{pattern: <regex>}` — the same RE2 engine as attribute patterns, but unanchored and case-insensitive; start the pattern with `(?-i)` to match case) and `code_blocks: [{lang, min, max}]` (neither bound is implied by the other; a rule with neither is refused rather than accepted and left inert). Every violation is one `body_rule` **gap** — in `validate`'s `gaps`, in `check`'s `thin` — and none of them fails a gate, not even `check --strict`: content means it is that document, unfinished. Rules read what the author wrote: fenced code and HTML comments are excluded, so a scaffold hint never satisfies a `required_text` and a forbidden phrase inside a code sample is not a hit; `word_count` counts each CJK character as a word. **An empty section is skipped** (unless it holds a fenced block) — unwritten is not badly written, and every section of a freshly scaffolded document is empty, so a minimum that fired there would mean `add` handed back a document already in violation. The key names are [mdschema](https://github.com/jackchuka/mdschema)'s where they overlap. Reserved keys (`repeat`, `pattern`, `images`, `lists`, `tables`, `min_tokens`, `max_tokens`, `budget`) are refused with a clear error rather than ignored, and a template that does not parse is a `template_invalid` finding against the type, never a crash: it silences only that type's `body_shape` and `body_rule`, and `add` seeds an empty body, so capture continues while you fix it.

### Every section a type gains after it ships is `optional: true`

A required heading added to a shipped template turns every existing body of that type into a `body_shape` error the moment the workspace runs `khub upgrade` — a green corpus goes red with no edit of its own. So the standing rule for the shipped presets, and the sensible one for a workspace's own templates: the headings that carried the contract when the type shipped stay required; anything added later is `optional: true`, and anything a template starts asking of the prose is a rule (a gap), not a heading (an error). Optional sections are still scaffolded — declaring one optional says it may be absent from a finished body, not that an author should have to remember it exists — and a heading you have nothing to say under may be deleted. The one exception the shipped presets took: the arc42 and prd headings were renamed to the names a reader outside khub already knows (see the CHANGELOG map), and a rename is a break by construction.

### Lenses

A template may carry `lenses:` — review questions for whoever is reading the document. khub resolves which apply, orders them and prints them beneath the per-section word counts of `khub validate <type>/<slug>` (as `lenses` and `body` under `--format json`, computed only for a single named entity); it never answers one. [`khub review`](cli.md#review) asks the open ones as one prompt and records the answers, and only `check --require-lenses` turns an open lens into a finding. The judgement is the reader's, and the point of a lens is that the reader can disagree with it.

```yaml
lenses:
- code: measurable
  name: A number and its measurement
  when: {kind: non-functional}   # optional; frontmatter this lens applies to
  after: single                  # optional; another lens code, or a list, for ordering
  section: Decision              # optional; a heading this template declares
  instruction: |
    Look for the value, the unit, where it is measured, and what enforces it.
    An adjective is not a bound.
```

- `when` reads frontmatter with the schema's defaults filled in, so it can filter on a field nobody had to write; a value, or a list of them, is compared as the scalar would be written to disk, so `active: true` in a lens meets `active: true` in a body whether either arrived as a bool or as text, and `when: {status: stable}` meets an entity that never wrote a status. The field must be one the type declares (attribute or relation), and `section` must name a declared heading: a typo in either would apply to nobody, forever, with nothing to report it, so both are `template_invalid`.
- `after` orders: lenses come out in declaration order, adjusted so every `after` holds (a stable topological sort — two lenses with no ordering between them keep their written order). An unknown code, a repeated code or a cycle is `template_invalid`.
- `name` defaults to `code`; `instruction` is printed verbatim, indented, one lens per block.

This page shows how to author a template. The template keys, how bodies are judged and the findings they raise are specified in [`cli.md`](cli.md#body-templates), as are the on-disk contract for [entity formats](cli.md#entity-formats) and [collections](cli.md#collections); the [finding table](cli.md#reading-check-output) lists every body finding beside the rest.

## Extend

Editing the `.khub/` layer files takes effect on the next command, with no build step, because every command resolves and introspects the schema at runtime. Adding a type (a concept in the ontology), changing an enum (the `IN` rule of its value type), or moving a type's inventory (storage) is the entire override mechanism, and no surface code changes.

Inspect the effective schema with `khub schema` (full), `khub schema types`, `khub schema show <type>`, `khub schema edges`, and `khub schema base` (the embedded base block). For a complete worked schema, read the [firm-ops preset](firm-ops-preset.md).

## Open schema and `--strict`

khub enforces the schema-declared subset and leaves the rest alone. A declared field is checked against its type, enum, pattern, and cardinality; a relation to a non-existent target is rejected on write. Any key the schema does not declare is accepted, validated against nothing, and preserved verbatim on round-trip, unless the schema declares it as a [former name](#renaming). `--strict` (on `validate`, `add`, and `edit`) closes the schema and rejects unknown keys, for when you want a closed contract. An object attribute that declares `fields` is closed with it, and one without `fields` stays open. The rule is in [Validation and open schema](cli.md#validation-and-open-schema).
