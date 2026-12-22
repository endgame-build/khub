# The CLI layer — thin adapter, agent-first

`internal/cli` is layer 5: zero per-type code, schema-introspecting. The
primary consumer is **an AI agent**. That design position decides these rules.

## One output gate

Every command routes through `internal/cli/render.go`. Never print outside an
`Emit` render closure — the `fmt.Print*` calls in command files all sit inside
the human-render `func()` handed to `Emit`. `Emit` / `Fail` / `Guard` are the
only exits. An advisory line a caller must see whatever the format (search's
dropped-rows and thin-result note) goes through `Note`, to stderr, before
`Emit`.

One exception is cobra's hidden `__complete`, which the scripts from
`khub completion` call at TAB time: a fixed text protocol (candidates, then
`:<directive>`) written by cobra outside `Emit`, with no `--format`, reading no
workspace. Its completers live in `completion.go` and stay workspace-free.
`khub mcp` is the other: its stdout is the MCP protocol (see "MCP server"), so
even its own refusal is prose on stderr.

- `WantJSON = --format json || !IsTTY()` — agents get machine output without
  knowing the flag exists. Do not narrow it. Three outputs an agent asks for by
  name print their text on a pipe too: `get --format raw` (the file),
  `review --format text` and `schema scaffold --format text` (the prompts). Each needs an explicit `--format`; a
  bare pipe still gets JSON.
- `IsTTY()` precedence is `TTY_COMPATIBLE` → `FORCE_COLOR` → real isatty.
  Never add a fourth signal — the whole fixture suite drives this gate.
  On Windows the third signal also recognises a Cygwin/MSYS2 pty (mintty,
  the standalone Git Bash window), which reaches khub as a named pipe; that
  check is the real isatty read the only way such a pty allows, not a fourth
  signal.
- Every path khub prints goes through `filepath.ToSlash`, so Windows prints
  what darwin does. The Windows parity leg is the check.
- EPIPE is not a failure (`khub schema | head`); `Guard` passes it through and
  `main.go` disables the SIGPIPE kill so the write error is visible at all.
- Exit codes: 0 success · 1 a gate failed (`validate`/`check`/`reindex --check`/`doctor`/`schema conform`) · 2 a refusal
  or a usage error — every `Located` failure, envelope unchanged. The split is
  what an agent does next: on 2 the call was wrong and nothing was written,
  correct it; on 1 the workspace is wrong, fix it. New codes only with a
  stated answer to "what does an agent do differently?"

## khub never prompts

Every input is a flag; a missing one is exit 2. An interactive prompt hangs an
agent forever. Never introduce a prompt, pager, or stdin-blocking confirmation.

## Pinned rendering — do not clean up

- `help.go` (Rich-style help emulation) stays: cobra's `text/template` help is
  a *different* frozen output that cannot express its column-width algorithm.
- `parseGlobals` stays: cobra has no eager-option hook, so the short-circuiting
  `--version` and root-only options need the hand parse.
- Help output is gated on `IsTTY()`: rich terminal help stays byte-pinned,
  piped help is plain text with the same section order. Error prose, tables
  and trees keep their own pinned bytes.

## Output for agents

Keep right: `query` returns minimal records
(`id,type,slug,title,draft,orphan,stale,trust`) with `get` as the full fetch;
`trust` is derived on read and rides last, and no lifecycle `status` joins the
rows (`draft` is derived from it); `validate` vs `check` stay distinct; capture
is never blocked. When adding surface: verbosity costs agent *accuracy*, not just
tokens — prefer stable fields and codes over prose; errors an agent can hit on
a write should name the corrective call (as `TargetNotEmpty` does).

## MCP server

`khub mcp` is a stdio adapter for hosts with no shell. The CLI plus `SKILL.md`
stays the surface for an agent that has one, and costs less context.

- **Generated.** The tools come from the command tree and the resolved schema,
  with no per-type code (`mcp_tools.go`). A command is exposed when `mcpSpecs`
  in `mcp_shapes.go` declares the shape of its output, and a test makes every
  command choose a side.
- **The CLI's bytes.** Each call runs the binary with `--format json`. It
  returns `structuredContent` plus the same JSON as text. Exit 0 and 1 are
  results, and exit 2 is `isError`.
- **Every tool declares an `outputSchema`** that each parity fixture for its
  verb validates against. A key added to a command's JSON is added to its shape
  in the same commit.
