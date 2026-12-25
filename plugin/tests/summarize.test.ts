import { expect, test } from 'claude-code/testing'

import { parseJson } from '../hooks/cli'
import { classify } from '../hooks/parse'
import type { Simple } from '../hooks/parse'
import { previewOf, summarize } from '../hooks/summarize'
import { UNIX } from '../hooks/workspace'
import { F } from './fixtures'
import type { Fixture } from './fixtures'

const ADR = 'ad-2026-01-15-use-re2-patterns'
const REQ = 'req-search-answers-within-300-ms'

// The summary of a command, answered by a recorded khub reply.
const say = (command: string, fixture: Fixture) =>
  summarize(classify(command, UNIX) as Simple, parseJson(fixture.stdout), fixture.stderr)

// The summary of a command, answered by a document written here.
const sayOf = (command: string, json: unknown, note = '') => summarize(classify(command, UNIX) as Simple, json, note)

test('the head names the verb and what the call is about', () => {
  const head = (command: string) => sayOf(command, undefined).head

  expect(head('khub add adr --title "Use RE2 patterns" --status accepted')).toBe('khub add adr')
  expect(head('khub get cmp-search --edges --format json')).toBe('khub get cmp-search')
  expect(head('khub query --type component --format json')).toBe('khub query component')
  expect(head('khub query --draft')).toBe('khub query')
  expect(head('khub search --plain "regex patterns"')).toBe('khub search "regex patterns"')
  expect(head('khub retrieve --plain "regex patterns" --no-body')).toBe('khub retrieve "regex patterns"')
  expect(head('khub retrieve --id cmp-search --depth 2')).toBe('khub retrieve cmp-search')
  expect(head('khub schema show adr --format json')).toBe('khub schema show adr')
  expect(head('khub schema')).toBe('khub schema')
  expect(head(`khub link ${ADR} affects cmp-search`)).toBe(`khub link ${ADR}`)
  expect(head('khub check --strict')).toBe('khub check')
  expect(head('cd ws && npx @endgame-build/khub impact cmp-storage --reverse')).toBe('khub impact cmp-storage')
})

test('a call with no document yet has no line', () => {
  expect(sayOf('khub add adr --title x', undefined)).toEqual({ head: 'khub add adr', line: '', tone: 'plain' })
})

test('a refusal shows its code and message', () => {
  expect(say('khub get nope --format json', F.get_missing)).toEqual({
    head: 'khub get nope',
    line: "✗ lookup_error: No entity 'nope' found",
    tone: 'bad',
  })
  expect(say('khub add requirement --title Other --realized_in cmp-serach', F.add_refused).line).toBe(
    "✗ referential_integrity: No component 'cmp-serach' to satisfy relation 'realized_in'",
  )
  expect(say('khub remove cmp-search', F.remove_refused).tone).toBe('bad')
})

test('add names the new id and marks a draft', () => {
  expect(say('khub add adr --title "Use RE2 patterns" --status accepted', F.add_adr)).toEqual({
    head: 'khub add adr',
    line: `+ adr/${ADR}`,
    tone: 'ok',
  })
  expect(sayOf('khub add actor --title Operator --draft', { id: 'actor/act-operator', draft: true }).line).toBe(
    '+ actor/act-operator · draft',
  )
})

test('verify names the entity, the reviewer and when, and a signed commit', () => {
  expect(say(`khub verify ${ADR} --by human:reviewer --format json`, F.verify_adr)).toEqual({
    head: `khub verify ${ADR}`,
    line: `adr/${ADR} · human:reviewer · 2026-01-15T00:00:00Z ✓`,
    tone: 'ok',
  })
  expect(
    sayOf('khub verify adr-x --by human:a --commit', { id: 'adr/adr-x', by: 'human:a', at: 'T', commit: '0123456789abcdef' })
      .line,
  ).toBe('adr/adr-x · human:a · T · 0123456 ✓')
})

test('edit names the field it set, from positionals or from a flag', () => {
  expect(say(`khub edit ${REQ} realized_in cmp-search --format json`, F.edit_fix).line).toBe(
    `~ requirement/${REQ} · realized_in cmp-search`,
  )
  expect(say('khub edit cmp-search --lifecycle deprecated --format json', F.edit_component)).toEqual({
    head: 'khub edit cmp-search',
    line: '~ component/cmp-search · lifecycle deprecated',
    tone: 'ok',
  })
  expect(say('khub edit cmp-search --body "New text" --format json', F.edit_component).line).toBe(
    '~ component/cmp-search · body',
  )
})

