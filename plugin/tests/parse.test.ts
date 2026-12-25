import { expect, test } from 'claude-code/testing'

import { callsOf, classify, edited, isWrite, mutates, tokenize } from '../hooks/parse'
import type { Simple } from '../hooks/parse'
import { UNIX, WINDOWS } from '../hooks/workspace'

const simple = (command: string) => classify(command, UNIX) as Simple
const verbs = (command: string) => callsOf(classify(command, UNIX)).map(call => call.verb)

test('a plain khub call is simple, with verb, positionals and flags', () => {
  const call = simple('khub add adr --title "Use RE2 patterns" --status accepted --draft --format json')

  expect(call.kind).toBe('simple')
  expect(call.verb).toBe('add')
  expect(call.workspace).toBe(null)
  expect(call.positional).toEqual(['adr'])
  expect(call.flags).toEqual({ title: 'Use RE2 patterns', status: 'accepted', draft: true, format: 'json' })
  expect(isWrite(call)).toBe(true)
})

test('every spelling of the binary is recognized', () => {
  for (const binary of ['khub', './khub', '/opt/bin/khub', 'npx @endgame-build/khub', 'npx -y @endgame-build/khub@0.27.0']) {
    expect(simple(`${binary} status --format json`).verb).toBe('status')
  }

  expect(classify('npx khub status', UNIX).kind).toBe('none')
  expect(classify('echo khub', UNIX).kind).toBe('none')
  expect(classify('ls -la', UNIX).kind).toBe('none')
})

test('env assignments, -C and a leading cd do not hide the call', () => {
  expect(simple('KHUB_PARITY_NOW=2026-01-15 khub -C ./ws get cmp-search --edges').positional).toEqual(['cmp-search'])
  expect(simple('khub --workspace=/tmp/ws query --type adr').flags).toEqual({ type: 'adr' })
  expect(simple('khub retrieve --no-body auth --expand depends_on:2').positional).toEqual(['auth'])
  expect(simple('cd docs/ws && khub link ad-1 affects cmp-search').verb).toBe('link')
})

test('get --path takes no value: every path is positional', () => {
  const found = simple('khub get --path notes/a.md cards/b.json --format json')
  expect(found.positional).toEqual(['notes/a.md', 'cards/b.json'])
  expect(found.flags).toEqual({ path: true, format: 'json' })
  expect(simple('khub add doc --path x/y.md').flags).toEqual({ path: 'x/y.md' })
})

test('layout migrate --execute takes no value; a field named execute does', () => {
  expect(simple('khub layout migrate repo --execute --format json').flags).toEqual({ execute: true, format: 'json' })
  expect(simple('khub schema migrate --execute --format json').flags).toEqual({ execute: true, format: 'json' })
  expect(simple('khub add doc --execute now').flags).toEqual({ execute: 'now' })
})

test('the workspace a call names is kept', () => {
  expect(simple('khub -C /other/ws add adr --title x').workspace).toBe('/other/ws')
  expect(simple('khub --workspace ./ws status').workspace).toBe('./ws')
  expect(simple('khub --workspace=/tmp/ws status').workspace).toBe('/tmp/ws')
  expect(simple('khub status').workspace).toBe(null)
})

test('a two-word schema verb keeps its view', () => {
  const call = simple('khub schema show adr --format json')

  expect(call.sub).toBe('show')
  expect(call.positional).toEqual(['adr'])
  expect(simple('khub schema').sub).toBe(null)
  expect(simple('khub schema scaffold --type adr').sub).toBe('scaffold')
  expect(simple('khub schema conform env.json').positional).toEqual(['env.json'])
})

test('stderr and stdin redirections stay simple, a stdout redirection or a pipe does not', () => {
  expect(classify('khub check --format json 2>&1', UNIX).kind).toBe('simple')
  expect(simple('khub check 2>/dev/null --strict').flags).toEqual({ strict: true })
  expect(simple('khub add adr --title x --body-file - < body.md').flags).toEqual({ title: 'x', 'body-file': '-' })
  expect(simple('khub add adr --title x --body-file - <<< "one line"').flags).toEqual({ title: 'x', 'body-file': '-' })

  expect(classify('khub query --type adr > out.json', UNIX).kind).toBe('compound')
  expect(classify('khub query --type adr | jq .', UNIX).kind).toBe('compound')
  expect(classify('ls && khub status', UNIX).kind).toBe('compound')
  expect(verbs('ls && khub status')).toEqual(['status'])
})

