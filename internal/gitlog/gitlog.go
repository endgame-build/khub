// Package gitlog ports src/khub/core/gitlog.py — the git-derived reads behind
// `khub stale`, plus the two commit-date helpers `backfill` shares (FS-005).
// Every git call is read-only: a date is derived from history, never written
// back (INT-008).
//
// gitlog.go carries the git half (gitlog.py:38-87); stale.go carries the
// `stale` report itself.
package gitlog

import (
	"fmt"
	"strings"
	"time"
)

// HasGitHistory is gitlog.has_git_history: whether root is a git repo with at
// least one commit. An unborn HEAD reads the same as a non-repo — neither has
// history to derive a date from.
func HasGitHistory(root string) (bool, error) { return hasHistory(Head(root)) }

func hasHistory(h History) (bool, error) {
	_, code, err := run(h.Dir, "rev-parse", "--verify", h.Rev)
	if err != nil {
		return false, err
	}
	return code == 0, nil
}

// History names where commit dates come from: the directory git runs in and
// the commit whose history it reads. Paths are relative to Dir. Head is the
// live workspace; a Snapshot's History reads up to the commit `--at` named.
type History struct{ Dir, Rev string }

// Head is the history of root's checkout: its HEAD.
func Head(root string) History { return History{Dir: root, Rev: "HEAD"} }

// Repo is what git says about a workspace, for `khub doctor`.
type Repo int

// The answers Probe gives, from worst to best.
const (
	RepoGitBroken  Repo = iota // git starts but `git --version` does not succeed
	RepoNone                   // root is not inside a git repository
	RepoNoCommits              // a repository with an unborn HEAD
	RepoHasHistory             // a repository with at least one commit
)

// Probe tells apart the states HasGitHistory folds together: a git that
// runs but fails everything, a directory outside any repository, and a
// repository with no commit yet. err is non-nil only when git cannot be
// started at all, as for run.
func Probe(root string) (Repo, error) {
	if _, code, err := run(root, "--version"); err != nil {
		return RepoGitBroken, err
	} else if code != 0 {
		return RepoGitBroken, nil
	}
	if _, code, err := run(root, "rev-parse", "--git-dir"); err != nil {
		return RepoGitBroken, err
	} else if code != 0 {
		return RepoNone, nil
	}
	ok, err := HasGitHistory(root)
	switch {
	case err != nil:
		return RepoGitBroken, err
	case ok:
		return RepoHasHistory, nil
	}
	return RepoNoCommits, nil
}

// LastCommitDate is gitlog.last_commit_date: the committer date of the last
// commit touching relpath; ok=false when the path is untracked (Python's
// None). Committer date, not author date, so one commit reads the same here
// and anywhere else khub renders history.
func LastCommitDate(root, relpath string) (d time.Time, ok bool, err error) {
	d, _, err = lastCommitDate(Head(root), relpath)
	return d, !d.IsZero(), err
}

// lastCommitDate is LastCommitDate with a zero date for none, and whether git
// read the history it asked for.
func lastCommitDate(h History, relpath string) (d time.Time, read bool, err error) {
	stdout, code, err := run(h.Dir, "log", "-1", "--format=%cd", "--date=short", h.Rev, "--", relpath)
	if err != nil {
		return time.Time{}, false, err
	}
	out := strings.TrimSpace(stdout)
	if code != 0 || out == "" {
		return time.Time{}, code == 0, nil
	}
	d, err = parseShortDate(out)
	return d, true, err
}

// FirstCommitDate is gitlog.first_commit_date: the committer date of the FIRST
// commit touching relpath, which `backfill` derives `created` from. git log
// lists newest-first, so the oldest commit is the last line.
//
// ponytail (carried from the Python): lines[-1] is the oldest commit on a
// linear history. A merge with non-monotonic committer dates could reorder the
// tail; lift to `git log --diff-filter=A` if a merge-heavy history mis-dates
// `created`.
func FirstCommitDate(root, relpath string) (d time.Time, ok bool, err error) {
	d, _, err = firstCommitDate(Head(root), relpath)
	return d, !d.IsZero(), err
}