test('link and unlink show the edge, or say nothing changed', () => {
  expect(say(`khub link ${ADR} affects cmp-search`, F.link_adr)).toEqual({
    head: `khub link ${ADR}`,
    line: `→ ${ADR} affects cmp-search`,
    tone: 'ok',
  })
  expect(say(`khub link ${ADR} affects cmp-search`, F.link_adr_again)).toEqual({
    head: `khub link ${ADR}`,
    line: 'edge already present',
    tone: 'plain',
  })
  expect(say(`khub unlink ${ADR} affects cmp-search`, F.unlink_adr).line).toBe(`⇢ ${ADR} affects cmp-search`)
  expect(sayOf(`khub unlink ${ADR} affects cmp-search`, { changed: false }).line).toBe('no such edge')
})

test('remove names what went', () => {
  expect(say('khub remove act-temp --format json', F.remove_actor)).toEqual({
    head: 'khub remove act-temp',
    line: '− actor/act-temp',
    tone: 'ok',
  })
})

test('a write run with --dry-run reads as a preview, never as a write', () => {
  expect(say('khub add adr --title "Use RE2 patterns" --decision accepted --dry-run --format json', F.add_dry)).toEqual({
    head: 'khub add adr',
    line: `dry run · + adr/${ADR}`,
    tone: 'plain',
  })
  expect(say('khub edit cmp-search lifecycle production --dry-run --format json', F.edit_dry)).toEqual({
    head: 'khub edit cmp-search',
    line: 'dry run · no change',
    tone: 'plain',
  })
  expect(say('khub unlink cmp-search depends_on cmp-storage --dry-run --format json', F.unlink_dry).line).toBe(
    'dry run · ⇢ cmp-search depends_on cmp-storage',
  )
  expect(say('khub remove cmp-search --dry-run --format json', F.remove_refused)).toEqual({
    head: 'khub remove cmp-search',
    line: `dry run · ✗ inbound_edge_refusal: Refusing to remove component 'cmp-search': 1 inbound edge resolves to it. Pass --force to override`,
    tone: 'bad',
  })
  expect(say('khub remove cmp-search --format json', F.remove_refused).line).toMatch(/^✗ inbound_edge_refusal: /)
})

test('get shows the id, the title and the edge count', () => {
  expect(say('khub get cmp-search --edges --format json', F.get_search).line).toBe('component/cmp-search · Search · 3 edges')
  expect(sayOf('khub get cmp-search', { id: 'component/cmp-search', frontmatter: { name: 'Search' } }).line).toBe(
    'component/cmp-search · Search',
  )
  expect(sayOf('khub get a b', [{ id: 'x/a' }, { id: 'x/b' }]).line).toBe('2 entities')
})

test('query, recent and stale count entities', () => {
  expect(say('khub query --type component --format json', F.query_components).line).toBe('2 entities')
  expect(say('khub query --draft --format json', F.query_draft).line).toBe('no entities')
  expect(sayOf('khub stale --days 30', [{ id: 'x/a' }])).toEqual({ head: 'khub stale', line: '1 entity', tone: 'plain' })
  expect(say('khub recent --limit 2 --format json', F.recent_limited)).toEqual({
    head: 'khub recent',
    line: '2 entities · showing 2 of 8 recent entities; pass --limit 8 for all',
    tone: 'warn',
  })
  expect(sayOf('khub recent', [{ id: 'x/a' }])).toEqual({ head: 'khub recent', line: '1 entity', tone: 'plain' })
})

test('search shows the top hit, and warns with khub\'s note', () => {
  expect(say('khub search --plain search --format json', F.search_hits)).toEqual({
    head: 'khub search "search"',
    line: '1 hit · top component/cmp-search',
    tone: 'plain',
  })

  const empty = say('khub search --plain zzzz --format json', F.search_empty)

  expect(empty.tone).toBe('warn')
  expect(empty.line).toBe('no hits in 8 entities searched; for structure try `khub query --type <type>`, `k')
  expect(empty.line.length).toBe(80)
  expect(sayOf('khub search --plain api', [{ id: 'x/a' }, { id: 'x/b' }], 'note: 2 of 40 hits shown; raise --limit')).toEqual({
    head: 'khub search "api"',
    line: '2 hits · top x/a · 2 of 40 hits shown; raise --limit',
    tone: 'warn',
  })
  expect(sayOf('khub search zzzz', []).line).toBe('no hits')
})