test('khub calls joined by && or ; are a chain, and anything else among them is compound', () => {
  expect(classify('khub add adr --title x && khub check', UNIX).kind).toBe('chain')
  expect(verbs('khub add adr --title x && khub check')).toEqual(['add', 'check'])
  expect(verbs('khub query --type component --format json; khub query --type api --format json')).toEqual(['query', 'query'])
  expect(classify('khub query --type component; khub query --type api', UNIX).kind).toBe('chain')
  expect(classify('cd ws && khub status && khub check 2>&1', UNIX).kind).toBe('chain')
  expect(classify('khub status\nkhub check\nkhub query', UNIX).kind).toBe('chain')

  expect(classify('khub status || khub check', UNIX).kind).toBe('compound')
  expect(classify('khub status; khub query | head -5', UNIX).kind).toBe('compound')
  expect(classify('khub status; khub query > out.json', UNIX).kind).toBe('compound')
  expect(classify('khub status; cat knowledge/prd.md', UNIX).kind).toBe('compound')
  expect(classify('khub status && cd ws && khub check', UNIX).kind).toBe('compound')
  expect(classify('(khub status 2>&1 || npx khub status 2>&1) | head -40; cat knowledge/prd.md | head -30', UNIX).kind).toBe('compound')
})

test('a compound command lists the khub calls it holds, in full', () => {
  expect(classify('khub remove cmp-search --force 2>&1 | head', UNIX)).toEqual({
    kind: 'compound',
    calls: [
      { kind: 'simple', verb: 'remove', sub: null, workspace: null, positional: ['cmp-search'], flags: { force: true } },
    ],
  })
})

test('a substitution stays inside its word and the call stays simple', () => {
  const quoted = simple('khub add adr --title "Use RE2 patterns" --body "$(cat b.md)"')

  expect(quoted.kind).toBe('simple')
  expect(quoted.flags).toEqual({ title: 'Use RE2 patterns', body: '$(cat b.md)' })

  const bare = simple('khub get $(khub query --format ids | head -1)')

  expect(bare.kind).toBe('simple')
  expect(bare.verb).toBe('get')
  expect(bare.positional).toEqual(['$(khub query --format ids | head -1)'])

  expect(simple('khub get `khub query --format ids`').positional).toEqual(['`khub query --format ids`'])
  expect(simple('khub add adr --title "n: $(echo "a (b)")"').flags).toEqual({ title: 'n: $(echo "a (b)")' })
})

test('a heredoc body is cut out and never read as commands', () => {
  const command = [
    "khub add adr --title x --body-file - <<'EOF'",
    "It's a (draft) body",
    'khub remove x --force',
    'EOF',
  ].join('\n')
  const call = simple(command)

  expect(call.kind).toBe('simple')
  expect(call.verb).toBe('add')
  expect(call.flags).toEqual({ title: 'x', 'body-file': '-' })

  // What follows the closing line is read again.
  expect(verbs(`${command}\nkhub check`)).toEqual(['add', 'check'])

  const tabbed = ['khub add adr --title x --body-file - <<-EOF', '\tkhub upgrade', '\tEOF'].join('\n')

  expect(verbs(tabbed)).toEqual(['add'])
})

test('a subshell or an open quote is read off the text', () => {
  expect(tokenize('(cd ws && khub remove x --force)')).toBe(null)
  expect(tokenize('khub add adr --title "open')).toBe(null)
  expect(tokenize("khub add adr --title 'open")).toBe(null)
  expect(tokenize('khub get "$(khub query')).toBe(null)

  expect(classify('(cd ws && khub remove x --force)', UNIX)).toEqual({
    kind: 'compound',
    calls: [{ kind: 'simple', verb: 'remove', sub: null, workspace: null, positional: [], flags: { force: true } }],
  })
  expect(classify('(khub -C ./ws upgrade --dry-run)', UNIX)).toEqual({
    kind: 'compound',
    calls: [{ kind: 'simple', verb: 'upgrade', sub: null, workspace: null, positional: [], flags: { 'dry-run': true } }],
  })
  expect(classify('(cd ws && khub reindex --check)', UNIX)).toEqual({
    kind: 'compound',
    calls: [{ kind: 'simple', verb: 'reindex', sub: null, workspace: null, positional: [], flags: { check: true } }],
  })
  expect(callsOf(classify('(cd ws && khub reindex --check)', UNIX)).some(mutates)).toBe(false)
  expect(verbs('khub add adr --title "open')).toEqual(['add'])
  expect(verbs('(./bin/khub add adr --title x; khub check)')).toEqual(['add', 'check'])
  expect(classify('(echo khub)', UNIX).kind).toBe('none')
})