func firstCommitDate(h History, relpath string) (d time.Time, read bool, err error) {
	stdout, code, err := run(h.Dir, "log", "--format=%cd", "--date=short", h.Rev, "--", relpath)
	if err != nil {
		return time.Time{}, false, err
	}
	lines := splitLines(strings.TrimSpace(stdout))
	if code != 0 || len(lines) == 0 {
		return time.Time{}, code == 0, nil
	}
	d, err = parseShortDate(lines[len(lines)-1])
	return d, true, err
}

// splitLines is str.splitlines() over already-stripped git output: the argv
// pins --date=short, so the only line boundary that can occur is \n (\r\n is
// tolerated for a core.autocrlf checkout of a hook-rewritten stream).
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "\n")
	for i, p := range parts {
		parts[i] = strings.TrimSuffix(p, "\r")
	}
	return parts
}

// parseShortDate is date.fromisoformat over `--date=short` output. The format
// is pinned by the argv, so only YYYY-MM-DD can arrive; anything else is the
// ValueError Python would raise, surfaced as an error instead of a panic.
func parseShortDate(s string) (time.Time, error) {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid isoformat string: %q", s)
	}
	return d, nil
}

// DateRequest selects only missing dates; dated entities need no history work.
type DateRequest struct {
	Path        string
	First, Last bool
}

// Dates holds available committer dates. Zero values mean no matching commit.
type Dates struct {
	First, Last time.Time

	// Unread marks a path whose history git failed to read, as in a partial
	// clone, where khub fetches nothing. A zero date is then not an answer.
	Unread bool
}

// CommitDates batches multiple paths on linear history. Merge history retains
// the per-path helpers' history simplification and ordering semantics.
func CommitDates(root string, requests []DateRequest) (map[string]Dates, error) {
	return commitDates(Head(root), requests)
}

func commitDates(h History, requests []DateRequest) (map[string]Dates, error) {
	out := map[string]Dates{}
	if len(requests) == 0 {
		return out, nil
	}
	// A path may supply separate first/last requests; count distinct eligible
	// paths when choosing the batch or single-file route.
	positions := map[string]int{}
	unique := make([]DateRequest, 0, len(requests))
	for _, request := range requests {
		if !request.First && !request.Last {
			continue
		}
		if i, ok := positions[request.Path]; ok {
			unique[i].First = unique[i].First || request.First
			unique[i].Last = unique[i].Last || request.Last
		} else {
			positions[request.Path] = len(unique)
			unique = append(unique, request)
		}
	}
	requests = unique
	if len(requests) > 1 {
		merges, code, err := run(h.Dir, "rev-list", "--min-parents=2", "-1", h.Rev)
		if err != nil {
			return nil, err
		}
		if code == 0 && strings.TrimSpace(merges) == "" {
			// NUL framing preserves tabs/newlines and avoids core.quotePath.
			// --relative keeps paths relative to nested workspace roots.
			log, code, err := run(h.Dir, "log", "--no-renames", "--name-only", "-z", "--format=%x00%cd", "--date=short", "--relative", h.Rev, "--", ".")
			if err != nil {
				return nil, err
			}
			if code == 0 {
				wanted := map[string]DateRequest{}
				for _, request := range requests {
					wanted[request.Path] = request
				}
				parts := strings.Split(log, "\x00")
				var date time.Time
				firstPath := false
				for i := 0; i < len(parts); i++ {
					part := parts[i]
					if part == "" {
						if i+1 == len(parts) {
							break
						}
						i++
						date, err = parseShortDate(parts[i])
						if err != nil {
							return nil, err
						}
						firstPath = true
						continue
					}
					if firstPath {
						part = strings.TrimPrefix(part, "\n")
						firstPath = false
					}
					request, ok := wanted[part]
					if !ok {
						continue
					}
					dates := out[part]
					if request.Last && dates.Last.IsZero() {
						dates.Last = date
					}
					if request.First {
						dates.First = date
					}
					out[part] = dates
				}
				return out, nil
			}
		}
	}
	for _, request := range requests {
		var dates Dates
		if request.First {
			d, read, err := firstCommitDate(h, request.Path)
			if err != nil {
				return nil, err
			}
			dates.First, dates.Unread = d, dates.Unread || !read
		}
		if request.Last {
			d, read, err := lastCommitDate(h, request.Path)
			if err != nil {
				return nil, err
			}
			dates.Last, dates.Unread = d, dates.Unread || !read
		}
		out[request.Path] = dates
	}
	return out, nil
}
