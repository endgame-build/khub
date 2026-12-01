// diagrams.js — the page's side of the sandboxed diagram frame.
//
// Each diagram sits in a frame of its own (diagram.html, drawn by diagram.js).
// The frame says when it is ready; this sends it the source, then sizes the
// frame to the picture it reports or, when the source does not parse, hides the
// frame and shows why above the source. Messages count only when they come from
// the window of a frame this module made.

var frames = [];

window.addEventListener('message', function (e) {
  var f = frames.find(function (x) { return x.frame.contentWindow === e.source; });
  var d = e.data;
  if (!f || !d || typeof d !== 'object') return;
  if (d.ready === true) {
    f.frame.contentWindow.postMessage({ id: f.id, text: f.text }, '*');
  } else if (d.id === f.id && typeof d.height === 'number' && d.height > 0) {
    f.frame.style.height = Math.min(d.height, 2000) + 'px';
  } else if (d.id === f.id && typeof d.error === 'string') {
    f.frame.hidden = true;
    f.why.hidden = false;
    f.why.textContent = 'The diagram did not draw: ' + d.error;
    f.figure.querySelector('details').open = true;
  }
});

var count = 0;

// drawDiagram hands one diagram's source to its frame.
export function drawDiagram(frame, text, figure) {
  count += 1;
  frames = frames.filter(function (x) { return x.frame.isConnected || !x.seen; });
  frames.push({ frame: frame, figure: figure, why: figure.querySelector('.diagram-error'), text: text, id: 'd' + count });
}
