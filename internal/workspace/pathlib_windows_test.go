package workspace

import (
	"path/filepath"
	"testing"
)

// The real filepath.VolumeName behind pathVolume: a drive or UNC path is
// absolute, so init's target keeps its volume instead of reading as relative.
func TestPathHelpersRealVolumes(t *testing.T) {
	cases := map[string][3]string{ // path -> {pyPath, pyParent, pyName}
		"C:/Work/me/ws/":     {"C:/Work/me/ws", "C:/Work/me", "ws"},
		"C:/":                {"C:/", "C:/", ""},
		"//srv/share/ws/sub": {"//srv/share/ws/sub", "//srv/share/ws", "sub"},
		"rel/ws":             {"rel/ws", "rel", "ws"},
	}
	for in, want := range cases {
		got := [3]string{pyPath(in), pyParent(in), pyName(in)}
		if got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
	if got := pyJoin("C:/ws", ".khub", "config.yaml"); got != "C:/ws/.khub/config.yaml" {
		t.Errorf("pyJoin = %q", got)
	}
	if got := pyParts("C:/ws/node_modules"); len(got) != 2 || got[0] != "ws" {
		t.Errorf("pyParts = %q", got)
	}
}

// No relative path leads from one drive to another, and a source rooted
// without a drive (`\presets`) follows the working directory's drive, so both
// are recorded absolute. A backslash in the source is recorded as a slash.
func TestRecordedSourceAcrossDrives(t *testing.T) {
	t.Chdir(t.TempDir())
	abs := func(p string) string {
		full, err := filepath.Abs(p)
		if err != nil {
			t.Fatal(err)
		}
		return filepath.ToSlash(full)
	}
	cwd, err := filepath.EvalSymlinks(abs(".")) // spells a short 8.3 name out
	if err != nil {
		t.Fatal(err)
	}
	cwd = filepath.ToSlash(cwd)
	for _, tc := range []struct{ source, target, want string }{
		{"presets", `Q:\ws`, cwd + "/presets"},
		{`Q:\presets`, "ws", "Q:/presets"},
		{`\presets`, "ws", abs(`\presets`)},
		{`sub\presets`, "ws", "../sub/presets"},
	} {
		got, err := recordedSource(pyPath(filepath.ToSlash(tc.source)), pyPath(filepath.ToSlash(tc.target)))
		if err != nil || got != tc.want {
			t.Errorf("recordedSource(%q, %q) = %q, %v; want %q", tc.source, tc.target, got, err, tc.want)
		}
	}
}
