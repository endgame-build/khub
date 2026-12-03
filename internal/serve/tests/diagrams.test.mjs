import test from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';

// diagrams.js listens on window and uses timers; a fake window collects the
// listener so a test can play the frame's side.
const listeners = {};
globalThis.window = { addEventListener(type, fn) { listeners[type] = fn; } };
const code = await readFile(new URL('../ui/diagrams.js', import.meta.url), 'utf8');
const { drawDiagram } = await import('data:text/javascript;base64,' + Buffer.from(code).toString('base64'));

function fakeFrame() {
  const sent = [];
  const on = {};
  const frame = {
    isConnected: false, hidden: false, style: {},
    contentWindow: { postMessage(m) { sent.push(m); } },
    addEventListener(type, fn) { on[type] = fn; }
  };
  const why = { hidden: true, textContent: '' };
  const details = { open: false };
  const figure = { querySelector(sel) { return sel === '.diagram-error' ? why : details; } };
  return { frame, figure, why, details, sent, on };
}

const turn = () => new Promise((r) => setTimeout(r, 0));
const say = (d, data) => listeners.message({ source: d.frame.contentWindow, data });

test('a drawn height is remembered, and the same source starts at it next time', async () => {
  const a = fakeFrame();
  drawDiagram(a.frame, 'graph TD; A-->B;', a.figure);
  a.frame.isConnected = true;
  say(a, { ready: true });
  assert.equal(a.sent[0].text, 'graph TD; A-->B;');
  say(a, { id: a.sent[0].id, height: 640 });
  assert.equal(a.frame.style.height, '640px');
  const b = fakeFrame();
  drawDiagram(b.frame, 'graph TD; A-->B;', b.figure);
  assert.equal(b.frame.style.height, '640px');
  b.frame.isConnected = true;
  a.frame.isConnected = false;
  say(b, { ready: true });
  say(b, { id: b.sent[0].id, height: 10 });
  await turn();
});

test('a frame that left the page is forgotten, one not yet attached is kept', async () => {
  const gone = fakeFrame();
  drawDiagram(gone.frame, 'x', gone.figure);
  await turn();
  // Made in this task and not yet attached: kept even though not connected.
  const fresh = fakeFrame();
  drawDiagram(fresh.frame, 'y', fresh.figure);
  const later = fakeFrame();
  drawDiagram(later.frame, 'z', later.figure);
  say(gone, { ready: true });
  assert.equal(gone.sent.length, 0, 'a frame that left the page gets no source');
  say(fresh, { ready: true });
  assert.equal(fresh.sent.length, 1, 'a frame made in this task is still known');
  await turn();
});

test('an error hides the frame and opens the source with the reason', async () => {
  const d = fakeFrame();
  drawDiagram(d.frame, 'nope', d.figure);
  d.frame.isConnected = true;
  say(d, { ready: true });
  say(d, { id: d.sent[0].id, error: 'Parse error on line 1' });
  assert.equal(d.frame.hidden, true);
  assert.equal(d.why.hidden, false);
  assert.match(d.why.textContent, /Parse error on line 1/);
  assert.equal(d.details.open, true);
  await turn();
});

test('a frame that loads and never says it is ready fails with a reason', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const d = fakeFrame();
  drawDiagram(d.frame, 'silent', d.figure);
  d.frame.isConnected = true;
  d.on.load();
  t.mock.timers.tick(3000);
  assert.equal(d.frame.hidden, true);
  assert.match(d.why.textContent, /did not start/);
  assert.equal(d.details.open, true);
});

test('a picture past the height bound is cut and the reader is told', async () => {
  const d = fakeFrame();
  drawDiagram(d.frame, 'tall', d.figure);
  d.frame.isConnected = true;
  say(d, { ready: true });
  say(d, { id: d.sent[0].id, height: 3500 });
  assert.equal(d.frame.style.height, '3500px', 'a tall picture gets its height');
  assert.equal(d.why.hidden, true);
  say(d, { id: d.sent[0].id, height: 50000 });
  assert.equal(d.frame.style.height, '20000px');
  assert.equal(d.frame.hidden, false);
  assert.match(d.why.textContent, /cut off/);
  const again = fakeFrame();
  drawDiagram(again.frame, 'tall', again.figure);
  assert.equal(again.frame.style.height, '3500px', 'a cut height is not remembered');
  await turn();
});

test('a frame that said it is ready is never failed by a timer', async (t) => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const d = fakeFrame();
  drawDiagram(d.frame, 'quick', d.figure);
  d.frame.isConnected = true;
  d.on.load();
  say(d, { ready: true });
  t.mock.timers.tick(60000);
  say(d, { id: d.sent[0].id, height: 200 });
  assert.equal(d.frame.hidden, false);
  assert.equal(d.why.hidden, true);
});
