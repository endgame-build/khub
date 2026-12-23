# khub: Design Memo

## What It Is

khub is **an Open Knowledge Format (OKF) implementation that adds an ontology, a knowledge graph and an integrity gate to plain files in git**. It manages context for analytical and operational work. It gives an AI agent typed, validated, queryable context (structured memory it navigates and writes back to) instead of unstructured documents stuffed into a context window.

khub's Markdown entities are OKF concepts. OKF leaves links untyped and has no type registry. khub adds an ontology (typed entities and legal relations), a knowledge graph derived from the files with no database behind it, referential integrity on write, the graph-wide `check` gate, and the serialization formats and collections OKF's Markdown-only model lacks. Any workspace projects to a conformant OKF bundle. [OKF](#okf) below covers how khub reads and writes the format.

One generic engine: every entity is a Markdown file with YAML frontmatter, a `.json`/`.yaml` document, or a row in a single-file collection, held in git. A khub schema defines the entity types, their attributes, and legal relations, and is resolved in memory for validation. A Go core provides schema-validated CRUD and graph queries. A generic CLI (`khub`) and an agent skill are thin, schema-driven surfaces over that core.

**The schema is the operational setup.** It configures what a given hub is *for*. The engine knows nothing about engineering, consulting, or research; the schema does. Swap the schema, and the same engine becomes a different operational hub.

The product is two things at once:

1. A library of **canonical ontology presets** (the operational setup): `firm-ops` and `build-hub`. Each preset encodes a judgment about how to model one kind of work.
2. A **per-engagement workspace**: each engagement gets its own repo seeded from a preset, where agents and humans author entities and extend the schema as the work demands.

## Who It Serves

The **agent is the primary consumer**. khub exists to be the structured context an agent operates from: it reads typed context to act, and writes its results back as typed entities. The **human** authors the schema (the operational setup) and the seed context, and reviews.

Both are first-class, symmetric writers of the same graph through the same library, with no propose-then-approve gate: the schema and git are the gate. Because the agent is a named user, the agent skill is a required surface: it ships from the same repo as the CLI, in the Claude Code plugin and through `npx skills add`.

## The Engine

| # | Layer | Tech |
|---|-------|------|
| 1 | Source of truth | Markdown + YAML frontmatter, git |
| 2 | Ontology | khub schema (an Ossie ontology plus policy and storage), resolved in memory |
| 3 | Core | Go (`internal/`): validate / create / get / update / delete / link / query |
| 4 | Graph projection | In-memory ordered index; in-memory per-invocation FTS5 search; no persisted index or graph engine |
| 5 | Access | Generic CLI (`khub`) + agent skill; read-only loopback graph UI for humans |

The core is the only place logic lives. The CLI and skill are thin, schema-introspecting adapters over it. Adding or changing a type is an edit to the ontology, with no surface code changes.

### Schema

The domain layer is authored as an [Apache Ossie](https://github.com/apache/ossie)
ontology, not in a description logic and not in a language of khub's own. Two
arguments meet here. The first is the usual one against OWL as an authoring
surface: domain experts "are rarely versed in model or ontology development, and
do not know the formal languages or logic that express ontological concepts," and
asking one to work in OWL "may result in errors or omissions, or in the expert
becoming frustrated and losing interest entirely" (Westerinen & Tauber, *Ontology
Development by Domain Experts (Without Using the "O" Word)*, Applied Ontology, IOS
Press). Ossie fits how the expert works: a concept, its relationships, a sentence
that reads each one, and rules in a small SQL subset. The second argument is
that a schema no other tool reads is a private format. Ossie is the one
vendor-neutral standard for ontology and semantic-layer files, so the file khub
validates is a file other tools open. khub reads a profile of it, and what khub
knows and Ossie has no word for sits under `annotations.khub`; the profile is
specified in [`schema.md`](schema.md#authoring-a-type). The schema is split into
three layer files — `ontology.yaml` (the domain, as Ossie), `policy.yaml` (this
workspace's gates) and `storage.yaml` (where bytes land) — merging at load time
into one resolved contract. The `base` block (`type`, `status`, `author`,
`created`/`updated`, `tags`, the OKF fields and families, the `any → any` edges)
is khub's own plumbing and ships EMBEDDED in the binary, in khub's own
vocabulary, supplied to every resolve and never copied into a workspace; an
authored `ontology.base` is rejected outright — the base is not an authoring
surface. A type declares only its domain delta and overrides a base attribute by
redeclaring it. The split is what lets the domain file be a standard one:
`ontology.yaml` carries purely the domain.

```yaml
# core/ontology.yaml  (embedded in the binary — supplied to every resolve, never copied)
ontology:
  base:
    attributes: { type: {required: true}, status: {enum: [draft, stable, deprecated], default: stable},
                  author: {}, created: {type: date, required: true}, updated: {type: date},
                  title: {}, description: {}, resource: {}, tags: {type: list}, aliases: {type: list},
                  generated: {type: object, fields: {by: {required: true}, at: {type: datetime}}},
                  verified: {type: list, items: {type: object, fields: {by: {required: true}, at: {type: datetime}, rev: {}}}},
                  stale_after: {type: datetime}, sources: {type: list, items: {type: object, fields: {resource: {required: true}, …}}},
                  usage_window: {type: object, fields: {from: {type: datetime}, to: {type: datetime}}} }
    relations:  { related: {to: any, many: true}, references: {to: any, many: true},
                  depends_on: {to: any, many: true, acyclic: true},
                  supersedes: {to: any, many: true, acyclic: true} }

# firm-ops/ontology.yaml — purely the domain, an Ossie ontology
version: 0.3.0.dev0
name: firm-ops
ontology:
  - concept: Stage
    type: ValueType
    extends: [String]
    requires: ["Stage IN ('diagnose', 'prove', 'scale', 'complete')"]
  - concept: client
    type: EntityType
    requires: [client.name]
    relationships:
      - { name: name, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{client} is named {String}'] }
  - concept: project
    type: EntityType
    requires: [project.stage, project.client, project.owner]
    relationships:
      - { name: stage,  roles: [{ concept: Stage }],  multiplicity: ManyToOne, verbalizes: ['{project} is at stage {Stage}'] }
      - { name: client, roles: [{ concept: client }], multiplicity: ManyToOne, verbalizes: ['{project} is for {client}'] }
      - { name: owner,  roles: [{ concept: person }], multiplicity: ManyToOne, verbalizes: ['{project} is owned by {person}'] }

# firm-ops/storage.yaml — where bytes land
storage:
  client:  { layout: file,   path: clients }
  project: { layout: folder, path: projects }
```

khub validates natively from the resolved schema: `internal/schema` reads the Ossie ontology and khub's own layer vocabulary into one set of declarations, then shared runtime field and relation checks enforce it. There is no Pydantic runtime or separate compilation backend.

### Technology Choices

The concrete stack under the five layers. Each pick stays dependency-light and earns its place; the projection layer is swappable because it is derived.

| Concern | Choice | Why |
|---------|--------|-----|
| Schema | Ossie ontology + khub policy and storage → `ResolvedSchema` (the native resolver) | authors write concepts, relationships and rules; the resolver merges the base and produces the in-memory contract every surface reads |
| Validation | native (`internal/schema` reads both authored forms + runtime field/relation checks) | precise errors that feed `validate`; no generated code |
| Frontmatter | **`internal/canon`** — **`goccy/go-yaml`** parses, khub's own emitter writes | an edit rewrites only the tokens whose values moved, so key order, comments and the author's quoting all survive and `khub edit` produces a minimal git diff. The emitter reproduces ruamel.yaml byte-for-byte because the on-disk shape is a contract, not a preference |
| In-memory graph | khub's own ordered adjacency; **`gonum`** for strongly connected components | `impact`/`history` give blast radius and supersession chains; `check` reports one deterministic real cycle witness per cyclic component. Adjacency is insertion-ordered because walk determinism is contract |
| Projection | **FTS5** via **`ncruces/go-sqlite3`** | full-text search (`khub search`) builds one in-memory index per invocation and never goes stale. A pure-Go translated build keeps CGO off and all release targets cross-compile without a C toolchain |
| CLI | **`cobra`** + **`pflag`** | declarative commands, `--format json` for the agent, trees and tables for a human; the panel and table rendering is khub's own |
| Git history | `git` subprocess | `stale` and `backfill` batch file history reads where possible; git is present, so no library dependency |
| Tooling | **Go**, **gofmt**, **go vet**, **golangci-lint**, `go test` | a golden-corpus test runs khub against a firm-ops corpus snapshot and asserts it validates and checks cleanly (a functional cutover, judged on its own output) |

Go, shipped as a single static binary. It was a Python console script through 0.18.0; the rewrite removed the interpreter from every install. Agent skills, thin `SKILL.md` files over the same commands, ship apart from the binary: in the Claude Code plugin under `plugin/`, and through `npx skills add` for other agents.
### Principles (Invariants)

1. **Markdown is truth.** One entity equals one file in git. Audit, diff, PR review, and portability come for free.
2. **The graph is a derived projection,** rebuilt from the Markdown on demand. No graph database is ever the source of truth. Git-derived dates (`khub stale`) are read the same way.
3. **The schema is the contract.** Surfaces introspect the schema at runtime and never hardcode per-type knowledge.
4. **Relations are authoritative, from two sources.** A relation feeds the graph from an explicit role-named field the schema marks as an edge (the field name is the predicate, the value is the target), or from the derived inverse of such a field. Forward fields are stored single-sided on one entity; inverse edges are computed, never stored. (Deriving a parent edge from nested placement is not yet supported; a parent relation is an explicit edge.) Inline body links are navigational only; `check --mentions` suggests the edges a body names but no relation carries, and writes none.
5. **Structural integrity is not semantic truth.** khub guarantees an entity is well-formed and every relation resolves; it does not guarantee an assertion is correct. A schema-legal but false write validates. The backstop is attributable git history and `git revert`.

### Authoring and Integrity

- **Identity.** Each entity's **id is its slug**: one bare, human-readable token (`auth`, `initech-pov`) that names the file or folder on disk and identifies the node in the graph. No type prefix. Uniqueness is per type, `(type, slug)`, with the file path as the globally-unique key; a within-type collision is refused rather than suffixed, because minting reads no siblings — an id is a function of the schema and the entity's own fields, nothing else on disk. Typed relations resolve by their schema-known target type (`lives_in: api`); polymorphic (`any`-typed) relations take a bare slug too, qualified as `type/slug` only when a slug is ambiguous across types. An entity may declare other names in `aliases`: every ID lookup falls back to them once the slug misses, a write target named by one is stored as the real slug, and `check` fails an alias that names two entities. An external identifier rides along as a non-authoritative `source_id` alias (the ingestion path; [ingestion-conflicts.md](ingestion-conflicts.md) is its conflict and identity policy, designed, not yet built). A preset may also declare integration routing keys (e.g. a notes-tool folder id) as first-class attributes; the `source_id` alias is specifically for an external system's record id. Renaming a slug is not yet supported.
- **Storage layout is per-type config.** A type stores its entities as individual files or as a single-file collection. A preset sets the layout per type; an engagement can override it. Where bytes land is storage, not ontology, so moving an inventory is a `storage.yaml` edit plus a file move, which leaves the domain — and anything projected from it — untouched. `khub layout migrate` makes that move on a live corpus as one validated, journaled change, and the move is **diff-stable**, so storage is a choice that can be revisited, never a one-way door ([Storage migration](cli.md#storage-migration) says what that guarantees). How to declare layouts and path templates is in [`schema.md`](schema.md#storage-config-storageyaml); the on-disk contract for entity formats and collections is in [`cli.md`](cli.md#entity-formats), with the collection row model in [`collections-design.md`](collections-design.md). Placement never derives an edge: a parent relation is an explicit frontmatter edge, even where a path template nests a child under its parent's directory.
- **Write rules.** Referential integrity hard-fails on write: a relation to a non-existent target is rejected. A missing required field or relation does not block capture: the entity is still written; completeness is enforced later by `check`.
- **Lifecycle.** Every entity carries the OKF `status` (`draft | stable | deprecated`, default `stable`). `status: draft` is a manual publish switch the author sets. `add` writes no status by default, `--draft` writes `status: draft`, and `edit <id> status draft|stable` moves it ([`cli.md`](cli.md#author)); an absent status reads as `stable` and is never written, and no verb auto-promotes or auto-demotes. A truthy legacy `draft` reads as draft whatever `status` says until `khub upgrade` migrates it, so a 0.30.0 draft is never published by accident. `deprecated` carries no gate meaning. Read rows keep a derived `draft` flag. Completeness is computed from the schema and enforced by `check`, never inferred from this flag, so a published entity can be incomplete (`check` reports it active-but-incomplete) and a draft can be complete. A draft is unpublished: excluded from required-completeness, and it never satisfies another entity's required relation.
- **Standard fields.** Beyond `type` and `status`, an entity may carry OKF's optional `title`, `description`, and `resource` (the canonical URI of the underlying asset, khub's link-out), plus `author` (the creator, set once), `tags`, `aliases` and `created`/`updated`, and the OKF provenance and trust families: `generated` (`{by, at}`, the last writer), `verified` (review events), `stale_after`, `sources` (what the concept was derived from, as metadata, never an edge) and `usage_window`. Per-type fields and relations come from the schema. The firm-ops preset adds `owner` (→ person) as its own accountability edge, distinct from the core `author`.
- **The integrity loop** keeps the graph clean without manual policing. Draft status, orphan, and stale are core projection properties: every read includes drafts in scope and carries each entity's `stale`/`orphan` flag by default; `check`/`stale` gate on the same computation, so what a read shows is what the gate sees. The acceptance signals are three gates at three altitudes:
  - `khub validate`: one entity at a time — is it well-formed, and do its relations resolve.
  - `khub check`: the whole active (not `status: draft`) subgraph — completeness, connectivity and placement. Its findings, and which of them fail the gate, are listed in [`cli.md`](cli.md#reading-check-output).
  - `khub stale`: time — entities whose `updated` is past a threshold, dates read from `git log`.
- **Two stalenesses, kept apart.** Age staleness is inferred: the `updated` date (or git's last commit) is older than `stale_days`. Expiry is authored: `stale_after` says "this holds until then", and from that instant the entity is stale whatever its age. Reads carry one `stale` flag that either sets, `khub stale` names which in each row's `reason` (`age` or `expired`), `status` counts `stale` and `expired` separately and never sums them, and `check --stale` makes active expired entities fail the gate on request. No verb computes `stale_after` from an interval, for the same reason none auto-promotes a draft.
- **Provenance and trust.** Every write that changes an entity's content (body, declared fields, `status`, relations) stamps `generated: {by, at}`, the last writer. `by` comes from the actor ladder ([`cli.md`](cli.md#write-semantics)) and never from git identity: an agent in someone's shell would otherwise be stamped as them. Repair verbs never stamp. A review is a `verified` event `{by, at, rev}` that `khub verify` appends; `rev` hashes the content the reviewer saw, so a later content or status edit supersedes the review and a bookkeeping edit (tags, aliases, `stale_after`) does not. The tier (`unverified`, `machine`, `human`) is derived on every read from the current events and never stored; what counts is in [`cli.md`](cli.md#trust). A `verified` entry is a claim; `verify --commit` adds a signed git commit as the proof.

### Command Surface

The CLI is a thin, schema-introspecting adapter over the core library's verbs: create, get, update, delete, link, query. Every read command emits `--format json` for the agent or a Rich table for a human. The Claude Code skill maps agent intent onto these same commands as the agent's retrieval surface: `query`, `get`, the graph walks (`neighbors`/`impact`/`history`), and `search`.

**One input path, no prompts.** Every value arrives as a flag or an argument; a missing one is a usage error (exit 2). There is no wizard and no interactive confirmation: an agent cannot answer a prompt.

The shipped commands, their flags, output shapes and exit codes are specified in [`cli.md`](cli.md); this memo does not restate them. Four verbs are planned and not yet shipped:

- `khub path <from> <to>` — the shortest path between two entities.
- `khub build` — materialize the SQLite projection. Derived like every projection, so deleting it loses nothing.
- `khub diff-preset` — drift against the canonical preset, and promote-back (see [Deployment Model](#deployment-model-seeded-fork)).
- `khub rename <id> <new-slug>` — rename a slug and rewrite inbound references.

## Deployment Model: Seeded Fork

The hub repo (this repo) holds the engine, the canonical presets and the skills.

`khub init <preset>` scaffolds a fresh workspace. It copies the preset's three layer files into editable `.khub/{ontology,policy,storage}.yaml` (the base block stays embedded in the binary), then lays down the entity tree. After init the engagement carries no runtime dependency on the hub.

```
engagement-repo/
  .khub/
    config.yaml        # workspace config: preset provenance, command defaults
    ontology.yaml      # the domain: types, attributes, relations, capture cues
    policy.yaml        # workspace gates: required singletons, orphan exemptions, retention, waivers
    storage.yaml       # layouts, inventory paths, id prefixes, template links
    generated/         # stable workspace lock and upgrade recovery journals, gitignored
  …                    # the entity tree, wherever storage.yaml puts each type
```

The tree is illustrative: where each type's entities land is that type's storage config, specified in [`schema.md`](schema.md#storage-config-storageyaml).

Each schema file stamps provenance (`# khub-preset: engineering@1.0.0`). The engagement owns the three layer files outright: editing them (add a type in ontology, change an enum, move a type's inventory in storage) is the entire override mechanism, with no runtime tie to the hub — only the base block arrives from the binary, and it is not authorable: a type overrides a base attribute by redeclaring it. Pulling a preset improvement down, or promoting an override back up, is a planned sync mechanism: a layered git-subtree merge (the preset as a subtree plus an overrides patch), with `diff-preset` reporting the delta. Flattening is the current model; layering is the planned path.

## Build Presets

The shipped engineering setup is `build-hub`: fourteen types spanning product knowledge, architecture and the semantic model in one flat `knowledge/` tree. `build-lite` is an alias that resolves to it. The preset files are authoritative; see [`build-hub-preset.md`](build-hub-preset.md).

khub records durable requirements, decisions, architecture, and specs. Live delivery status and test execution stay in specialist tools and link back through `resource`.

## OKF

**OKF (Open Knowledge Format)** is the vendor-neutral substrate khub speaks: a git tree of `.md` concepts with a required `type`, cross-links, `index.md`, `log.md`. khub targets OKF 0.3. A workspace is a bundle, and `khub status` reports whether it is conformant and names every file that breaks it, so the flag is never a bare no; the rule is in [`cli.md`](cli.md#workspace). A Markdown file that is not an entity, such as a README, is no concept and costs nothing. khub's Markdown entities are conformant OKF concepts, so khub is an OKF implementation and extension: it adds a typed schema, typed relations and the graph, and it reads the OKF families (`status`, `generated`, `verified`, `stale_after`, `sources`, `usage_window`) as declared base attributes. It writes `generated` on every content change, appends `verified` through `khub verify` with one extension (`rev`, the content revision a review saw), and derives a trust tier from them on every read. `index.md` and `log.md` are navigation at any depth, never entities. Extra serialization formats and collections are khub's own; `khub reindex` writes the OKF `index.md`.

khub reads OKF in two modes. **Its own workspace is strict**: the schema is the contract, an unknown type is an error, and `validate` and `check` behave as documented. **An external bundle is read permissively** (`khub import --okf`, OKF §11's consumer side): a concept lands as a draft in the type its OKF `type` maps to, its frontmatter kept as written, unknown keys and key order included; an unknown type with no mapping, a document with no frontmatter and a broken link are reported, never fatal. What the bundle asserts is quarantined, not trusted: its `verified` moves to `okf_verified`, kept verbatim and never counted, so the concept reads `unverified` until someone here reviews it, and a relation value no entity answers to moves to `okf_unresolved`, so the write path's referential-integrity rule holds for import too. `generated` stays, as the producer's provenance claim. Identity follows the workspace: the id is minted by the type's scheme around the concept's file stem, as `add` mints one, and the stem is kept in `aliases`, so a lookup or a link by the old name resolves; an id is never guessed, suffixed or merged with an existing entity, and nothing is written back to the bundle. `khub export --okf` is the other direction, and the two round-trip: export's `# Related` section reads back into relations.