test('retrieve says how much it holds, and warns when a cap cut it', () => {
  expect(say('khub retrieve --plain search --no-body --format json', F.retrieve_search)).toEqual({
    head: 'khub retrieve "search"',
    line: '4 entities',
    tone: 'plain',
  })
  expect(say('khub retrieve --id cmp-search --depth 2 --max-entities 2 --no-body --format json', F.retrieve_trimmed)).toEqual({
    head: 'khub retrieve cmp-search',
    line: '2 entities · truncated',
    tone: 'warn',
  })
  expect(sayOf('khub retrieve zzzz', { count: 0, entities: [], omitted: { truncated: false } }).line).toBe('no entities')
  expect(sayOf('khub retrieve auth --max-bytes 300', { count: 1, entities: [{}], omitted: { truncated: true, insufficient: true } })).toEqual({
    head: 'khub retrieve "auth"',
    line: '1 entity · insufficient',
    tone: 'bad',
  })
})

test('a --receipt document reads as its results', () => {
  const receipt = { query: {}, matched: 3, returned: 2, truncated: true }
  const doc = { receipt, results: [{ id: 'x/a', title: 'A' }, { id: 'x/b' }] }

  expect(sayOf('khub query --receipt', doc).line).toBe('2 entities')
  expect(sayOf('khub search api --receipt', doc).line).toBe('2 hits · top x/a')
  expect(previewOf(classify('khub query --receipt', UNIX) as Simple, doc).rows.map(row => row.text)).toEqual(['x/a', 'x/b'])
})

test('the walks count what they reached', () => {
  expect(say('khub neighbors cmp-search --format json', F.neighbors_search).line).toBe('3 neighbors · in 1 · out 2')
  expect(say('khub impact cmp-storage --reverse --format json', F.impact_storage).line).toBe('1 affected · depth 1')
  expect(sayOf('khub impact cmp-x', [{ id: 'x/x', depth: 0 }]).line).toBe('0 affected · depth 0')
  expect(sayOf(`khub history ${ADR}`, [{ id: `adr/${ADR}`, superseded_by: null }]).line).toBe('1 in chain')
})

test('status, validate and check report their counts', () => {
  expect(say('khub status --format json', F.status_base).line).toBe('8 entities · 0 draft · 0 orphan · 0 stale')
  expect(say('khub status --format json', F.status_dangling).line).toBe('10 entities · 0 draft · 1 orphan · 0 stale')

  expect(say(`khub validate adr/${ADR} --format json`, F.validate_adr)).toEqual({
    head: `khub validate adr/${ADR}`,
    line: '1 checked · 0 errors · 0 gaps ✓',
    tone: 'ok',
  })
  expect(say(`khub validate requirement/${REQ}`, F.validate_requirement_dangling)).toEqual({
    head: `khub validate requirement/${REQ}`,
    line: '1 checked · 1 error · 0 gaps',
    tone: 'bad',
  })
  expect(sayOf('khub validate', { count: 4, errors: [], gaps: [{}, {}] })).toEqual({
    head: 'khub validate',
    line: '4 checked · 0 errors · 2 gaps',
    tone: 'warn',
  })

  expect(say('khub check --format json', F.check_base)).toEqual({ head: 'khub check', line: 'passed ✓', tone: 'ok' })
  expect(say('khub check --format json', F.check_dangling)).toEqual({
    head: 'khub check',
    line: 'failed · dangling 1',
    tone: 'bad',
  })
  expect(sayOf('khub check --strict', { passed: false, strict: true, orphans: ['x/a', 'x/b'], thin: [{}], retention: [{}] }).line).toBe(
    'failed · orphans 2',
  )
  expect(
    sayOf('khub check', { passed: false, stale_waivers: [{ id: 'x/gone' }], waived: [{ id: 'x/a' }, { id: 'x/b' }] }).line,
  ).toBe('failed · stale_waivers 1')
  expect(
    sayOf('khub check', {
      passed: false,
      strays: ['a.md'],
      undeclared_keys: [{ type: 'x', key: 'k' }],
      unknown_types: [{ type: 'y' }, { type: 'z' }],
    }).line,
  ).toBe('failed · strays 1')
  // `--mentions` suggestions never fail the gate, so a failed check does not count them.
  expect(
    sayOf('khub check --mentions', { passed: false, strict: false, strays: ['a.md'], mentions: [{ id: 'x/a' }] }).line,
  ).toBe('failed · strays 1')
})

