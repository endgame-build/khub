package errs

import (
	"strings"
	"testing"
)

// A file name can hold what a terminal acts on, so a message quotes it.
func TestUnreadablePathsQuotesControlCharacters(t *testing.T) {
	got := UnreadablePaths([]string{"memos/é b.md", "memos/a\x1b[2J.md", "memos/a\u009b2J.md"})
	if want := `3 paths khub cannot read: memos/é b.md, "memos/a\x1b[2J.md", "memos/a\u009b2J.md"`; got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

// A lost name comes from an entity's own keys. The message quotes it for the
// terminal and for a shell, where the flag still names the loss, and the
// structured names stay as they are.
func TestUpgradeDataLossQuotesNames(t *testing.T) {
	e := UpgradeDataLoss([]Loss{
		{Kind: "field", Type: "note", Name: "addr.zip", Entities: 1},
		{Kind: "field", Type: "note", Name: "addr.old\x1b[2J", Entities: 1},
		{Kind: "field", Type: "note", Name: "addr.it's; ls", Entities: 1},
	})
	for _, want := range []string{
		"field note.addr.zip (1 entity)", "--accept-loss note.addr.zip ",
		`field "note.addr.old\x1b[2J" (1 entity)`, `--accept-loss $'note.addr.old\x1b[2J' `,
		"field note.addr.it's; ls (1 entity)", `--accept-loss 'note.addr.it'\''s; ls'`,
	} {
		if !strings.Contains(e.Message, want) {
			t.Errorf("no %s in %s", want, e.Message)
		}
	}
	if strings.Contains(e.Message, "\x1b") || e.Expected[1] != "note.addr.old\x1b[2J" {
		t.Errorf("message %q, expected %q", e.Message, e.Expected)
	}
}

func TestShellWordEscapesEveryByteOfAControl(t *testing.T) {
	if got, want := shellWord("a'\\\u009b1"), `$'a\'\\\xc2\x9b1'`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}
