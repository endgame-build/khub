package project

import (
	"errors"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/endgame-build/khub/internal/canon"
	"github.com/endgame-build/khub/internal/errs"
	"github.com/endgame-build/khub/internal/index"
	"github.com/endgame-build/khub/internal/schema"
)

var (
	headingLine = regexp.MustCompile(`^#{1,6}(\s|$)`)
	listLine    = regexp.MustCompile(`^\s*[*+-]\s`)
	logDate     = regexp.MustCompile(`^##\s+\d{4}-\d{2}-\d{2}\s*$`)
)

// OKFNonconformant lists the Markdown files that keep the workspace from being
// an OKF 0.3 bundle (SPEC §11.1), as sorted workspace-relative slash paths.
//
// The tree is index.WalkTree's, the one `check`'s misplaced walk reads. A
// file is listed when its frontmatter does not parse as a YAML mapping, when
// it is too large to read, or when it is an index.md breaking §8 or a log.md
// breaking §9. A .md file without frontmatter or without a `type` is no
// concept (§3.2) and never listed, so a README.md or a root agent file `khub
// wire` writes is fine. Broken links never count.
func OKFNonconformant(root string, ignore *schema.IgnoreList) ([]string, error) {
	var out []string
	err := index.WalkTree(root, ignore, func(path string) error {
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, ".md") {
			return nil
		}
		text, err := canon.ReadTextIn(root, path)
		var le *errs.Located
		if errors.As(err, &le) && le.Code == "malformed_entity" {
			out = append(out, rel)
			return nil
		}
		if err != nil {
			return err
		}
		if !okfConformant(rel, text) {
			out = append(out, rel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// okfConformant judges one file by its reserved name; any other file needs
// only frontmatter that parses as a mapping, if it has any.
func okfConformant(rel, text string) bool {
	_, body, err := canon.Parse(text, "md")
	if err != nil {
		return false
	}
	if unclosed(text) {
		return false
	}
	_, _, fenced := canon.ParseFrontmatter(text)
	if fenced && !mapping(text) {
		return false
	}
	switch filepath.Base(rel) {
	case "index.md":
		// Only the bundle root's index may carry frontmatter (§8): its bundle
		// metadata, okf_version, title, description, license and extension
		// keys (§8.1).
		if fenced && rel != "index.md" {
			return false
		}
		for _, line := range strings.Split(body, "\n") {
			if strings.TrimSpace(line) != "" && !headingLine.MatchString(line) && !listLine.MatchString(line) {
				return false
			}
		}
		return true
	case "log.md":
		if fenced {
			return false
		}
		for _, line := range strings.Split(body, "\n") {
			if strings.HasPrefix(line, "## ") && !logDate.MatchString(line) {
				return false
			}
		}
		return true
	}
	return true
}

// unclosed reports a file whose first line is exactly `---` with no later
// line exactly `---` (§4): frontmatter that never ends, which the reference
// validator reports as a block that does not parse.
func unclosed(text string) bool {
	lines := strings.Split(canon.NormalizeNewlines(strings.TrimPrefix(text, "\ufeff")), "\n")
	if lines[0] != "---" {
		return false
	}
	return !slices.Contains(lines[1:], "---")
}

// mapping reports whether fenced frontmatter is a YAML mapping (§4, §11.1):
// canon.Parse reads a scalar or a list as no frontmatter at all.
func mapping(text string) bool {
	yamlText, _, _ := canon.ParseFrontmatter(text)
	_, nonMap, err := canon.LoadDocMap(yamlText, canon.Mode11)
	return err == nil && nonMap == nil
}
