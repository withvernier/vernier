package gitcheck

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	// RefStatusVerified means the target commit and/or path was confirmed in Git.
	RefStatusVerified = "verified"
	// RefStatusUnverified means the candidate path could not be confirmed in the target branch commit.
	RefStatusUnverified = "unverified"
	// RefStatusUnavailable means the target branch commit could not be resolved.
	RefStatusUnavailable = "unavailable"
)

var (
	adrIDPattern   = regexp.MustCompile(`(?i)\bADR-([0-9]{4})\b`)
	adrFilePattern = regexp.MustCompile(`^ADR-([0-9]{4})(?:[-.].*)?\.md$`)
)

// RefCandidate describes a search match to check against the target branch commit.
type RefCandidate struct {
	URI   string
	Title string
}

// ResolvedRef records read-only Git verification for one file or ADR reference.
type ResolvedRef struct {
	URI      string `json:"uri,omitempty"`
	Path     string `json:"path,omitempty"`
	ADR      string `json:"adr,omitempty"`
	Branch   string `json:"branch"`
	SHA      string `json:"sha,omitempty"`
	Status   string `json:"status"`
	Verified bool   `json:"verified"`
	Reason   string `json:"reason,omitempty"`
}

// RefSnapshot summarizes read-only Git reference resolution at one pinned branch commit.
type RefSnapshot struct {
	Branch string        `json:"branch"`
	SHA    string        `json:"sha,omitempty"`
	Status string        `json:"status"`
	Reason string        `json:"reason,omitempty"`
	Refs   []ResolvedRef `json:"refs"`
}

// ResolveRefs verifies candidate file and ADR references against the target branch head in read-only mode.
func (r Repository) ResolveRefs(ctx context.Context, scope string, candidates []RefCandidate) RefSnapshot {
	sha, err := r.Head(ctx, r.Branch)
	if err != nil {
		return RefSnapshot{
			Branch: r.Branch,
			Status: RefStatusUnavailable,
			Reason: err.Error(),
			Refs:   []ResolvedRef{},
		}
	}
	snap := RefSnapshot{
		Branch: r.Branch,
		SHA:    sha,
		Status: RefStatusVerified,
		Refs:   make([]ResolvedRef, 0, len(candidates)),
	}
	if len(candidates) == 0 {
		return snap
	}

	items := make([]parsedRef, len(candidates))
	paths := make(map[string]bool)
	needADR := false
	for i, candidate := range candidates {
		item := parseRef(candidate, scope)
		items[i] = item
		if item.path != "" {
			paths[item.path] = true
		}
		if item.adr != "" {
			needADR = true
			paths["docs/adr"] = true
		}
	}
	blobs, err := r.listBlobs(ctx, sha, paths)
	if err != nil {
		snap.Status = RefStatusUnavailable
		snap.Reason = "не удалось проверить файлы в целевой ветке Git"
		return snap
	}

	var byADR map[string][]string
	if needADR {
		byADR = indexADRFiles(blobs)
	}
	for _, item := range items {
		snap.Refs = append(snap.Refs, item.resolve(r.Branch, sha, blobs, byADR))
	}
	return snap
}

type parsedRef struct {
	uri, path, adr, reason string
}

func parseRef(candidate RefCandidate, scope string) parsedRef {
	rel, explicit, reason := extractCandidatePath(candidate.URI, scope)
	item := parsedRef{uri: candidate.URI, path: rel, reason: reason}
	switch {
	case rel != "" && isADRLocatorWithoutFile(rel):
		item.adr = extractADRID(rel)
	case rel == "" && !explicit:
		item.adr = extractADRID(candidate.URI)
		if item.adr == "" {
			item.adr = extractADRID(candidate.Title)
		}
	}
	return item
}

func indexADRFiles(blobs map[string]bool) map[string][]string {
	index := make(map[string][]string)
	for file := range blobs {
		if id := ADRFromRepoPath(file); id != "" {
			index[id] = append(index[id], file)
		}
	}
	return index
}