test('schema views say how much they hold', () => {
  expect(say('khub schema --format json', F.schema).line).toBe('11 types')
  expect(sayOf('khub schema types', ['prd', 'adr']).line).toBe('2 types')
  expect(sayOf('khub schema show adr', { name: 'adr', fields: [{}, {}, {}], relations: [{}] }).line).toBe(
    'adr · 3 fields · 1 relation',
  )
  expect(sayOf('khub schema edges', [{}, {}]).line).toBe('2 predicates')
  expect(sayOf('khub schema scaffold --type adr --format json', { types: [{}] }).line).toBe('contract · 1 type')
  expect(sayOf('khub schema conform env.json', { entities: [], summary: { entities: 2, conformant: 2, score: 1.0 } })).toEqual({
    head: 'khub schema conform',
    line: '2 of 2 entities conformant · score 1 ✓',
    tone: 'ok',
  })
  expect(sayOf('khub schema conform -', { entities: [], summary: { entities: 3, conformant: 1, score: 0.333 } })).toEqual({
    head: 'khub schema conform',
    line: '1 of 3 entities conformant · score 0.333',
    tone: 'bad',
  })
  expect(sayOf('khub schema diff', { pending: true, changes: [{}, {}] }).line).toBe('pending · 2 changes')
  expect(sayOf('khub schema diff', { pending: false, changes: [] }).line).toBe('no pending changes')
  expect(sayOf('khub schema snapshot', { path: '.khub/schema.applied.yaml', types: 11 })).toEqual({
    head: 'khub schema snapshot',
    line: 'snapshot · 11 types',
    tone: 'ok',
  })
})

test('any other verb shows the first line of its note, or nothing', () => {
  expect(say('khub reindex --dry-run', F.reindex_dry)).toEqual({ head: 'khub reindex', line: '', tone: 'plain' })
  expect(sayOf('khub wire', undefined, '\nindex skipped: 2 malformed files\nmore').line).toBe(
    'index skipped: 2 malformed files',
  )
})

// The list rows of a command, answered by a recorded khub reply or by a document written here.
const list = (command: string, fixture: Fixture) => previewOf(classify(command, UNIX) as Simple, parseJson(fixture.stdout))
const listOf = (command: string, json: unknown) => previewOf(classify(command, UNIX) as Simple, json)

test('a query, a search, a recent and a stale list show id, title and flags', () => {
  expect(list('khub query --type component --format json', F.query_components)).toEqual({
    rows: [
      { text: 'component/cmp-search', note: 'Search', flags: [] },
      { text: 'component/cmp-storage', note: 'Storage', flags: [] },
    ],
    more: 0,
  })
  expect(list('khub search --plain search --format json', F.search_hits).rows).toEqual([
    { text: 'component/cmp-search', note: 'Search', flags: [] },
  ])
  expect(list('khub recent --limit 2 --format json', F.recent_limited).rows).toEqual([
    { text: 'actor/act-analyst', note: 'Analyst', flags: [] },
    { text: 'arc42/arc42', note: 'Architecture', flags: [] },
  ])
  expect(listOf('khub recent', [{ id: 'x/a', title: 'A', draft: true }]).rows).toEqual([
    { text: 'x/a', note: 'A', flags: ['draft'] },
  ])
  expect(listOf('khub stale', [{ id: 'x/a', title: 'A', draft: true, orphan: true, stale: true }]).rows).toEqual([
    { text: 'x/a', note: 'A', flags: ['draft', 'orphan', 'stale'] },
  ])
})

test('a list shows five rows and counts the rest', () => {
  const found = list('khub query --format json', F.query_base)

  expect(found.rows.length).toBe(5)
  expect(found.more).toBe(3)
  expect(list('khub query --draft --format json', F.query_draft)).toEqual({ rows: [], more: 0 })
})

test('a get of several entities lists them, and a get of one lists none', () => {
  expect(listOf('khub get a b', [{ id: 'x/a', frontmatter: { title: 'A' } }, { id: 'x/b', frontmatter: { name: 'B' } }]).rows).toEqual([
    { text: 'x/a', note: 'A', flags: [] },
    { text: 'x/b', note: 'B', flags: [] },
  ])
  expect(list('khub get cmp-search --edges --format json', F.get_search)).toEqual({ rows: [], more: 0 })
})