- **It is read-only.** Write commands are not tools, nor is `doctor`, which
  writes a probe file on Windows. An option that writes on a read command is
  listed in that command's `writes`, which keeps it out of the input schema and
  refuses it in a call. Flag values go as `--name=value`
  and positionals after `--`, so no value can become an option.
- **It is bounded.** `mcpserve.MaxMessage` caps the bytes of one message, and
  `lineReader` checks it before anything acts on the line, so no argument needs a
  limit of its own. Of a longer line it reads the ID alone, for the refusal. It hands the SDK whole lines alone, because the SDK reads a
  value across lines and so past the check. `maxWaiting` caps the requests read
  and not yet answered. Past it a request is refused and the server reads on,
  since the next line may be the cancellation that makes room. For the same reason
  a refusal goes to `refusals`, a queue written apart from the input. Of the
  notifications, `drainConn` passes on the first to cancel each request that waits and
  drops the rest. They change nothing, and the SDK would queue them without a limit. `maxBatchCalls`
  caps the calls whose answers the SDK holds for a batch, `mcpMaxCalls` the calls
  that run at once and `mcpMaxAnswer` the bytes of one answer. A refusal repeats at
  most 200 characters of the client's text. `Emit` prints a document as it encodes
  it, so a command whose answer is too large stops early and never holds it whole.
  `docs/cli.md` states the limits, and the instructions state the last. A call
  runs through `runGroup`, so stopping it stops the git it started, and the
  server waits for that before it exits. A write to a client that does not read
  never returns, so a stopped server gives up on it after `lastWrites`.
- **Every request read is answered**, save one the client cancels on 2026-07-28.
  `lineReader` refuses a batch before the SDK sees it, on each version that has
  none. It reads each message with the SDK's own decoder and refuses one the SDK would
  end the session on or leave unanswered, so the two never read a message differently. A request is on 2026-07-28 only when its own `_meta` says so, whatever
  opened the session.
- **Pinned.** Parity pins its JSON-RPC bytes (`parity/cases/mcp`, one request
  per step, since calls run side by side) and `plugin/budget.json` pins its
  `tools/list` bytes.
- **It never listens on a network port.** Only `internal/mcpserve` imports the
  MCP SDK, and depguard keeps `net` out of that package.

## Untrusted content drives writes

Entity bodies are attacker-influenceable text; `get`/`search` output is
untrusted by construction. khub holds private data plus untrusted content and
**sends nothing outward** — keep it that way (`viz --open` and any future
`export` are the lines to think before crossing). Containment for
injected-content writes is provenance + draft, with `check` as the human
review point.

A repository's git config is untrusted too, and some of its settings name a
program. `internal/gitlog/git.go` is the one place khub starts git
(`TestGitStartsInOnePlace`). `readCommand` runs nothing a config names, and
`commitCommand` runs what `git commit` runs. A new git call uses one of them.

## `khub serve`

A read-only loopback page for a human reviewer: what needs attention, one type's
rows, one entity, the ontology diagram. Its exposure is inbound — anything
already running on the machine can reach it — and that is what the guards
answer.

- **TTY gate.** `serve` refuses a non-terminal stdout (`serve_needs_tty`) so an
  agent that invokes it by accident gets an immediate refusal, not a hang.
  `TTY_COMPATIBLE=1` is the documented escape.
- **The server rebuilds from the live tree on every request; the page fetches
  when a view loads, when the window comes back to the front, and on `r`.**
  Views are routed by the URL fragment; a sort or filter change re-renders from
  the data in hand. A refresh compares the reading with the one on screen
  (`same` in `ui/widgets.js`) and leaves an unchanged view alone, so its DOM,
  scroll and focus stay. No polling, no event stream; do not add either without
  a reason better than symmetry.
- **Every fact on the page comes from a core package.** Totals, coverage,
  findings, rows, counts, markers, history and the body tree are
  `internal/explore`, built on the functions `query`, `check`, `get`, `recent`,
  `search`, `run` and `neighbors` call, each held to them by a test; `serve` routes
  and encodes. What `check` fails on that only the command tree knows
  (`flag_shadowed`) is handed to `serve` as `Shadows`. A marker the page judged
  itself would be a second definition. The page arranges what it is given: it sums
  types, picks the largest gap, and counts how many of the rows in hand a facet's
  value keeps (`ui/listmodel.js`), since the filters are the page's own.
