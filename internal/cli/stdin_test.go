package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
)

// readStdin keeps input up to canon.MaxTextBytes and refuses more with the
// real size, as a file read does.
func TestReadStdinCap(t *testing.T) {
	for _, size := range []int{canon.MaxTextBytes, canon.MaxTextBytes + 10} {
		path := filepath.Join(t.TempDir(), "in")
		if err := os.WriteFile(path, []byte(strings.Repeat("a", size)), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stdin
		os.Stdin = f
		got, err := readStdin()
		os.Stdin = saved
		_ = f.Close()
		var located *errs.Located
		switch {
		case size <= canon.MaxTextBytes && (err != nil || len(got) != size):
			t.Errorf("size %d: got %d bytes, err %v", size, len(got), err)
		case size > canon.MaxTextBytes && (!errors.As(err, &located) || located.Code != "malformed_entity" ||
			!strings.Contains(located.Message, "4194314 bytes")):
			t.Errorf("size %d: err %v", size, err)
		}
	}
}
