package canon

import (
	"errors"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/omap"
)

type chunks struct {
	text  strings.Builder
	most  int
	limit int // bytes taken before each write fails, 0 for none

	writes int
}

func (c *chunks) Write(p []byte) (int, error) {
	c.writes++
	if c.limit > 0 && c.text.Len()+len(p) > c.limit {
		return 0, errStopped
	}
	c.most = max(c.most, len(p))
	return c.text.Write(p)
}

var errStopped = errors.New("stopped")

// WriteCLI prints EncodeCLI's bytes and holds about one value of them at a time,
// so many mentions of one large value cost what one does.
func TestWriteCLIStreams(t *testing.T) {
	record := omap.New()
	record.Set("body", strings.Repeat("a \"é\" \n", 100_000))
	one, err := EncodeCLI(record)
	if err != nil {
		t.Fatal(err)
	}
	doc := []any{record, record, record, int64(1), nil, []any{}, omap.New()}
	want, err := EncodeCLI(doc)
	if err != nil {
		t.Fatal(err)
	}
	out := chunks{}
	if err := WriteCLI(&out, doc); err != nil {
		t.Fatal(err)
	}
	if out.text.String() != want+"\n" {
		t.Error("WriteCLI and EncodeCLI print different bytes")
	}
	if out.most > len(one)+spillAt {
		t.Errorf("WriteCLI held %d bytes", out.most)
	}
	stopped := chunks{limit: 1}
	if err := WriteCLI(&stopped, doc); !errors.Is(err, errStopped) || stopped.writes != 1 {
		t.Errorf("a failed write returns %v after %d writes", err, stopped.writes)
	}
}

// Brackets are refused before they overflow the stack.
func TestJSONDepthIsBounded(t *testing.T) {
	nested := func(n int) []byte { return []byte(strings.Repeat("[", n) + strings.Repeat("]", n)) }
	if _, err := DecodeOrderedJSONStrict(nested(MaxJSONDepth)); err != nil {
		t.Errorf("%d levels: %v", MaxJSONDepth, err)
	}
	for _, text := range [][]byte{nested(MaxJSONDepth + 1), nested(2_000_000), []byte(strings.Repeat(`{"a":`, 800_000))} {
		if _, err := DecodeOrderedJSONStrict(text); err == nil || !strings.Contains(err.Error(), "levels deep") {
			t.Errorf("%d bytes of nesting: %v", len(text), err)
		}
	}
}