- **A file that does not parse does not stop the page.** `explore.load` keeps
  going and every payload read from a scan carries `malformed`, which the page
  shows as a banner (`/api/queries` carries none; the home's overview does).
  `viz`, `reindex` and `export` still refuse.
- **The overview's picture is computed, never simulated.** `ui/layout.js`
  places every box, tag, relation label and group frame with dagre (vendored
  in `internal/assets`) from text-derived sizes; `cy.js` draws those positions
  with no layout run and no dragging. One type and its neighbors (`?focus=`) is
  the same layout over a smaller graph. `tests/layout.test.mjs` holds the
  no-overlap property over the presets and 300 generated schemas, whole and
  focused — keep a new diagram feature inside that model (a node the layout
  places) rather than adding force-directed physics or renderer-placed
  decorations such as loops.
- **What the page remembers lives with the history entry.** `app.js` stamps
  each entry in `history.state` and keeps its scroll, its drawn rows, the
  diagram's viewport and the list an entity page was opened from in memory under
  that stamp, so back and forward restore a place and a new visit starts at the
  top. Three memories sit beside it: each type's last list address, which an
  entity's breadcrumb returns to; the marks, in the tab's session storage until
  the tab closes; and the reviewer's name, the only thing in local storage
  (`ui/reviewer.js`). What a view shows stays in the fragment; a place is never
  in the address.
- **Text a reader pastes into a terminal goes through `ui/shell.js`.** An id is
  a file's name and can hold anything a shell would run. Quoting does not stop a
  control character, which the terminal acts on first, so such a value has no
  word and its copy button is off.
- **A mark holds the revision that was read** (`ui/marks.js`), and
  `/api/entity` serves the revision of the record it answers with
  (`explore.PageView`). The mark bar copies a line only while `/api/revs` still
  answers that revision. The single verify command makes no such check, and
  nothing covers an edit between the copy and the run.
- **A path handed to git is a name, and git fetches nothing.**
  Every read goes through `readCommand` in `internal/gitlog/git.go`, which passes
  `--literal-pathspecs`, overrules the config that could run a program or change
  the answer, and turns lazy fetching off; a side git cannot show is unknown,
  never absent.
- **Bodies reach the page as a block tree, never as markup.** `explore`
  parses Markdown (goldmark, confined there by depguard) into a dozen node
  kinds the page builds through `dom.js`; raw HTML and comments arrive as text
  (an agent reading the entity sees a comment, so the reviewer must) and only
  `http`/`https`/`mailto` hrefs survive. That is what keeps
  `TestUIHasNoMarkupSinks` satisfiable — do not add a renderer that needs a
  sink.
- **A library that writes markup runs in the sandboxed frame, never in the
  page.** A `mermaid` fence is drawn by `ui/diagram.html`, the one document the
  page may frame (`frame-src 'self'`), served with a policy of its own
  (`diagramCSP` in `serve.go`): `sandbox allow-scripts` with no
  `allow-same-origin`, so the frame has an opaque origin and cannot read the
  page, its storage or its API, and no `connect-src`, so it reaches nothing.
  The page hands it the source by message and takes back a height or a reason
  (`ui/diagrams.js`); the source stays in the page as text. Mermaid loads only
  there and must not build code from strings (`TestMermaidIsCSPSafe`).
- **Read-only is structural.** Every method but GET and HEAD is rejected
  before routing. A write endpoint would make three things mandatory: a
  per-run token in the URL, an `Origin` check, and harness coverage of the
  HTTP contract.
- **Host-header validation is the load-bearing guard**, not the loopback bind:
  DNS rebinding defeats the bind and same-origin, but the request still
  announces the attacker's hostname. `serve.AllowedHost` is the whole defence;
  its test is the one not to delete. Never add a CORS header.
- **Coverage split.** The parity harness pins the CLI contract (the TTY
  refusal, help, arity); the HTTP contract is `httptest` in `internal/serve/`.
  The port refusal is not fixture-reachable — the TTY gate runs before
  `Listen` — and `TestListenRefusesBusyPort` covers it.
- **A serve step in a `mode: human` or `mode: pty` parity case hangs the suite
  forever**: those modes do not set `TTY_COMPATIBLE=0`. Keep such cases in the
  default `mode: pipe`.
- `entity.Get` builds its index without the stray filter, so `/api/entity/{id}`
  can answer for a file `/api/rows` has no node for (it then carries no markers
  and no neighbours). The UI links only to entities of the filtered
  index; a new caller must not assume otherwise.
