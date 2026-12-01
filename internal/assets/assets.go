// Package assets carries the vendored browser assets khub inlines into its
// derived artifacts — the Go home of src/khub/assets/, which core/viz.py
// reaches through `_ASSETS = .../assets` and reads with `.read_text()`.
//
// Embedding rather than reading at runtime is what keeps `khub viz` a single
// static binary: the Python package shipped the file inside the wheel, and the
// Go build has no wheel to read from.
package assets

import _ "embed"

// CytoscapeJS is the whole cytoscape.min.js library, byte-identical to
// src/khub/assets/cytoscape.min.js. viz inlines it in a <script> tag so the
// rendered HTML opens with no network (PRJ-005 / REQ-PRJ003-02).
//
//go:embed cytoscape.min.js
var CytoscapeJS string

// DagreJS is @dagrejs/dagre 3.1.3's dist/dagre.min.js, byte-identical to the
// npm tarball (sha256 54a503e346f93ca0bb10abe7999587e037262935687aca45eb4e4b0f64bbb578):
// a self-contained IIFE with graphlib bundled that defines the `dagre`
// global. `khub serve` uses it to lay the ontology diagram out in layers, so
// no type box can overlap another (internal/serve/ui/layout.js). MIT; the
// license is at LICENSE.dagre.
//
//go:embed dagre.min.js
var DagreJS string

// MermaidJS is mermaid 11.17.2's dist/mermaid.min.js, byte-identical to the npm
// tarball (sha256 581ed7d74bd9048d0e3a91363927d72ef22942d7722546b27f7cc29e35390eb8):
// a self-contained script that defines the `mermaid` global. `khub serve` loads
// it only inside the sandboxed diagram frame (internal/serve/ui/diagram.html),
// never in the page that holds entity data. MIT; the license is at
// LICENSE.mermaid.
//
//go:embed mermaid.min.js
var MermaidJS string