test('a retrieval lists its entities with their titles and flags', () => {
  expect(list('khub retrieve --plain search --no-body --format json', F.retrieve_search)).toEqual({
    rows: [
      { text: 'component/cmp-search', note: 'Search', flags: [] },
      { text: 'component/cmp-storage', note: 'Storage', flags: [] },
      { text: 'repo/rp-api', note: 'API', flags: [] },
      { text: 'use-case/uc-find-a-document', note: 'Find a document', flags: [] },
    ],
    more: 0,
  })
  expect(listOf('khub retrieve x', { count: 1, entities: [{ id: 'adr/a', title: 'A', draft: true }], omitted: {} }).rows).toEqual([
    { text: 'adr/a', note: 'A', flags: ['draft'] },
  ])
})

test('neighbors show the direction and the predicate', () => {
  expect(list('khub neighbors cmp-search --format json', F.neighbors_search).rows).toEqual([
    { text: 'component/cmp-storage', note: 'out depends_on', flags: [] },
    { text: 'repo/rp-api', note: 'out repo', flags: [] },
    { text: 'use-case/uc-find-a-document', note: 'in served_by', flags: [] },
  ])
})

test('a failed check lists the findings that fail the gate, and a passing one lists none', () => {
  expect(list('khub check --format json', F.check_dangling).rows).toEqual([
    { text: 'dangling', note: `requirement/${REQ}`, flags: [] },
  ])
  expect(list('khub check --format json', F.check_base)).toEqual({ rows: [], more: 0 })
  expect(
    listOf('khub check', { passed: false, strays: ['notes/x.md'], misplaced: [{ path: 'a.md' }], alias_conflicts: [{ alias: 'api' }] }).rows,
  ).toEqual([
    { text: 'strays', note: 'notes/x.md', flags: [] },
    { text: 'misplaced', note: 'a.md', flags: [] },
    { text: 'alias_conflicts', note: 'api', flags: [] },
  ])
})

test('a validate with errors lists the field and the reason', () => {
  expect(list(`khub validate requirement/${REQ}`, F.validate_requirement_dangling).rows).toEqual([
    {
      text: `requirement/${REQ}`,
      note: "realized_in: no component 'cmp-serach' to satisfy relation 'realized_in'",
      flags: [],
    },
  ])
  expect(list(`khub validate adr/${ADR} --format json`, F.validate_adr)).toEqual({ rows: [], more: 0 })
})

test('a refusal, a write and a call with no document list nothing', () => {
  expect(list('khub query --type nope', F.get_missing)).toEqual({ rows: [], more: 0 })
  expect(list('khub add adr --title x', F.add_adr)).toEqual({ rows: [], more: 0 })
  expect(listOf('khub query', undefined)).toEqual({ rows: [], more: 0 })
})

test('control characters in entity text never reach a row or a line', () => {
  const row = listOf('khub query', [{ id: 'x/a\u0007', title: 'A\u001b[31mred\u009b' }]).rows[0]

  expect(row).toEqual({ text: 'x/a ', note: 'A [31mred ', flags: [] })
  expect(sayOf('khub get x', { id: 'x/a', title: 'T\u001b[2J\nnext' }).line).toBe('x/a · T [2J next')
  expect(sayOf('khub get nope', { error: { code: 'lookup_error', message: 'No\u001b[1m entity' } }).line).toBe(
    '✗ lookup_error: No [1m entity',
  )
})

test('run is a query by name: the head names the saved query, the rows are its entities', () => {
  expect(say('khub run components --format json', F.run_components)).toEqual({
    head: 'khub run components',
    line: '2 entities',
    tone: 'plain',
  })
  expect(list('khub run components --format json', F.run_components)).toEqual(
    list('khub query --type component --format json', F.query_components),
  )
  expect(say('khub query --type component --save-as components --format json', F.query_saved).line).toBe('2 entities')
  expect(say('khub run nope --format json', F.run_missing)).toEqual({
    head: 'khub run nope',
    line: "✗ unknown_saved_query: No saved query 'nope' in .khub/queries.yaml. Saved queries: components",
    tone: 'bad',
  })
})