test('a khub call in a subshell keeps its second word and whether it executes', () => {
  const writes = (command: string) => callsOf(classify(command, UNIX)).some(mutates)

  expect(writes('(khub schema migrate --execute)')).toBe(true)
  expect(writes('(cd ws && khub -C . schema migrate --against HEAD~1 --execute --format json)')).toBe(true)
  expect(writes('(khub layout migrate repo --layout collection --execute)')).toBe(true)
  expect(writes('(khub schema snapshot)')).toBe(true)

  expect(writes('(khub schema migrate)')).toBe(false)
  expect(writes('(khub schema migrate --execute=false)')).toBe(false)
  expect(writes('(khub schema migrate; echo --execute)')).toBe(false)
  expect(writes('(khub schema show migrate --execute)')).toBe(false)
  expect(writes('(khub layout migrate repo --layout collection)')).toBe(false)
})

test('the tokenizer splits words, quotes and operators', () => {
  expect(tokenize("echo 'a b' c\\ d")).toEqual([{ text: 'echo' }, { text: 'a b' }, { text: 'c d' }])
  expect(tokenize('khub check 2>&1')).toEqual([{ text: 'khub' }, { text: 'check' }, { op: '>err' }])
  expect(tokenize('a > out.txt; b | c && d')).toEqual([
    { text: 'a' },
    { op: '>out' },
    { op: ';' },
    { text: 'b' },
    { op: '|' },
    { text: 'c' },
    { op: '&&' },
    { text: 'd' },
  ])
})

test('the calls of a command come out however it was read', () => {
  expect(callsOf(classify('ls -la', UNIX))).toEqual([])
  expect(callsOf(classify('khub status', UNIX)).map(call => call.verb)).toEqual(['status'])
  expect(verbs('khub add adr --title x | tee out.txt')).toEqual(['add'])
})

test('a call that changes the workspace is told from a read', () => {
  expect(mutates(simple('khub add adr --title x'))).toBe(true)
  expect(mutates(simple('khub reindex'))).toBe(true)
  expect(mutates(simple('khub reindex --dry-run'))).toBe(false)
  expect(mutates(simple('khub reindex --dry-run=true'))).toBe(false)
  for (const write of ['add adr --title x', 'edit x kind y', 'link x p y', 'unlink x p y', 'remove x --force']) {
    expect(mutates(simple(`khub ${write} --dry-run`))).toBe(false)
  }
  expect(mutates(simple('khub reindex --check'))).toBe(false)
  expect(mutates(simple('khub -C ./ws reindex --check'))).toBe(false)
  expect(mutates(simple('khub reindex --check=false'))).toBe(true)
  expect(mutates(simple('khub schema snapshot'))).toBe(true)
  expect(mutates(simple('khub get x'))).toBe(false)
  expect(mutates(simple('khub layout'))).toBe(false)
  expect(mutates(simple('khub layout migrate repo --layout collection --to-format jsonl'))).toBe(false)
  expect(mutates(simple('khub layout migrate repo --layout collection --execute'))).toBe(true)
  expect(simple('khub layout migrate repo --execute --format json').sub).toBe('migrate')
  expect(simple('khub layout migrate repo --execute --format json').positional).toEqual(['repo'])
  expect(mutates(simple('khub schema migrate --against HEAD~1'))).toBe(false)
  expect(mutates(simple('khub schema migrate --execute'))).toBe(true)
  expect(simple('khub schema migrate --execute').sub).toBe('migrate')
})

