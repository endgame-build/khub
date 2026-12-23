# build-hub preset

**One preset for a build project: types that say what the product is, who uses it and what they do, what must hold, why, what exists, who owns it, and what talks to what.** Nothing in flight. A documented ladder for the types that come back only when a question needs them.

The preset is the merge, made in 0.6.0, of the old `build-hub` (seventeen types) and `build-lite` (six). 0.7.0 moves the lifecycle onto the OKF base `status`, so adr records its choice in `decision` and api and repo drop their own `status`. Six of its types, `prd`, `arc42`, `requirement`, `adr`, `component` and `repo`, are what `build-lite` 0.3.0 shipped and kb 0.14.0 still ships; the other five are new in 0.6.0.

The preset is the source of truth for its schema. The tables between `GENERATED` markers on this page are generated from `khub schema --format json` against a workspace seeded from it; regenerate them with `go run ./parity/tools/presetdocs` (it builds khub fresh from the checkout), and CI fails when they drift from `presets/build-hub/`. The prose around them is written by hand.

<!-- BEGIN GENERATED summary -->

Preset version **0.8.0**. 14 entity types, and 18 relation predicates: 14 declared by the preset and 4 from the base block. Computed inverses, never stored: `superseded`, `serves`, `consumed_by`.

Every type also carries the base block, which is embedded in the binary (`khub schema base` prints it):

- **Base attributes**: `type`, `status`, `author`, `created`, `updated`, `title`, `description`, `resource`, `tags`, `aliases`, `generated`, `verified`, `stale_after`, `sources`, `usage_window`.
- **Base edges**: `related` → any (many); `references` → any (many); `depends_on` → any (many, acyclic); `supersedes` → any (many, acyclic).

<!-- END GENERATED summary -->

```bash
khub init build-hub ./my-hub
khub init build-lite ./my-hub    # the same preset; build-lite is an alias
```

## What earns a slot

A type is here only if it is **referenced by id from elsewhere, walked as a graph, or gated by `check`**. Everything else has a cheaper home: prose a human reads start to finish is a body section, a fact stored once and read once is an attribute, and anything that churns with the code is a file in the repo linked via the base `resource`.

What is in flight (a feature spec, a plan, a work package) is not here at all. The framework that runs the build owns it and its directory; two tools writing one directory is one too many. An external spec points *in* through its own frontmatter (`use_cases: [uc-…]`, `requirements: [req-…]`, `decisions: [ad-…]`); khub neither scans it nor resolves those ids.

## The questions it answers

| Question an agent asks mid-build | Type |
|---|---|
| Who is this for, and what can they do? | `actor`, `use-case` |
| What does the product do, at map level? | `capability` |
| What must hold, and where does it hold? | `requirement` |
| Why can't I do X? | `adr`, via `affects` |
| What exists, who owns it, may I build on it? | `component`, with `owner`, `lifecycle`, `tier` |
| Which system is this in, and what do we sit on outside? | `system`; a vendor is a `component` with `kind: external` |
| What is promised, and who consumes it? | `api` |
| Where does the code live? | `repo` |
| What is this product, and how is it shaped? | `prd`, `arc42` |
| What does this number mean, and which tables does it read? | `metric`, `dataset`, `join` |

## Layout

One knowledge root. Every type of the hub proper is a directory of markdown files with a lowercase prefixed slug, minted from the title; only `adr` carries a date, because a decision legitimately recurs under one title and a registry entry does not. The semantic layer is one file: `dataset`, `join` and `metric` are the items of an Apache Ossie semantic model at `knowledge/semantic.yaml`, named as Ossie names them.

```
knowledge/
  prd.md                  # singleton — product source of truth; check fails without it
  arc42.md                # singleton — the architecture narrative
  capabilities/           # cap-<slug>
  actors/                 # act-<slug>
  use-cases/              # uc-<slug>
  requirements/           # req-<slug>
  decisions/              # ad-<YYYY-MM-DD>-<slug>
  systems/                # sys-<slug>
  components/             # cmp-<slug>
  apis/                   # api-<slug>
  repos/                  # rp-<slug>
  semantic.yaml           # the Ossie semantic model: datasets, relationships (joins), metrics; written by its first `add dataset`
index.md                  # the whole corpus in one file — written by init, refreshed by reindex
```

