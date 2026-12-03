// diagram.js — runs inside the sandboxed frame (diagram.html), never in the
// page that holds entity data.
//
// The page posts { id, text } with the source of one mermaid diagram; this
// draws it and answers { id, height } once it is on screen, or { id, error }
// when the source does not parse. The frame has an opaque origin, no network
// and no access to the page, so a diagram source can do no more than draw. It
// accepts a message only from its parent window and answers only to it.

var out = document.getElementById('out');
var current = null;

// Past maxTextSize mermaid draws a picture of its refusal instead of throwing,
// and on a failed render it draws its own error picture; suppressErrorRendering
// makes the second throw, and draw checks the first, so either reaches the page
// as a reason beside the source.
var MAX_TEXT = 50000;
mermaid.initialize({ startOnLoad: false, securityLevel: 'strict', theme: 'neutral', maxTextSize: MAX_TEXT, suppressErrorRendering: true });

// why is a parse failure in a line or two: where it failed and what was expected.
function why(e) {
  var lines = String((e && e.message) || e).split('\n').filter(Boolean);
  return lines.length > 1 ? lines[0] + ' ' + lines[lines.length - 1] : lines[0] || 'unknown error';
}

function tell(msg) { parent.postMessage(msg, '*'); }

function height() {
  return Math.ceil(document.documentElement.getBoundingClientRect().height);
}

async function draw(id, text) {
  current = id;
  if (text.length > MAX_TEXT) {
    tell({ id: id, error: 'the source is longer than ' + MAX_TEXT + ' characters.' });
    return;
  }
  try {
    await mermaid.parse(text);
  } catch (e) {
    tell({ id: id, error: why(e) });
    return;
  }
  var node = document.createElement('div');
  node.className = 'mermaid';
  node.textContent = text;
  while (out.firstChild) out.removeChild(out.firstChild);
  out.appendChild(node);
  try {
    await mermaid.run({ nodes: [node] });
  } catch (e) {
    tell({ id: id, error: why(e) });
    return;
  }
  tell({ id: id, height: height() });
}

window.addEventListener('message', function (e) {
  if (e.source !== parent) return;
  var d = e.data;
  if (!d || typeof d.id !== 'string' || typeof d.text !== 'string') return;
  draw(d.id, d.text);
});

if (typeof ResizeObserver === 'function') {
  new ResizeObserver(function () { if (current) tell({ id: current, height: height() }); }).observe(document.body);
}

tell({ ready: true });
