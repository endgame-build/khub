// Package mdlink renders and reads markdown link destinations. One home for the
// destination encoding, shared by every surface that emits a file link
// (reindex's index.md, export's bundle, wire's managed block), so a path that
// one surface renders correctly cannot break in another — and the reader of
// them: RelativeLinks finds the relative destinations a body links to, for
// validate's dead-link gaps.
package mdlink

import "strings"

// LinkDest returns p as a markdown link destination: a URI reference (RFC
// 3986), as OKF 0.3 §6 requires. Every byte outside the unreserved set and
// the `/` separator is percent-encoded, uppercase: a space, a parenthesis or
// bracket (structural in a markdown link), `#` and `?` (which would start a
// fragment or a query), `%`, `:` (which in a first segment would read as a
// URI scheme) and each byte of a non-ASCII character. A clean path stays as
// it is, so the common case reads plainly.
func LinkDest(p string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if unreserved(c) || c == '/' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}

// unreserved reports an RFC 3986 unreserved byte: ALPHA / DIGIT / - . _ ~.
func unreserved(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '-' || c == '.' || c == '_' || c == '~'
}
