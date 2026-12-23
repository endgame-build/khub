# khub

[![CI](https://github.com/endgame-build/khub/actions/workflows/ci.yml/badge.svg)](https://github.com/endgame-build/khub/actions/workflows/ci.yml)
![License: Apache 2.0](https://img.shields.io/badge/license-Apache%202.0-blue.svg)
![Go 1.26+](https://img.shields.io/badge/go-1.26%2B-00ADD8.svg)

**An [Open Knowledge Format (OKF)](https://github.com/open-knowledge-format/open-knowledge-format/blob/main/SPEC.md) implementation that adds an ontology, a knowledge graph and an integrity gate to plain files in git.**

khub gives an AI agent typed, validated, queryable context (structured memory it can navigate and write back to) instead of unstructured documents stuffed into a context window. The ontology is a typed schema of entities and the legal relations between them. The knowledge graph is derived from the Markdown, YAML and JSON files on demand, and no database stores it.

OKF stores knowledge as Markdown concepts with YAML frontmatter. The format is minimal by design. It has no schema registry, its links are untyped, and a reader must accept a broken link. khub's Markdown entities are OKF 0.3 concepts, and khub adds:

- **An ontology of typed entities.** A schema declares each type, its attributes and which of them are required.
- **Legal relations.** A relation is a named field, and the schema says which type it may point to.
- **A knowledge graph.** The relations are its edges. An agent filters entities by field and relation, and walks the edges in both directions.
- **Referential integrity on write.** khub rejects a relation whose target does not exist.
- **The `check` gate.** `khub check` reads the whole published graph and fails on an incomplete entity or a dangling relation, among [other findings](docs/cli.md#reading-check-output).
- **More storage formats.** Markdown with YAML frontmatter is the default. An entity can also be a `.json`/`.yaml` document or a row of a single-file collection.

Any workspace projects to a conformant OKF bundle. `khub export --okf` writes one, and `khub import --okf` reads one in as drafts.

![khub: an agent captures into a schema-bound graph that lives on disk as heterogeneous git storage](docs/img/architecture.svg)

One generic Go engine does the schema-validated CRUD and the graph queries. The `khub` CLI and an agent skill are thin, schema-driven surfaces over it. khub ships as one static binary with no runtime to install. The graph is a projection rebuilt from workspace files on each call; no database is ever the source of truth.

## What it does today

- **Author** — `add` / `get ID...` / `edit` / `link` / `unlink` / `remove`: schema-validated writes, referential integrity hard-fails, capture never blocked, minimal-diff round-trips. One `get` returns one record; multiple IDs return an all-or-nothing array in argument order. A templated type's `add` seeds the body from its template (`--no-template` opts out).
- **Find** — `query` (frontmatter + edge filters), `search` (BM25 full-text over titles, bodies, and fields: FTS5, built in-memory per call, never stale), `neighbors` / `impact` / `history` (graph walks), `recent` (what was touched lately, newest first, dated like `stale`).
- **Gate** — `validate` (per-entity well-formedness, including body structure against the type's template: required section headings as an ordered subsequence; per-section rules report as `gaps`, which never gate) and `check` (graph-wide over the published subgraph — completeness, connectivity, placement, body shape; [every finding and which ones fail the gate](docs/cli.md#reading-check-output)); `stale` reads git at entity altitude, row-accurate even inside collections.
- **Project** — `reindex` (OKF `index.md`), `export --okf` (an OKF 0.3 bundle another tool can read), `import --okf` (a bundle read in as drafts), `viz` (Cytoscape HTML), `backfill` (git-derived dates and scaffolding).
- **Store** — per-type `layout` (file / folder / collection / singleton) × `format` (md / json / yaml; collections take json / jsonl / yaml). A singleton is one fixed file whose slug is the type name (`khub get prd`). Non-md entities carry prose in a reserved `body` field. Declaring storage: [`docs/schema.md`](docs/schema.md#storage-config-storageyaml). `layout migrate` moves a type and its entities to another layout, format or path. Every existing-workspace mutation holds one workspace-wide lock from scan through publication; atomic writes preserve existing permissions and refuse workspace storage symlinks.
- **Scaffold** — presets are directories (`<name>/{ontology,policy,storage}.yaml` + `templates/*.yaml`); `khub init` copies them into `.khub/` and creates every missing md singleton from its template (creations only — an existing file is never touched); `khub init firm-ops <dir> --sample` adds a filled workspace with findings for `check` to report; `khub upgrade --dry-run` preflights the complete candidate and tails without workspace artifacts. A real upgrade publishes schema, templates and scaffolds transactionally, preserves edited files as `<name>.bak`, writes the version last, then refreshes wiring and `index.md` as non-fatal tails.
- **Extract** — `schema scaffold` / `schema conform`: the contract an outside extractor fills in from a document, and the check of what it returns. See [`docs/ingestion.md`](docs/ingestion.md).
- **Connect** — `mcp`: the read commands as MCP tools, for a host with no shell. See [MCP server](docs/cli.md#mcp-server).
- **Wire** — `wire`: link the schema into a project's agent files. Bare `wire` updates whichever of `CLAUDE.md` / `AGENTS.md` exist; `--target claude|agents|both` creates one. `CLAUDE.md` gets `@.khub/ontology.yaml` (+ policy/storage) imports, `AGENTS.md` a schema pointer, both with the command surface — so an agent reasons in the ontology with or without the CLI.

Full command surface and JSON contracts: [`docs/cli.md`](docs/cli.md). Feature history: [`CHANGELOG.md`](CHANGELOG.md). All documentation: [`docs/`](docs/).

## Quickstart

khub is a single static binary for macOS, Linux and Windows (amd64, arm64; Windows is experimental). The primary install is the npm package [`@endgame-build/khub`](https://www.npmjs.com/package/@endgame-build/khub) — one package carrying a prebuilt binary per platform behind a launcher that picks the matching one — pinned per repo, so everyone (and every agent) touching that repo runs the same khub:

```bash
npm install -D @endgame-build/khub                  # exact per-repo pin (required: later commands run it)
npx @endgame-build/khub init firm-ops ./my-hub      # scaffold .khub/ (+ templates, singletons), wire agent files
cd my-hub
npx skills add endgame-build/khub                   # the agent skills (Claude Code: the plugin, below)
```

With no version after the name, `npx @endgame-build/khub` runs the version `package.json` pins.

Upgrading a repo is a one-line `package.json` bump in a PR: any on-disk byte changes a release makes land in that reviewed commit, not in everyone's unrelated diffs. More in [`docs/getting-started.md`](docs/getting-started.md#install).

Author entities. Referential integrity hard-fails on write (a relation to a missing target is rejected), but a missing field never blocks capture:

```bash
khub add client  --name "Acme Corp" --industry manufacturing
khub add person  --name "Dana Lee"  --role partner
khub add project --title "Acme Diagnostic" --client acme-corp --owner dana-lee
```

Then walk the graph and gate it:

```bash
khub query --type project        # → project/acme-diagnostic, with orphan/stale flags
khub neighbors acme-diagnostic   # → its client and owner edges
khub check                       # graph-wide: relations resolve, nothing dangling → passed
```

Every read command takes `--format json` for an agent and prints a Rich table for a human.

**Headless by design.** Every input is a flag; a missing one is a usage error, never a prompt. khub carried an interactive wizard through 0.8.0 behind a gate that switched it off for agents, pipes, and CI — dead weight on exactly the invocation khub is built for. Removed in 0.9.0, along with the `--agent` flag that disabled it.

## Why not plain OKF, a folder of Markdown, a database, or a RAG store?

| Instead of… | What you give up |
|---|---|
| OKF without a schema | Links are untyped and no type registry exists, so a conformant bundle can hold a broken link or a concept with fields missing. khub checks both and still exports a conformant bundle. |
| A folder of Markdown / Obsidian | No schema, no typed relations, no integrity gate: nothing rejects a broken or dangling reference, and an agent can't walk the graph. |
| A database | Truth stops being git — no diff, no PR review, no plain-text portability — and the schema lives in migrations instead of one readable file. |
| A vector / RAG store | Retrieval is fuzzy and lossy: no exact relations to traverse, no completeness gate, and writes don't round-trip. |

khub keeps git as the source of truth, then adds a typed schema and a derived graph on top: exact reads, validated writes, and an integrity gate an agent can rely on.

## Schema

The khub schema is the contract: types, attributes, and legal relations, resolved in memory, with storage configured per type. The domain layer is authored as an [Apache Ossie](https://github.com/apache/ossie) ontology. How to write one: [`docs/schema.md`](docs/schema.md).

**The schema is the operational setup.** It configures what a given hub is *for*. Canonical ontology presets, one per domain (building and maintaining a system, consulting, research, operations), are the reusable IP. Each engagement gets its own repo seeded from a preset, where agents and humans co-author entities and extend the schema as the work demands.

## Presets

A preset is a canonical ontology for one domain — a directory holding its three layer files (`ontology.yaml` for entity types, attributes and legal relations; `policy.yaml` for workspace gates; `storage.yaml` for layouts and paths) and optional body `templates/`. `khub init` copies them into an engagement's `.khub/`, which agents and humans then extend as the work demands. The `base` block every entity carries (`type`, `created`/`updated`, `tags`, the OKF fields, the `any → any` edges) is embedded in the binary and supplied at resolve time — never copied into a workspace.

**Two presets ship today:**

- **`firm-ops`** — the operating graph of a consulting and delivery firm (client, project, person, opportunity, meeting, and more); see [`docs/firm-ops-preset.md`](docs/firm-ops-preset.md).
- **`build-hub`** — the knowledge hub of a build project: fourteen types (prd, arc42, capability, actor, use-case, requirement, adr, system, component, api, repo, dataset, metric, join) in one flat `knowledge/`; see [`docs/build-hub-preset.md`](docs/build-hub-preset.md). `build-lite` is an alias — `khub init build-lite` resolves to it and records `build-hub`. New to khub? Start with [`docs/getting-started.md`](docs/getting-started.md).

## Agent skills

khub ships two skills: `khub` (the read and write verbs) and `setup` (install the CLI, set up a project). They live in this repo under `plugin/skills/`, apart from the binary.

**Claude Code — the plugin.** The repo is a plugin marketplace. The `khub` plugin carries both skills and a small session mod. The mod draws a one-line band above the prompt with the entity count, what the session added, removed and edited, the draft count and the `check` verdict. In a verbose session it also draws each khub call Claude makes as a compact row. See [`docs/plugin.md`](docs/plugin.md).

```text
/plugin marketplace add endgame-build/khub
/plugin install khub@khub
```

To update the plugin later, run these from a shell, then start a new session or run `/reload-plugins`:

```bash
claude plugin marketplace update khub
claude plugin update khub@khub
```

**Every other agent — `npx skills`.** opencode, Cursor, Codex, Gemini CLI and any other agent that reads a `SKILL.md` get the two skills, with no mod. Needs Node and access to the repo:

```bash
npx skills add endgame-build/khub             # both skills, into the agents it finds
npx skills add endgame-build/khub -s setup    # only setup, on a machine with no khub yet
```

On a machine with no khub yet, install `setup` and ask the agent to set khub up.

**A host with no shell — `khub mcp`.** It serves the read commands as MCP tools over stdin and stdout, for a host such as the Claude Desktop chat. Setup and the tools: [MCP server](docs/cli.md#mcp-server).

**Status:** v1 engine shipped and in daily use on a live firm-operations corpus that cut over from hand-rolled scripts. Design rationale in [`docs/design-memo.md`](docs/design-memo.md); the collections row model in [`docs/collections-design.md`](docs/collections-design.md).

## License

Apache License 2.0 — see [`LICENSE`](LICENSE).
