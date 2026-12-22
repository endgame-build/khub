package assets

// During dual-ship a second test pinned these bytes against
// src/khub/assets/cytoscape.min.js, because `khub viz` inlined the library from
// both the Go binary and the Python wheel and the two copies could drift. The
// Python copy is gone, so that guard has nothing left to compare and was
// removed with it. The self-containment check below is the one that still has a
// job.

import (
	"regexp"
	"strings"
	"testing"
)

// The layout engine is held to the same guarantee, and to the page's CSP:
// no network, no DOM, nothing evaluated from strings.
func TestDagreIsOfflineAndCSPSafe(t *testing.T) {
	if len(DagreJS) < 30_000 || !strings.HasPrefix(DagreJS, `"use strict";var dagre=`) {
		t.Fatalf("embedded dagre is not the expected bundle (%d bytes)", len(DagreJS))
	}
	for _, banned := range []string{"http://", "https://", "eval(", "new Function", "document.", "XMLHttpRequest", "fetch("} {
		if strings.Contains(DagreJS, banned) {
			t.Errorf("dagre bundle contains %q", banned)
		}
	}
}

// The self-containment guarantee: the library itself must not pull anything
// over the network (PRJ-005 / REQ-PRJ003-02).
func TestCytoscapeIsSubstantialAndOffline(t *testing.T) {
	if len(CytoscapeJS) < 200_000 {
		t.Fatalf("embedded library is only %d bytes", len(CytoscapeJS))
	}
	for _, tag := range []string{`src="http`, `src='http`, `href="http`, `href='http`} {
		if strings.Contains(CytoscapeJS, tag) {
			t.Errorf("the library references an external asset (%q)", tag)
		}
	}
}

// The diagram library runs in a frame whose CSP allows scripts from this origin
// only, so the bundle must not build code from strings: no eval, and no
// Function constructor, called with or without `new`. The bundle holds lodash's
// global lookup, `Function("return this")()`, four times, each behind a test of
// `self` that a browser frame passes, so it never runs; those are counted and
// any other call fails.
func TestMermaidIsCSPSafe(t *testing.T) {
	if len(MermaidJS) < 1_000_000 || !strings.HasSuffix(strings.TrimSpace(MermaidJS), `.default;`) {
		t.Fatalf("embedded mermaid is not the expected bundle (%d bytes)", len(MermaidJS))
	}
	for _, banned := range []string{"eval(", "new Function"} {
		if strings.Contains(MermaidJS, banned) {
			t.Errorf("mermaid bundle contains %q", banned)
		}
	}
	const globalLookup = `Function("return this")`
	calls := regexp.MustCompile(`(?:^|[^A-Za-z0-9_$.])Function\s*\(`).FindAllStringIndex(MermaidJS, -1)
	lookups := 0
	for _, at := range calls {
		rest := MermaidJS[at[0]:]
		if i := strings.Index(rest, "Function"); strings.HasPrefix(rest[i:], globalLookup) {
			lookups++
			continue
		}
		t.Errorf("mermaid bundle calls the Function constructor: %q", rest[:min(len(rest), 60)])
	}
	if lookups != 4 {
		t.Errorf("mermaid bundle holds %d global lookups %s, want 4; check the new ones never run in a browser", lookups, globalLookup)
	}
}
