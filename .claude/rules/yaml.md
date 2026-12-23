# YAML in khub — everything goes through internal/canon

Only `internal/canon` may import a YAML library. This is enforced by the
choke-point lint in `.golangci.yml`, not by convention.

khub's on-disk bytes are a contract, and a second library reaching the write
path would quietly reshape them.

## Why the format is still ruamel-shaped

`internal/canon` reproduces ruamel.yaml's emitter byte-for-byte. That is a
property of **khub's file format**, not nostalgia for the retired
implementation — entities live in git, so they must stay diff-stable, and a
reformat on every write would make every khub commit unreadable. It deviates
from ruamel only where ruamel corrupts a value: `writePlain` never breaks a
plain scalar after a run of two or more spaces (the read folds them to one)
and never wraps a simple key (ruamel's two-line key does not parse),
`writeDouble` keeps the `\` escape on a fold that does not replace a space
(ruamel drops it after an escape such as `\\`, and the value gains a space),
`chooseStyle` never single-quotes a value holding NEL, LS or PS (written
raw, no reader gets it back), so the T3 gate excludes the 58 rows ruamel
writes that way and counts the rest, and `chooseStyle` quotes a string that
YAML 1.1 reads as something else (`yes`, `no`, `on`, `off`, `1:30`, `017`):
ruamel quotes by its 1.2 resolvers alone and writes it plain, and a YAML 1.1
reader such as PyYAML would read it back as a bool or a number. OKF 0.3 §4 asks the
same of a producer. `gen_emit_cases.py` gives ruamel a representer that
requests those quotes, so T3 stays an exact ruamel differential.

The reader departs from goccy in two places. `lexYAML` in `lex.go` is the one
way into goccy's lexer and `parseYAML` the one way into its parser, and they
repair two misread plain scalars. A key that ends in `<<` (`a<<: 1`) is an
ordinary key, where goccy reads a merge key, drops `a` and measures the value's
indentation from the `<<`; goccy therefore lexes with each `<` masked, and a
plain key that is `<<` alone becomes the merge key afterwards. Tabs inside a
plain scalar are content, where goccy drops some or all of them; the token's
source puts them back. `TestLexMatchesAPlainTwin` holds both over generated
documents.
`foldPlain` in `yamlload.go` folds a
multi-line plain scalar from its source as the spec does: white space around
each break is dropped and a trailing `# comment` ends the value. goccy keeps
the white space before each break once a continuation line starts with `-`,
and keeps the comment. `FuzzStringRoundTrip` holds the property that any
string outside the known loader gaps reads back equal once emitted.

Two profiles, both pinned:

| Profile | Width | Used for |
|---|---|---|
| round-trip | 80 | entity frontmatter, collections — the human-edited surface |
| safe | 4096 | `.khub/{ontology,policy,storage}.yaml` and friends, where long scalars stay on one line |

## Why goccy is parser-only

`goccy/go-yaml` is the parser and lexer. It is **never** the writer: its encoder
re-renders comment spacing and unfolds folded scalars. The writer is khub's own, over the lexer's token
origins — `concat(token.Origin)` reconstructs the source byte-exactly (goccy drops the
space the emitter writes before each fold of a long plain scalar, and
`restoreFoldSpaces` in `splice.go` puts it back from the source), so an edit rewrites only the tokens whose values moved and every other
byte survives by construction.

That is what lets `khub edit` keep a hand-written comment, a deliberately quoted
scalar, or an author's sequence indentation across a write.

Structural edits follow line ownership. A pair owns its key's line through the
line holding its value's last token. A deleted pair takes exactly those lines;
a value the splice cannot change in place has those lines rewritten, keeping
only the comment on the key's line; a key appended to a nested block, or an
item appended to a block list, lands right after the owned lines; and a
standalone comment between pairs belongs to neither. An item of a block list
of mappings owns its dash's line through its last token, and the same edits
apply inside it, the items matched by `name` (else `vendor_name`, else
position); a dropped named item takes exactly its lines, and a changed item
written as a flow mapping is rewritten whole. When that cannot express a
change, the splice falls back to rewriting the list's pair. The rule is written out in
`splice.go`'s fallback policy; change it there and in T4–T9 together.

## One resolver

`canon.ResolvePlainScalar` types every plain scalar, on the scan and on the
edit, by YAML 1.2 rules as ruamel applies them: the core schema plus
timestamps, `0b` integers and `_` between digits. It departs from ruamel twice,
where the core schema does: `_1` is text and `.5e3` a number. The emitter
quotes a string of either form by ruamel's own table (`resolveRuamel`), so the
departures move no written byte. `-.5e3` stays text, because the emitter writes
that string plain. `load-cases.jsonl` pins the rest against ruamel. A second
resolver on a read path would make `query` and `edit`
disagree about one file.

The unexported `resolve11` holds the YAML 1.1 rules and types nothing khub
reads. The emitter asks it which strings a 1.1 reader would misread, and
quotes them. `canon.Rereads` asks it how khub 0.38.0 typed a Markdown file, and
adds what else that version read differently: tabs dropped from plain scalars, a
nested merge's keys ahead of the mapping's own, and in YAML files `_1` and
`.5e3`. `khub upgrade` lists the result, so a change to what a read returns
belongs there too.

A decimal key keeps its spelling as its name (`12e4`, `1.50`), and the resolver
finds that spelling through a `?`, an anchor, a tag and an alias.

## Several documents in one file

The loader reads a file's first YAML document only. A splice edits that one
and keeps every later document byte for byte (`firstDocument` in
`splice.go`); a change that would need the first document re-emitted refuses
as `malformed_entity` (`errs.MultipleDocuments`), because every fallback
re-emits the first document alone and would drop the rest.
`canon.EditTokens` addresses the first document the same way.

## Merge keys

A plain `<<` key merges a mapping, or a list of them, into its own mapping,
and an explicit key wins wherever it sits. The key order is ruamel's: explicit
keys first, then each merged mapping's new keys. A quoted `"<<"` is an ordinary key.
One `<<` per mapping: goccy refuses a second, so a list merges several. An
edit leaves the `<<` line and its anchor as written. An edit of a key the
merge supplies lands as explicit keys in a block mapping (`mergedEdits` in
`splice.go`): the edited key, plus every merged key
between the last written key and it, at their current values, so the loaded
order holds. A flow mapping takes no inserted key, so there the edit re-emits
the whole document, merge expanded.

## Limits on what a document may cost

`khub import` reads bundles an attacker can write, so loading is bounded.
The limits live in `internal/canon/limits.go` and refuse as
`malformed_entity`, which a scan reports as a malformed file.

- **`MaxAliasNodes` (100,000).** The loader shares an anchored value
  instead of copying it, so a billion-laughs document loads in microseconds.
  Every render (`get`, `query`, a JSON or YAML write) expands each alias in
  full, so the resolver counts what aliases expand to and refuses the
  document past the budget. Flat documents never trip it.
- **`MaxTextBytes` (4 MiB).** `ReadText`, `ReadTextIn`, `Parse` and
  `LoadCollection` refuse a larger text document.
- **`MaxJSONDepth` (10,000).** The JSON decoder recurses, and Go cannot recover
  from a stack overflow, so deeper nesting is refused.

No limit moves a fixture or a corpus result. `TestAliasBombIsRefused`
reads `internal/canon/testdata/alias-bomb.yaml`, which sits outside
`parity/corpus` so yamlgate never loads it.

## The standing regression

```bash
go run ./parity/yamlgate parity/corpus     # T1c round-trip, T2 surgical edit, T4-T7 delete, rename, nested-append, list-append splices, T8-T9 list-item splices
go run ./parity/yamlgate/emit              # T3 emitter differential, both profiles
```

CI fails on any diff, on a corpus that shrinks below 130 files, on a T3 count
below 1000, or on fewer than 312 T8 or 31 T9 splices. A splice that declines
is skipped, not failed, so the floors catch the item splice going quiet.
`parity/tools/gen_emit_cases.py` and `gen_load_cases.py` regenerate
the corpora (they need `ruamel.yaml`; see `parity/tools/README.md`).

## Reference implementations

- `internal/canon/yamlload.go` — the loader and its one scalar resolver.
- `internal/canon/splice.go` — the token-splice writer.
- `internal/canon/ryaml.go` — the ruamel-shaped emitter, both profiles.