**Slugs are lowercase.** `add --id` slugifies whatever you pass, and lookup tries the exact slug before folding case. Minting reads no siblings, so two branches minting the same title collide on one filename instead of numbering past each other. The scheme is in [`schema.md`](schema.md).

## The types

Every md type ships a body template; headings a type gained after it first shipped are `optional: true`. Each type also carries the base block listed above. These bullets are the hand-written reading copy and sit outside the generated gate; the exact fields, enum values and edges are in [Type reference](#type-reference).

- **prd** (`knowledge/prd.md`, singleton, `required: true`) — the product source of truth. Template: Document Purpose*, Vision, Target Users, Glossary, Features, Non-Goals, Deferred*, Success Metrics, Roadmap*, Alternatives & Recommendation*, Open Questions*, Assumptions Index*, Grounding Evidence*. Lenses: `scope`, `journeys`, `metrics`, `assumptions`. Absorbs the old hub's roadmap and glossary as sections.
- **arc42** (`knowledge/arc42.md`, singleton) — arc42's twelve sections under docs.arc42.org's names; the domain data model lives under Crosscutting Concepts as an ERD. Lenses: `direction`, `deferred`.
- **capability** (`knowledge/capabilities/`) — a coherent chunk of product value, the map every other record hangs off. Title only. Use cases belong to one; requirements are placed in several. This is also facet's join key (`FUNC-*`). Template: a hint plus optional Scope; lens `named` (a capability is a noun phrase a customer would recognise, not a component name).
- **actor** (`knowledge/actors/`) — a human role. Title only; a persona is its body. Template: optional Goals, Permissions. Automated triggers are not actors: a scheduled or event-driven use case carries `trigger` instead of an actor called "System".
- **use-case** (`knowledge/use-cases/`) — one goal one actor achieves, or a longer flow; the length lives in the body. A required `trigger` says whether a human, a schedule, an event or an external call starts it. Edges: `actor`, `capability`, and `served_by`, the components that serve it. Template follows facet's use-case block: Preconditions, Main flow, Alternative flows*, Exception flows*, Postconditions. Lenses: `actor` (when `trigger: human`, the flow names who performs it), `served` (every step in the main flow names a component that exists in `served_by`), `observable` (postconditions can be checked from outside).
- **requirement** (`knowledge/requirements/`) — a rule the system must satisfy or never violate. A required `kind`, and an optional `enforcement`: what holds the rule up, and what breaks it silently. Edges: `capabilities`, `use_cases`, `realized_in`. Template: no headings, one statement, EARS-friendly. Lenses: `single`, `testable`, `measurable` (when non-functional), `violation` (when constraint), `realized`. `kind: constraint` and `kind: non-functional` absorb the old hub's boundary and quality-attribute; `kind: business-rule` absorbs facet's rules, whose type becomes a tag.
- **adr** (`knowledge/decisions/`) — any decision record, product or technical: a choice made, rejected or revisited between real alternatives. A required `decision`. Edges: `supersedes`, an earlier adr (the adr's own narrowing of the base `supersedes` every other type carries to any type), and `affects`, anything (the blast-radius query that earns the type). Dated id. Template: Context, Alternatives*, Decision, Consequences, Prevents*. Lenses: `alternatives`, `consequences`, `reversal`, `rule`, `proposed`.
- **system** (`knowledge/systems/`) — a group of components with one owner and one boundary: C4's software system, Backstage's System. Title and `owner`. No stored edges of its own; `component.system` points at it, and a system's components are that edge walked inbound (`khub neighbors <sys> --in --predicate system`). A one-system workspace never creates one and loses nothing. A vendor is not a system: it has APIs, not components we can name, so it stays a component with `kind: external`.
- **component** (`knowledge/components/`) — a part of the system that can break, be owned, or be swapped. A required `kind` (service, library or external), plus `stack`, `owner` (text, slug form), `lifecycle` and `tier`. Edges: `system`, `repo` (ours only; an external has no codebase), and `consumes`, the APIs it calls. Base `depends_on` carries component → component and component → external component, which is what makes *what breaks when this vendor changes* a graph walk. Template: optional Responsibilities, Interfaces, Operational notes. Lenses: `boundary`, `blast` (when external), `located` (when service or library), `owned` (an ownerless component is the gap a catalog exists to expose).
- **api** (`knowledge/apis/`) — an interface a component promises: a required `kind`; its lifecycle is the base `status`. Edge: `provider` (required, so `check` catches an API nobody owns; a vendor API's provider is the external component). Consumers are the computed inverse of `component.consumes`. The machine spec (OpenAPI, AsyncAPI, a schema) stays a file linked via `resource`; policy prose (versioning, auth, idempotency) is the body. Template: optional Versioning, Auth, Idempotency. Lenses: `spec` (a stable API names its spec file), `consumed` (the consumers are in the graph).
- **repo** (`knowledge/repos/`) — a codebase in the registry: `repo` as `org/name` (the pattern is loose; tighten it to your org); its lifecycle is the base `status`, and `status: deprecated` marks an archived codebase. `component.repo` must resolve here. Template: optional What lives here, What does not. Lenses: `remote`, `archived`.
- **dataset**, **join**, **metric** (`knowledge/semantic.yaml`, one Ossie semantic model) — the semantic layer: the tables the business reads, how they join, and how each number is computed. Each is an item of the model, kept as Ossie writes it and readable by any Ossie tool; its name is its id, and khub's own fields (status, reviews, links) sit in the item's KHUB entry. A dataset carries its fields and its own metrics, so a review covers it whole; a join's `from` and `to` and a metric's `computed_over` are edges to datasets. The model holds definitions only, never data. See [`collections-design.md`](collections-design.md) and [`cli.md`](cli.md) for the format.

## Relation vocabulary

Every stored edge points *up* the durability ladder and lives on the entity being born; the inverse of each is computed at read time and never written. The field name is the predicate; the verb is how to read it.

<!-- BEGIN GENERATED relations -->

| Predicate | From | To | Many | Required | Acyclic | Inverse |
|---|---|---|---|---|---|---|
| `actor` | use-case | actor | no | no | no |  |
| `capability` | use-case | capability | no | no | no |  |
| `served_by` | use-case | component | yes | no | no | `serves` |
| `capabilities` | requirement | capability | yes | no | no |  |
| `use_cases` | requirement | use-case | yes | no | no |  |
| `realized_in` | requirement | component | yes | no | no |  |
| `supersedes` | adr | adr | no | no | yes | `superseded` |
| `affects` | adr | any | yes | no | no |  |
| `system` | component | system | no | no | no |  |
| `repo` | component | repo | no | no | no |  |
| `consumes` | component | api | yes | no | no | `consumed_by` |
| `provider` | api | component | no | yes | no |  |
| `computed_over` | metric | dataset | yes | no | no |  |
| `from` | join | dataset | no | yes | no |  |
| `to` | join | dataset | no | yes | no |  |
| `related` | every type | any | yes | no | no |  |
| `references` | every type | any | yes | no | no |  |
| `depends_on` | every type | any | yes | no | yes |  |
| `supersedes` | every other type | any | yes | no | yes |  |

<!-- END GENERATED relations -->

Read each predicate as a verb from the entity that stores it: a use case is *performed by* its `actor`, *belongs to* its `capability` and is *served by* its `served_by` components; a requirement is *placed in* its `capabilities`, *governs* its `use_cases` and is *realized in* its `realized_in` components; an adr *supersedes* an adr and *affects* anything; a component is *part of* its `system`, *lives in* its `repo` and *consumes* its APIs; an api is *provided by* its `provider`.

`served_by` is ArchiMate's Serving relation read from the served side; `touches`, the blueprint's word for a step, was rejected because it names an event, not a relationship.

## The three walks

- **What breaks for users if this component dies.** `impact cmp-payments --reverse --predicate served_by`: the use cases whose `served_by` names it; their actors are one `neighbors <uc> --out --predicate actor` away.
- **What realizes this capability.** The use cases whose `capability` names it, then their `served_by` components. Two hops, never stored: a `component.capabilities` edge would only drift.
- **What breaks when an external API changes.** `impact api-stripe-charges --reverse --predicate consumes`: the components that consume it; then `impact <cmp> --reverse --predicate served_by` on each for the use cases they serve. Two walks, one per predicate.

## Ownership

`owner` is a text attribute on `component` and `system`, written in slug form (`team-payments`). It sits nowhere else:

- Not on `repo`. A monorepo has many owners and CODEOWNERS already says so per path; an external component has no repo yet someone owns the relationship. Repo ownership is derived from the components whose `repo` points at it.
- Not on `use-case` or `requirement`. A flow's owner is a product question the PRD answers.

`team` arrives when the first ownership question is a graph walk ("what does team-payments own"). Then `team` is a name-keyed record with a title and a contact channel, and the `owner` line on `component` changes from `{ type: text }` to `{ to: team }`; values already in slug form resolve without a file edit, and any written as prose show up as dangling, which is the migration list. People stay out: membership churns and lives in HR or Slack.

## Where it sits in ArchiMate

| Layer | khub | ArchiMate 3.2 element |
|---|---|---|
| Motivation | requirement, adr | Requirement, Constraint; a decision has no element |
| Strategy | capability | Capability |
| Business | actor, use-case | Business Actor / Role, Business Process (short) or Value Stream (long) |
| Application | component, system, api | Application Component, a grouping of them, Application Interface / Contract |
| Technology | repo | Artifact; nodes and environments stay in IaC, linked by `resource` |
| Implementation & Migration | nothing | Work Package, Plateau, Deliverable, deliberately absent |

`prd` and `arc42` are documents, not elements. The composite Grouping (domain) and Business Object (entity) are on the ladder.

## Importing from facet

facet-scan's functional view and knowledge graph, and facet-spec's capability specs, model the same spine: a role performs a use case, the use case is bound by business rules, and every rule and behaviour is restated as an EARS requirement, all grouped by capability. The map, one row per facet id family:

| facet artifact | Carries | khub home | What is lost, and where it goes |
|---|---|---|---|
| Role · Actor registry | name, human or automated, permissions, goals | `actor` | automated actors become a `trigger` on the use case |
| `UC-*` · `BP-*` · `FT-*` | actor, preconditions, flows, postconditions, rules, trigger | `use-case` | nothing; the template takes facet's block verbatim |
| `BR-*` | entity, type (six concerns), enforcement, capabilities | `requirement`, `kind: business-rule` | type becomes a tag; enforcement is the attribute; the entity link waits for `entity` |
| `EARS-*` · `ASR-*` | EARS statement, source rule or use case | `requirement`, body in EARS syntax, `use_cases` to the source | the EARS letter becomes a tag |
| `CONST-*` | severity, lifecycle, enforcement, linked ADR and risk | `requirement`, `kind: constraint` | severity becomes a tag; the ADR link is `adr.affects` the other way |
| `FUNC-*` | name, domain, priority | `capability` | nothing |
| `COMP-*` · `INT-*` · `TECH-*` | criticality, layer, protocol, version | `component` with `tier`, `lifecycle`, `stack`; an `INT` is an external component and its `api` | version and radar ring stay in the asset inventory, via `resource` |
| DATA entity · `DOM:*` | owner system; domain type | `entity`, `domain` on the ladder | nothing once they ship |
| `ADR-*` · `RISK-*` · `SEC-*` · `DEPL-*` | decision, risk, control, node | `adr`; the rest are arc42 §11 and §7 or `resource` links | severity on risks and controls stays in facet's files |

The facet id lives in `aliases`, as `facet:FUNC-007`: the `source_id` alias the design memo describes, which [ingestion-conflicts.md](ingestion-conflicts.md) makes the first rung of matching. Lookup already resolves it (`khub get facet:FUNC-007`), so record it there before any import exists. An entity tagged `facet:FUNC-007` by hand moves the value from `tags` to `aliases`; `khub edit <id> aliases <list>` replaces the list, so pass every alias it keeps.

## The ladder

Each step is a schema edit in the workspace's `.khub/ontology.yaml` and a row in `storage.yaml`; no surface code changes. Order matters more than the list. A type is a concept appended to the `ontology:` list, written as in [Authoring a type](schema.md#authoring-a-type).

**1. `entity`** — where is Customer stored, who writes it. Around fifteen components.

```yaml
- concept: entity
  type: EntityType
  requires: [entity.title, entity.owner]   # one owner: single-writer, schema-enforced
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{entity} is titled {String}'] }
    - { name: owner, roles: [{ concept: component }], multiplicity: ManyToOne, verbalizes: ['{entity} is owned by {component}'] }
  annotations:
    khub: { when: 'a thing the system stores is identified, with one owner and a lifecycle' }
# storage:  entity: { layout: file, path: knowledge/entities, id_prefix: ent }
```

**2. `domain`** — bounded contexts, once components stop being the map.

```yaml
- concept: DomainTier
  type: ValueType
  extends: [String]
  requires: ["DomainTier IN ('core', 'supporting', 'generic')"]
- concept: DomainRelationship
  type: ValueType
  extends: [String]
  requires: ["DomainRelationship IN ('conformist', 'customer-supplier', 'partnership', 'shared-kernel', 'acl')"]
- concept: domain
  type: EntityType
  requires: [domain.title]
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{domain} is titled {String}'] }
    - { name: tier, roles: [{ concept: DomainTier }], multiplicity: ManyToOne, verbalizes: ['{domain} is of tier {DomainTier}'] }
    - { name: relationship, roles: [{ concept: DomainRelationship }], multiplicity: ManyToOne, verbalizes: ['{domain} relates as {DomainRelationship}'] }
    - name: depends_on                     # narrows the base edge to domains; cycle-checked
      roles: [{ concept: domain, name: depends_on }]
      verbalizes: ['{domain} depends on {depends_on}']
      annotations: { khub: { acyclic: true } }
  annotations:
    khub: { when: 'a bounded area of the problem space is named as having its own language and rules' }
# component gains a relationship `domain` whose role is the concept domain
# storage:  domain: { layout: file, path: knowledge/domains, id_prefix: dom }
```

**3. `team`** — promote `owner` when ownership is a walk.

```yaml
- concept: team
  type: EntityType
  requires: [team.title]
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{team} is titled {String}'] }
    - { name: channel, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{team} is reached at {String}'] }
  annotations:
    khub: { when: 'a team is named as owning something, or as the people to ask' }
# the role of component.owner and of system.owner changes from String to team
# storage:  team: { layout: file, path: knowledge/teams, id_prefix: team }
```

**4. `quality-attribute` and `boundary`** — only when `requirement.kind` and `enforcement` stop being enough: a target needs `scenario` and `measurement` as queryable fields, or an invariant needs a named enforcement mechanism with its own fan-out.

```yaml
- concept: QualityEnforcement
  type: ValueType
  extends: [String]
  requires: ["QualityEnforcement IN ('architecture-test', 'ci-gate', 'linter', 'code-review', 'manual', 'monitoring-alert')"]
- concept: BoundaryEnforcement
  type: ValueType
  extends: [String]
  requires: ["BoundaryEnforcement IN ('architecture-test', 'ci-gate', 'linter', 'code-review', 'manual')"]
- concept: quality-attribute
  type: EntityType
  requires: ['"quality-attribute".title', '"quality-attribute".scenario']
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{quality-attribute} is titled {String}'] }
    - { name: scenario, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{quality-attribute} is shown by {String}'] }
    - { name: measurement, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{quality-attribute} is measured by {String}'] }
    - { name: enforcement, roles: [{ concept: QualityEnforcement }], multiplicity: ManyToOne, verbalizes: ['{quality-attribute} is enforced by {QualityEnforcement}'] }
    - name: applies_to                     # a system or a component, and several of them
      roles: [{ concept: Any }]
      verbalizes: ['{quality-attribute} applies to {Any}']
      annotations: { khub: { to: [system, component] } }
  annotations:
    khub: { when: 'a non-functional target is named with a number worth holding to' }
- concept: boundary
  type: EntityType
  requires: [boundary.title, boundary.rule]
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{boundary} is titled {String}'] }
    - { name: rule, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{boundary} states {String}'] }
    - { name: enforcement, roles: [{ concept: BoundaryEnforcement }], multiplicity: ManyToOne, verbalizes: ['{boundary} is enforced by {BoundaryEnforcement}'] }
    - { name: affects, roles: [{ concept: Any }], verbalizes: ['{boundary} affects {Any}'] }
  annotations:
    khub: { when: 'a limit is stated that separates what we control from what we do not' }
# storage:  quality-attribute: { layout: file, path: knowledge/quality-attributes, id_prefix: qa }
#           boundary:          { layout: file, path: knowledge/boundaries,          id_prefix: bound }
```

**5. `event`** — only if `api` with `kind: events` is not enough: who reacts to OrderPlaced, by name.

```yaml
- concept: event
  type: EntityType
  requires: [event.title, event.produced_by]
  relationships:
    - { name: title, roles: [{ concept: String }], multiplicity: ManyToOne, verbalizes: ['{event} is titled {String}'] }
    - { name: produced_by, roles: [{ concept: component }], multiplicity: ManyToOne, verbalizes: ['{event} is produced by {component}'] }
  annotations:
    khub: { when: 'a business event is named that more than one component reacts to' }
# component gains  reacts_to: roles [{ concept: event }], no multiplicity, annotations.khub.inverse consumed_by
# storage:  event: { layout: file, path: knowledge/events, id_prefix: evt }
```

## What was cut, and where it lives

| Cut | Replaced by |
|---|---|
| `feature-spec`, `test-spec`, `work-package`, `specs/` | the framework that runs the build; an external spec points in through its own frontmatter. kb 0.14.0 made the same cut. |
| `roadmap`, `glossary` | prd sections |
| `erd` | the arc42 Crosscutting Concepts section |
| `pdr` | `adr` is any decision record |
| `baseline` | CI and dashboards; a git corpus records metrics stale by construction |
| `contract` | `api`, under Backstage's name, with `provider` on the api and `consumes` on the component |
| `external-system` | `component` with `kind: external`, the fold build-hub 0.3.0 made; a vendor has APIs, not components we can name |
| `boundary`, `quality-attribute`, `domain`, `entity` | the ladder |
| the nested `knowledge/{product,architecture}` layout | flat; a workspace moving from the old hub relocates files once |
| `facet_id` | an `aliases` entry, `facet:<id>` |

## Narrative roots and the orphan sweep

`prd` and `arc42` declare `orphan: true` in `policy.yaml`. Every stored edge points up the durability ladder and both documents sit above its top, so nothing points at them and they point at nothing; without the flag they would be permanent findings that no authoring could ever close, and `check --strict` could never go green on a correct workspace. The flag is per type, never inferred from `layout: singleton`. See [`schema.md`](schema.md#workspace-gates-policyyaml).

## kb parity

kb 0.14.0 ships those six types with the same ids, paths and predicates. A corpus authored by kb graduates with `khub init build-lite . --force` (the alias) and `check` is clean on it: none of the five new types has entities yet, and no new edge is required. The five additions are khub-only until kb follows; nothing in them changes a file kb wrote.

## Type reference

What each type adds to the base block: storage, the `when` line an agent reads to decide to record one, the attributes it declares or tightens, and its relations.

<!-- BEGIN GENERATED types -->

### prd

Layout `singleton`, format `md`, stored at `knowledge/prd.md`. Required: `check` fails until one exists. Exempt from the orphan sweep.

Record one when someone states what the product is for, who it serves, or what is deliberately out of scope.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |

Relations: only the base edges.

### arc42

Layout `singleton`, format `md`, stored at `knowledge/arc42.md`. Exempt from the orphan sweep.

Record one when the shape of the system is described or changes — context, building blocks, data model, a crosscutting concern.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |

Relations: only the base edges.

### capability

Layout `file`, format `md`, stored at `knowledge/capabilities/{slug}.md`, ids `cap-slug`.

Record one when a coherent chunk of product value is named as a thing the product does — the map that use cases belong to and requirements are placed in.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |

Relations: only the base edges.

### actor

Layout `file`, format `md`, stored at `knowledge/actors/{slug}.md`, ids `act-slug`.

Record one when a human role is named that uses the product — a customer, an admin, an operator. Not a system or a scheduler; those are a use case's `trigger`.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |

Relations: only the base edges.

### use-case

Layout `file`, format `md`, stored at `knowledge/use-cases/{slug}.md`, ids `uc-slug`.

Record one when someone describes what a user does end to end, or a flow the system runs on a schedule or an event. Record it when the flow is described, not when it ships.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `trigger` | text | yes | `human`, `scheduled`, `event`, `external` |  |

Relations: `actor` → actor; `capability` → capability; `served_by` → component (many, inverse `serves`).

### requirement

Layout `file`, format `md`, stored at `knowledge/requirements/{slug}.md`, ids `req-slug`.

Record one when a rule is stated that the system must satisfy or must never violate. "must", "never", "always", "policy", "has to" are the tells; a stated invariant is a record, not a reply.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `kind` | text | yes | `functional`, `non-functional`, `constraint`, `business-rule` |  |
| `enforcement` | text | no | `ui`, `backend`, `database`, `external`, `review` |  |

Relations: `capabilities` → capability (many); `use_cases` → use-case (many); `realized_in` → component (many).

### adr

Layout `file`, format `md`, stored at `knowledge/decisions/{slug}.md`, ids `ad-YYYY-MM-DD-slug`.

Record one when a choice is made, rejected, or revisited between real alternatives — product or technical, including "we considered X and are not doing it". Capture the reasoning while it is still known.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `decision` | text | yes | `proposed`, `accepted`, `rejected` |  |

Relations: `supersedes` → adr (acyclic, inverse `superseded`); `affects` → any (many). Computed: `superseded` → adr (many, acyclic, inverse of `supersedes`).

### system

Layout `file`, format `md`, stored at `knowledge/systems/{slug}.md`, ids `sys-slug`.

Record one when a group of components is named as one thing with one owner and one boundary — a product, a platform, a deployable whole.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `owner` | text | no |  |  |

Relations: only the base edges.

### component

Layout `file`, format `md`, stored at `knowledge/components/{slug}.md`, ids `cmp-slug`.

Record one when a part of the system is named as a thing that can break, be owned, or be swapped — a service, a library of ours, or a vendor dependency we sit on.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `kind` | text | yes | `service`, `library`, `external` |  |
| `stack` | text | no |  |  |
| `owner` | text | no |  |  |
| `lifecycle` | text | no | `experimental`, `production`, `deprecated` |  |
| `tier` | text | no | `tier-1`, `tier-2`, `tier-3` |  |

Relations: `system` → system; `repo` → repo; `consumes` → api (many, inverse `consumed_by`). Computed: `serves` → use-case (many, inverse of `served_by`).

### api

Layout `file`, format `md`, stored at `knowledge/apis/{slug}.md`, ids `api-slug`.

Record one when an interface is agreed, published, or versioned — a REST or GraphQL surface, a gRPC service, an event stream, a data feed.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `kind` | text | yes | `rest`, `graphql`, `grpc`, `events`, `data` |  |

Relations: `provider` → component (required). Computed: `consumed_by` → component (many, inverse of `consumes`).

### repo

Layout `file`, format `md`, stored at `knowledge/repos/{slug}.md`, ids `rp-slug`.

Record one when a codebase is named that holds part of this system — a service's repo, a shared library, a monorepo group.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `title` (base, redeclared) | text | yes |  |  |
| `repo` | text | yes | pattern `^[a-z0-9._-]+(/[a-z0-9._-]+)+$` |  |

Relations: only the base edges.

### dataset

Layout `collection`, format `ossie`, stored at `knowledge/semantic.yaml` (every entity a row of that one file), ids `slug`. Exempt from the orphan sweep.

Record one when a table or view the business reads is named — its source, its keys, its fields and the metrics defined on it.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `created` (base, redeclared) | date | no |  |  |
| `source` | text | yes |  |  |
| `primary_key` | list | no |  |  |
| `unique_keys` | list | no |  |  |
| `ai_context` | text | no |  |  |
| `fields` | list | no |  |  |
| `metrics` | list | no |  |  |

Relations: only the base edges.

### metric

Layout `collection`, format `ossie`, stored at `knowledge/semantic.yaml` (every entity a row of that one file), ids `slug`. Exempt from the orphan sweep.

Record one when a number the business tracks is defined — how it is computed and over which datasets.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `created` (base, redeclared) | date | no |  |  |
| `expression` | text | yes |  |  |
| `datatype` | text | no |  |  |
| `ai_context` | text | no |  |  |

Relations: `computed_over` → dataset (many).

### join

Layout `collection`, format `ossie`, stored at `knowledge/semantic.yaml` (every entity a row of that one file), ids `slug`. Exempt from the orphan sweep.

Record one when two datasets are said to join — which columns of the one match which of the other.

| Attribute | Type | Required | Values | Default |
|---|---|---|---|---|
| `created` (base, redeclared) | date | no |  |  |
| `from_columns` | list | yes |  |  |
| `to_columns` | list | yes |  |  |
| `ai_context` | text | no |  |  |

Relations: `from` → dataset (required); `to` → dataset (required).

<!-- END GENERATED types -->

## Design capture

The `ontology.yaml` header carries the authoring decisions and the cut list; `init` strips comments from the workspace copy, so the header costs an agent nothing. This page is the reading copy.
