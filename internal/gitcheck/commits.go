package gitcheck

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
)

// MainCommit describes one commit on the first-parent history of a branch.
type MainCommit struct {
	SHA         string   `json:"sha"`
	ParentSHA   string   `json:"parent_sha"`
	Author      string   `json:"author"`
	CommittedAt string   `json:"committed_at"`
	Subject     string   `json:"subject"`
	Files       []string `json:"files"`
}

// WalkMainResult holds commits discovered along the first-parent chain.
type WalkMainResult struct {
	Commits        []MainCommit `json:"commits"`
	NonFastForward bool         `json:"non_fast_forward"`
}

const defaultWalkFirstParentMax = 50
const nonFastForwardWalkMax = 10

// WalkFirstParentCommits walks commits along the first-parent lineage between fromSHA and toSHA.
// When fromSHA is empty or equal to toSHA, it returns an empty result so callers can initialize
// their cursor cleanly. When fromSHA is not an ancestor of toSHA (force-push/rewind), it sets
// NonFastForward and walks up to min(maxCount, 10) first-parent commits from toSHA.
func (r Repository) WalkFirstParentCommits(ctx context.Context, fromSHA, toSHA string, maxCount int) (WalkMainResult, error) {
	fromSHA = strings.TrimSpace(fromSHA)
	toSHA = strings.TrimSpace(toSHA)
	if fromSHA == "" || fromSHA == toSHA {
		return WalkMainResult{}, nil
	}
	if err := r.CheckCommit(ctx, toSHA); err != nil {
		return WalkMainResult{}, err
	}
	if maxCount <= 0 {
		maxCount = defaultWalkFirstParentMax
	}

	var res WalkMainResult
	revRange := fromSHA + ".." + toSHA
	limit := maxCount

	isAncestor := false
	if shaPattern.MatchString(fromSHA) {
		if _, err := r.git(ctx, "merge-base", "--is-ancestor", fromSHA, toSHA); err == nil {
			isAncestor = true
		}
	}
	if !isAncestor {
		res.NonFastForward = true
		revRange = toSHA
		if limit > nonFastForwardWalkMax {
			limit = nonFastForwardWalkMax
		}
	}

	raw, err := r.gitRaw(ctx,
		"log",
		"--first-parent",
		"-m",
		"-n", strconv.Itoa(limit),
		"--format=%x1e%H%x1f%P%x1f%an%x1f%cI%x1f%s",
		"--name-only",
		"-z",
		revRange,
	)
	if err != nil {
		return WalkMainResult{}, errors.New("не удалось прочитать историю коммитов Git")
	}

	commits, err := parseFirstParentLog(string(raw))
	if err != nil {
		return WalkMainResult{}, err
	}
	res.Commits = commits
	return res, nil
}

func parseFirstParentLog(raw string) ([]MainCommit, error) {
	if raw == "" {
		return nil, nil
	}
	records := strings.Split(raw, "\x1e")
	commits := make([]MainCommit, 0, len(records))
	for _, rec := range records {
		if rec == "" {
			continue
		}
		header, rest, _ := strings.Cut(rec, "\x00")
		fields := strings.Split(header, "\x1f")
		if len(fields) != 5 {
			return nil, errors.New("не удалось разобрать запись git log")
		}
		parentSHA := ""
		if parents := strings.Fields(fields[1]); len(parents) > 0 {
			parentSHA = parents[0]
		}
		files := parseNullFileList(rest)
		commits = append(commits, MainCommit{
			SHA:         strings.TrimSpace(fields[0]),
			ParentSHA:   parentSHA,
			Author:      fields[2],
			CommittedAt: fields[3],
			Subject:     fields[4],
			Files:       files,
		})
	}
	return commits, nil
}

func parseNullFileList(rest string) []string {
	trimmed := strings.TrimLeft(rest, "\n")
	if trimmed == "" {
		return []string{}
	}
	seen := make(map[string]struct{})
	files := make([]string, 0)
	for name := range strings.SplitSeq(trimmed, "\x00") {
		name = strings.TrimPrefix(name, "\n")
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		files = append(files, name)
	}
	slices.Sort(files)
	return files
}
