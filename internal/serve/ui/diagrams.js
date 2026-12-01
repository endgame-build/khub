// diagrams.js — the page's side of the sandboxed diagram frame.
//
// Each diagram sits in a frame of its own (diagram.html, drawn by diagram.js).
// The frame says when it is ready; this sends it the source, then sizes the
// frame to the picture it reports or, when the source does not parse, hides the
// frame and shows why above the source. Messages count only when they come from
// the window of a frame this module made.
//
// A frame that loads and never says it is ready is a failure too: the reader
// gets the reason and the source rather than an empty box. Layout itself has no
// clock. The frame bounds the source it takes, and where frames share a thread
// a clock here would count the wait behind other diagrams as this one's.

var READY_MS = 3000;   // from the frame's load event to its ready message

// The frame takes no pointer, so it cannot scroll: it grows to the picture and
// the page scrolls. MAX_HEIGHT only bounds what a frame can ask of the page;
// a picture past it is cut, and the reader is told.
var MAX_HEIGHT = 20000;

var frames = [];

// heights remembers the last height each source drew at, so a page drawn again
// (back, forward, a refresh that found a change) lays out at its final length
// before the frames report, and the scroll the page puts back lands where the
// reader was. Bounded: the oldest source is forgotten first.
var heights = new Map();
var HEIGHTS_MAX = 200;

function remember(text, h) {
  heights.delete(text);
  heights.set(text, h);
  if (heights.size > HEIGHTS_MAX) heights.delete(heights.keys().next().value);
}

function wait(f, ms, why) {
  clearTimeout(f.timer);
  f.timer = setTimeout(function () { fail(f, why); }, ms);
}

function fail(f, why) {
  clearTimeout(f.timer);
  f.done = true;
  f.frame.hidden = true;
  f.why.hidden = false;
  f.why.textContent = 'The diagram did not draw: ' + why;
  var src = f.figure.querySelector('details');
  if (src) src.open = true;
}

window.addEventListener('message', function (e) {
  var f = frames.find(function (x) { return x.frame.contentWindow === e.source; });
  var d = e.data;
  if (!f || f.done || !d || typeof d !== 'object') return;
  if (d.ready === true) {
    clearTimeout(f.timer);
    f.started = true;
    f.frame.contentWindow.postMessage({ id: f.id, text: f.text }, '*');
  } else if (d.id === f.id && typeof d.height === 'number' && d.height > 0) {
    var cut = d.height > MAX_HEIGHT;
    var h = cut ? MAX_HEIGHT : d.height;
    f.frame.style.height = h + 'px';
    f.why.hidden = !cut;
    f.why.textContent = cut ? 'The diagram is taller than ' + MAX_HEIGHT + 'px and is cut off; its source is below.' : '';
    if (!cut) remember(f.text, h);
  } else if (d.id === f.id && typeof d.error === 'string') {
    fail(f, d.error);
  }
});

// Frames are made while a body is built and attached when it is put on screen,
// in the same task. An entry is dropped once its frame has left the page, but
// never in the task that made it, before it had the chance to be attached.
var tick = 0;
var bumping = false;
function bump() {
  if (bumping) return;
  bumping = true;
  setTimeout(function () { tick += 1; bumping = false; }, 0);
}

var count = 0;

// drawDiagram hands one diagram's source to its frame.
export function drawDiagram(frame, text, figure) {
  frames = frames.filter(function (x) {
    if (x.frame.isConnected || x.tick === tick) return true;
    clearTimeout(x.timer);
    return false;
  });
  count += 1;
  var f = { frame: frame, figure: figure, why: figure.querySelector('.diagram-error'), text: text, id: 'd' + count, tick: tick, timer: 0, done: false, started: false };
  frames.push(f);
  bump();
  var known = heights.get(text);
  if (known) frame.style.height = known + 'px';
  // The load event fires once the frame's scripts have run, mermaid's
  // included; a frame that loaded and did not say it was ready never will.
  // A lazy frame below the fold loads only when the reader nears it, so the
  // clock starts at load, not here.
  frame.addEventListener('load', function () {
    if (!f.done && !f.started) wait(f, READY_MS, 'the drawing library did not start.');
  });
}
