package errs

import (
	"strings"
	"testing"
)

// An id is a file's name and can hold anything a shell would run, so the
// command a refusal offers carries only an id every shell reads as itself.
func TestConcurrentModificationOffersASafeCommand(t *testing.T) {
	for id, command := range map[string]string{
		"requirement/req-a_1.b":         "`khub get requirement/req-a_1.b`",
		"requirement/a;printf INJECTED": "`khub get`",
		"requirement/a b":               "`khub get`",
		"requirement/$(id)":             "`khub get`",
		"requirement/a`id`":             "`khub get`",
		"requirement/a\nid":             "`khub get`",
	} {
		msg := ConcurrentModification(id, "old", "new").Message
		if !strings.Contains(msg, "Read it again with "+command+", then") {
			t.Errorf("%q: %s", id, msg)
		}
	}
}
