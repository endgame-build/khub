package errs

import "testing"

// A file name can hold what a terminal acts on, so a message quotes it.
func TestUnreadablePathsQuotesControlCharacters(t *testing.T) {
	got := UnreadablePaths([]string{"memos/é b.md", "memos/a\x1b[2J.md", "memos/a\u009b2J.md"})
	if want := `3 paths khub cannot read: memos/é b.md, "memos/a\x1b[2J.md", "memos/a\u009b2J.md"`; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}