func (item parsedRef) resolve(branch, sha string, blobs map[string]bool, byADR map[string][]string) ResolvedRef {
	ref := ResolvedRef{URI: item.uri, Branch: branch, SHA: sha, Status: RefStatusUnverified}
	matches := byADR[item.adr]
	switch {
	case item.path != "" && blobs[item.path]:
		ref.Path = item.path
		ref.ADR = ADRFromRepoPath(item.path)
		ref.Status, ref.Verified = RefStatusVerified, true
	case item.adr != "" && len(matches) == 1:
		ref.Path = matches[0]
		ref.ADR = item.adr
		ref.Status, ref.Verified = RefStatusVerified, true
	case item.path != "":
		ref.Path = item.path
		ref.Reason = "файл не найден в целевой ветке Git"
	case len(matches) > 1:
		ref.Reason = "в целевой ветке Git найдено несколько файлов для " + item.adr
	case item.adr != "":
		ref.Reason = "ADR не найден в целевой ветке Git"
	case item.reason != "":
		ref.Reason = item.reason
	default:
		ref.Reason = "путь не относится к файлу репозитория Git"
	}
	return ref
}

func (r Repository) listBlobs(ctx context.Context, sha string, targets map[string]bool) (map[string]bool, error) {
	blobs := map[string]bool{}
	if len(targets) == 0 {
		return blobs, nil
	}
	paths := make([]string, 0, len(targets))
	for p := range targets {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	args := append([]string{"--literal-pathspecs", "ls-tree", "-rz", "--full-tree", sha, "--"}, paths...)
	out, err := r.git(ctx, args...)
	if err != nil {
		return nil, err
	}
	for line := range strings.SplitSeq(out, "\x00") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !shaPattern.MatchString(fields[2]) {
			continue
		}
		blobs[name] = true
	}
	return blobs, nil
}

func extractCandidatePath(uri, scope string) (rel string, explicit bool, reason string) {
	uri = strings.TrimSpace(uri)
	if uri == "" {
		return "", false, "пустая ссылка результата поиска"
	}
	if scope != "" && !strings.HasSuffix(scope, "/") {
		scope += "/"
	}
	var raw string
	switch {
	case scope != "" && strings.HasPrefix(uri, scope):
		raw = strings.TrimPrefix(uri, scope)
		explicit = true
	default:
		if rest, isGit, ok := cutResourcePrefix(uri); ok {
			_, after, cutOK := strings.Cut(rest, "/")
			if !cutOK {
				if isGit {
					return "", true, "URI не указывает файл внутри репозитория"
				}
				return "", true, "URI не указывает файл внутри области"
			}
			raw = after
			explicit = true
		} else if strings.Contains(uri, "://") {
			return "", true, "URI вне области ресурсов репозитория"
		} else {
			raw = strings.TrimPrefix(uri, "./")
			explicit = true
		}
	}
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" {
		return "", true, "URI не содержит путь к файлу"
	}
	if !validPath(raw) {
		return "", true, "недопустимый путь файла в ссылке"
	}
	return raw, explicit, ""
}

func cutResourcePrefix(uri string) (rest string, isGit, ok bool) {
	for _, prefix := range []string{"vernier://resources/", "viking://resources/"} {
		if after, matched := strings.CutPrefix(uri, prefix); matched {
			if gitRest, gitOK := strings.CutPrefix(after, "git/"); gitOK {
				return gitRest, true, true
			}
			return after, false, true
		}
	}
	return "", false, false
}

// ADRFromRepoPath identifies a decision by its canonical repository path.
func ADRFromRepoPath(repoPath string) string {
	if !strings.HasPrefix(repoPath, "docs/adr/") {
		return ""
	}
	base := path.Base(repoPath)
	if path.Dir(repoPath) != "docs/adr" {
		return ""
	}
	m := adrFilePattern.FindStringSubmatch(base)
	if len(m) != 2 {
		return ""
	}
	return "ADR-" + m[1]
}

func extractADRID(s string) string {
	m := adrIDPattern.FindStringSubmatch(s)
	if len(m) != 2 {
		return ""
	}
	return "ADR-" + m[1]
}

func isADRLocatorWithoutFile(rel string) bool {
	if strings.HasSuffix(strings.ToLower(rel), ".md") {
		return false
	}
	base := path.Base(rel)
	return adrIDPattern.MatchString(base) && (path.Dir(rel) == "docs/adr" || path.Dir(rel) == "adr" || path.Dir(rel) == ".")
}