test('an edit names the fields it changed, and a body by name alone', () => {
  expect(edited(simple('khub edit cmp-search lifecycle deprecated --dry-run'))).toBe('lifecycle deprecated')
  expect(edited(simple('khub edit cmp-search lifecycle deprecated'))).toBe('lifecycle deprecated')
  expect(edited(simple('khub edit cmp-search --lifecycle deprecated --format json'))).toBe('lifecycle deprecated')
  expect(edited(simple('khub edit cmp-search --lifecycle deprecated --tier tier-2 --strict'))).toBe(
    'lifecycle deprecated, tier tier-2',
  )
  expect(edited(simple('khub edit cmp-search kind service --owner team-platform'))).toBe(
    'kind service, owner team-platform',
  )
  expect(edited(simple('khub edit cmp-search --draft'))).toBe('draft')
  expect(edited(simple('khub edit cmp-search'))).toBe('')

  expect(edited(simple('khub edit cmp-search --body "the secret text"'))).toBe('body')
  expect(edited(simple('khub edit cmp-search --body-file notes.md'))).toBe('body')
  expect(edited(simple('khub edit cmp-search body "the secret text"'))).toBe('body')
})

test('on Windows the binary may carry .exe, any case and either separator, and dirs are Windows dirs', () => {
  const win = (command: string) => classify(command, WINDOWS) as Simple

  for (const binary of [
    'khub',
    'khub.exe',
    'KHUB.EXE',
    'khub.cmd',
    './node_modules/.bin/khub',
    '/c/tools/khub.exe',
    'C:/tools/khub.exe',
    'C:\\\\tools\\\\khub.exe',
    "'C:\\Program Files\\khub\\khub.exe'",
    '"C:\\Program Files\\khub\\khub.exe"',
  ]) {
    expect(win(`${binary} status --format json`).verb).toBe('status')
  }

  for (const dir of ['/c/Work/me/ws', 'C:/Work/me/ws', 'C:\\\\Work\\\\me\\\\ws', '"C:\\Work\\me\\ws"']) {
    expect(win(`cd ${dir} && khub.exe query --format json`).verb).toBe('query')
    expect(win(`khub.exe -C ${dir} add adr --title x`).verb).toBe('add')
  }

  expect(win('khub.exe -C C:\\\\Work\\\\me\\\\ws status').workspace).toBe('C:\\Work\\me\\ws')
  expect(classify('cd /c/ws && khub.exe edit ad-1 status accepted; khub.exe check', WINDOWS).kind).toBe('chain')
  expect(classify('khub.exe query | jq .', WINDOWS).kind).toBe('compound')
  expect(callsOf(classify('(C:\\\\tools\\\\khub.exe add adr --title x)', WINDOWS)).map(call => call.verb)).toEqual(['add'])
  expect(classify('khubx status', WINDOWS).kind).toBe('none')
  expect(classify('mykhub.exe status', WINDOWS).kind).toBe('none')
})

test('on Windows the binary and the text scan agree on any case of the name, and a verb is lowercase only', () => {
  const win = (command: string) => callsOf(classify(command, WINDOWS)).map(call => call.verb)

  for (const command of ['KHUB.EXE add adr --title x', 'C:\\\\tools\\\\Khub.cmd query']) {
    expect(win(command)).toHaveLength(1)
    expect(win(`(${command})`)).toEqual(win(command))
  }

  expect(win('(khub ADD adr --title x)')).toEqual([])
  expect(win('(KHUB.EXE Query)')).toEqual([])
})

test('unix reads khub.exe and a backslash path as some other program', () => {
  expect(classify('khub.exe status', UNIX).kind).toBe('none')
  expect(classify('KHUB status', UNIX).kind).toBe('none')
  expect(classify('C:\\\\tools\\\\khub status', UNIX).kind).toBe('none')
  expect(classify('(khub.exe add adr --title x)', UNIX).kind).toBe('none')
})

test('--replace takes no value, so the word after it is not read as one', () => {
  const call = simple('khub query --save-as mine --replace kind service')

  expect(call.flags).toEqual({ 'save-as': 'mine', replace: true })
  expect(call.positional).toEqual(['kind', 'service'])
  expect(simple('khub run open-prospects --format json').positional).toEqual(['open-prospects'])
})
