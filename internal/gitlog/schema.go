package gitlog

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/introspect"
	"github.com/endgame-build/khub/internal/presets"
	"github.com/endgame-build/khub/internal/schema"
)

var objectID = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// SchemaAt resolves the schema the workspace at root had at a commit, and
// returns it with the commit's id. ref is any name git resolves to a commit.
// The workspace may sit in a subfolder of the repository, as long as it sat
// there at that commit too. The base block is this binary's, and the schema
// may be in khub's own vocabulary. Nothing is fetched, so what a shallow or a
// partial clone lacks is refused by name.
func SchemaAt(root, ref string) (*schema.ResolvedSchema, string, error) {
	switch repo, err := Probe(root); {
	case err != nil:
		return nil, "", err
	case repo == RepoNone:
		return nil, "", errs.NoGitRepository()
	}
	// A leading dash would be read as an option, and git takes no control
	// character in a name.
	if ref == "" || ref[0] == '-' || strings.ContainsFunc(ref, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return nil, "", errs.UnknownRef(ref)
	}
	out, code, err := run(root, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return nil, "", err
	}
	commit := strings.TrimSpace(out)
	if code != 0 || !objectID.MatchString(commit) {
		shallow, _, err := run(root, "rev-parse", "--is-shallow-repository")
		if err != nil {
			return nil, "", err
		}
		if strings.TrimSpace(shallow) == "true" {
			return nil, "", errs.RefNotFetched(ref, "this clone is shallow, so it may lack the commit. "+
				"Fetch the history with `git fetch --unshallow`, or check the name")
		}
		return nil, "", errs.UnknownRef(ref)
	}
	layers, err := layersAt(root, ref, commit)
	if err != nil {
		return nil, "", err
	}

	dir, err := os.MkdirTemp("", "khub-schema-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(dir)
	if err := os.Mkdir(filepath.Join(dir, ".khub"), 0o777); err != nil {
		return nil, "", err
	}
	for name, text := range layers {
		if err := os.WriteFile(filepath.Join(dir, ".khub", name), []byte(text), 0o666); err != nil {
			return nil, "", err
		}
	}
	resolved, err := introspect.LoadSchemaAnyVocabulary(dir)
	if err != nil {
		cause := strings.ReplaceAll(err.Error(), filepath.ToSlash(dir)+"/", "")
		return nil, "", errs.SchemaAtRefUnreadable(ref, strings.ReplaceAll(cause, dir+string(os.PathSeparator), ""))
	}
	return resolved, commit, nil
}

// layersAt reads the schema's layer files as commit holds them, by file name.
func layersAt(root, ref, commit string) (map[string]string, error) {
	args := []string{"ls-tree", "-z", commit, "--"}
	for _, name := range []string{presets.OntologyFile, presets.PolicyFile, presets.StorageFile} {
		args = append(args, ".khub/"+name)
	}
	// ls-tree reads its paths from the folder git runs in, so a workspace in a
	// subfolder needs no prefix.
	out, code, err := run(root, args...)
	if err != nil {
		return nil, err
	}
	const missing = "this partial clone lacks its files. Fetch them with `git fetch --refetch`, or compare in a full clone"
	if code != 0 {
		return nil, errs.RefNotFetched(ref, missing)
	}
	ids := map[string]string{}
	var want []string
	for _, entry := range strings.Split(out, "\x00") {
		head, path, ok := strings.Cut(entry, "\t")
		f := strings.Fields(head)
		if !ok || len(f) != 3 {
			continue
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if !strings.HasPrefix(f[0], "100") {
			return nil, errs.SchemaAtRefUnreadable(ref, ".khub/"+name+" is not a regular file")
		}
		ids[name] = f[2]
		want = append(want, f[2])
	}
	if ids[presets.OntologyFile] == "" {
		return nil, errs.NoSchemaAtRef(ref)
	}
	held, err := blobs(root, want)
	if err != nil {
		return nil, err
	}
	layers := map[string]string{}
	for name, id := range ids {
		if held[id].State != BlobHeld {
			return nil, errs.RefNotFetched(ref, missing)
		}
		layers[name] = held[id].Text
	}
	return layers, nil
}
