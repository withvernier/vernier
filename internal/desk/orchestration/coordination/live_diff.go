package coordination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
	"github.com/danielgtaylor/huma/v2"
	"github.com/jackc/pgx/v5"

	"vernier/internal/coordinator"
	"vernier/internal/desk/dbgen"
	"vernier/internal/desk/deskkit"
	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/security"
)

const (
	liveDiffTimeout       = 8 * time.Second
	liveDiffGitLimit      = 1 << 20
	liveDiffPatchLimit    = 512 << 10
	liveDiffUntrackedSize = 64 << 10
	liveDiffFileLimit     = 256
)

type liveDiffInput struct {
	ID       int64  `path:"id" doc:"Coordinator dispatch identifier"`
	SinceSHA string `query:"since_sha" doc:"diff_sha returned by a previous snapshot"`
}

type liveDiffOutput struct {
	CacheControl string `header:"Cache-Control"`
	Body         liveDiffResponse
}

type liveDiffResponse struct {
	DispatchID int64           `json:"dispatch_id"`
	Files      *[]liveDiffFile `json:"files,omitempty"`
	Patch      *string         `json:"patch,omitempty"`
	DiffSHA    string          `json:"diff_sha"`
	UpdatedAt  time.Time       `json:"updated_at"`
	Running    bool            `json:"running"`
	Truncated  bool            `json:"truncated"`
	Unchanged  bool            `json:"unchanged"`
}

type liveDiffFile struct {
	Path    string `json:"path"`
	Status  string `json:"status"`
	Added   int64  `json:"added"`
	Deleted int64  `json:"deleted"`
	Binary  bool   `json:"binary,omitempty"`
}

func registerCoordinatorLiveDiff(api huma.API, c *Engine) {
	huma.Register(api, huma.Operation{
		OperationID: "get-coordinator-dispatch-live-diff",
		Method:      http.MethodGet,
		Path:        "/api/coordinator/dispatches/{id}/live-diff",
		Summary:     "Read the current sanitized worktree diff for a coordinator dispatch (operator-only)",
		Errors:      []int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusInternalServerError},
	}, func(ctx context.Context, in *liveDiffInput) (*liveDiffOutput, error) {
		res, err := c.readDispatchLiveDiff(ctx, in.ID, in.SinceSHA)
		if err != nil {
			return nil, mapDispatchErr(err)
		}
		return &liveDiffOutput{CacheControl: "no-store", Body: res}, nil
	})
}

func (c *Engine) readDispatchLiveDiff(ctx context.Context, id int64, since string) (liveDiffResponse, error) {
	if since != "" && !validLiveDiffSHA(since) {
		return liveDiffResponse{}, deskkit.Problem("since_sha must be a SHA-256 digest")
	}
	ctx, cancel := context.WithTimeout(ctx, liveDiffTimeout)
	defer cancel()
	q := dbgen.New(c.app.DB)
	row, err := q.CoordinatorGetDispatchByID(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return liveDiffResponse{}, errDispatchNotFound
	}
	if err != nil {
		return liveDiffResponse{}, err
	}
	unavailable := deskkit.NotFound("The dispatch worktree is unavailable")
	if row.WorkRunID <= 0 || !filepath.IsAbs(row.WorktreePath) || row.Branch == "" {
		return liveDiffResponse{}, unavailable
	}
	run, err := q.CoordinatorJournalGetWorkRunExitMeta(ctx, row.WorkRunID)
	if errors.Is(err, pgx.ErrNoRows) {
		return liveDiffResponse{}, unavailable
	}
	if err != nil {
		return liveDiffResponse{}, err
	}
	if run.WorktreePath != row.WorktreePath || !gitcmd.SHAPattern.MatchString(run.BaseSha) {
		return liveDiffResponse{}, unavailable
	}
	key := strings.TrimSpace(row.Repo)
	if key == "" {
		key = c.app.Project
	}
	repo, ok := c.app.Repos[key]
	if key == c.app.Project && c.app.BranchResolver != nil {
		if active, found := c.app.ActiveRepo(); found {
			repo, ok = active, true
		}
	}
	if !ok {
		return liveDiffResponse{}, unavailable
	}
	if _, err := repo.WorktreeHead(ctx, row.WorktreePath, row.Branch); err != nil {
		return liveDiffResponse{}, unavailable
	}
	local := gitcmd.Repo{Path: row.WorktreePath}
	top, cut, err := readLiveGit(ctx, local, "rev-parse", "--show-toplevel")
	if err != nil || cut || strings.TrimSuffix(top, "\n") != row.WorktreePath {
		return liveDiffResponse{}, unavailable
	}
	res, err := collectLiveDiff(ctx, local, run.BaseSha)
	if err != nil {
		return liveDiffResponse{}, err
	}
	running := row.EndedAt == nil && (row.Status == coordinator.DispatchRunning || row.Status == coordinator.DispatchStalled)
	res.complete(id, running, since)
	return res, nil
}

func validLiveDiffSHA(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (res *liveDiffResponse) complete(id int64, running bool, since string) {
	res.DispatchID = id
	res.Running = running
	res.UpdatedAt = time.Now().UTC()
	if strings.EqualFold(res.DiffSHA, since) {
		res.Unchanged, res.Files, res.Patch = true, nil, nil
	}
}

func collectLiveDiff(ctx context.Context, repo gitcmd.Repo, baseSHA string) (liveDiffResponse, error) {
	config, cut, err := readLiveGit(ctx, repo, "config", "--name-only", "--null", "--list")
	if err != nil || cut {
		return liveDiffResponse{}, errors.New("could not read live diff Git configuration")
	}
	// Both status and diff can invoke clean/process filters while inspecting the worktree.
	var isolated []string
	for key := range strings.SplitSeq(config, "\x00") {
		if !strings.HasPrefix(key, "filter.") {
			continue
		}
		switch {
		case strings.HasSuffix(key, ".clean"), strings.HasSuffix(key, ".process"):
			isolated = append(isolated, "-c", key+"=")
		case strings.HasSuffix(key, ".required"):
			isolated = append(isolated, "-c", key+"=false")
		}
	}
	status, statusCut, err := readLiveGit(ctx, repo, append(isolated[:len(isolated):len(isolated)],
		"status", "--porcelain=v2", "-z", "--no-renames", "--untracked-files=all", "--ignore-submodules=dirty")...)
	if err != nil {
		return liveDiffResponse{}, err
	}
	raw, diffCut, err := readLiveGit(ctx, repo, append(isolated,
		"diff", "--patch", "--no-ext-diff", "--no-textconv", "--no-color", "--no-renames",
		"--no-relative", "--src-prefix=a/", "--dst-prefix=b/", "--unified=3",
		"--output-indicator-new=+", "--output-indicator-old=-", "--output-indicator-context= ",
		"--ignore-submodules=dirty", "--submodule=short", "-O/dev/null", baseSHA, "--")...)
	if err != nil {
		return liveDiffResponse{}, err
	}
	if diffCut {
		// Keep complete file patches so truncation cannot expose a partial secret.
		i := strings.LastIndex(raw, "\ndiff --git ")
		raw = raw[:i+1]
	}
	files, _, err := gitdiff.Parse(strings.NewReader(raw))
	if err != nil {
		return liveDiffResponse{}, errors.New("could not parse the live Git patch")
	}
	if statusCut {
		status = status[:strings.LastIndexByte(status, 0)+1]
	}
	snapshot := liveDiffSnapshot{files: []liveDiffFile{}, truncated: statusCut || diffCut}
	if err := snapshot.addFiles(ctx, repo.Path, files, status); err != nil {
		return liveDiffResponse{}, err
	}
	return snapshot.response()
}

type liveDiffSnapshot struct {
	files     []liveDiffFile
	patch     strings.Builder
	truncated bool
}

func (s *liveDiffSnapshot) addFiles(ctx context.Context, dir string, tracked []*gitdiff.File, status string) error {
	seen := make(map[string]bool, len(tracked))
	for i, file := range tracked {
		if i >= liveDiffFileLimit {
			s.truncated = true
			return nil
		}
		if !file.IsDelete {
			seen[liveDiffPath(file)] = true
		}
		if err := s.appendFile(ctx, file, ""); err != nil {
			return err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return deskkit.NotFound("The dispatch worktree is unavailable")
	}
	defer root.Close()
	for record := range strings.SplitSeq(status, "\x00") {
		path, untracked := strings.CutPrefix(record, "? ")
		if !untracked || seen[path] {
			continue
		}
		if len(s.files) >= liveDiffFileLimit {
			s.truncated = true
			break
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		file, cut := readLiveUntracked(root, path)
		s.truncated = s.truncated || cut
		if file != nil {
			if err := s.appendFile(ctx, file, "untracked"); err != nil {
				return err
			}
		}
	}
	return nil
}

func liveDiffPath(file *gitdiff.File) string {
	if file.IsDelete {
		return file.OldName
	}
	return file.NewName
}

func (s *liveDiffSnapshot) appendFile(ctx context.Context, file *gitdiff.File, status string) error {
	if status == "" {
		switch {
		case file.IsNew:
			status = "added"
		case file.IsDelete:
			status = "deleted"
		default:
			status = "modified"
		}
	}
	if err := redactLiveDiffFile(ctx, file); err != nil {
		return err
	}
	entry := liveDiffFile{Path: liveDiffPath(file), Status: status, Binary: file.IsBinary}
	for _, hunk := range file.TextFragments {
		entry.Added += hunk.LinesAdded
		entry.Deleted += hunk.LinesDeleted
	}
	s.files = append(s.files, entry)
	if patch := file.String(); len(patch) <= liveDiffPatchLimit-s.patch.Len() {
		s.patch.WriteString(patch)
	} else {
		s.truncated = true
	}
	return nil
}

func (s *liveDiffSnapshot) response() (liveDiffResponse, error) {
	patch := s.patch.String()
	res := liveDiffResponse{Files: &s.files, Patch: &patch, Truncated: s.truncated}
	payload, err := json.Marshal(res)
	if err != nil {
		return liveDiffResponse{}, err
	}
	sum := sha256.Sum256(payload)
	res.DiffSHA = hex.EncodeToString(sum[:])
	return res, nil
}

func readLiveUntracked(root *os.Root, path string) (*gitdiff.File, bool) {
	info, err := root.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, true
	}
	// Refuse hard-linked files and bound reads even if the agent grows or swaps the file.
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 || info.Size() > liveDiffUntrackedSize {
		return nil, true
	}
	f, err := root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, true
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) {
		return nil, true
	}
	raw, err := io.ReadAll(io.LimitReader(f, liveDiffUntrackedSize+1))
	if err != nil || len(raw) > liveDiffUntrackedSize || !utf8.Valid(raw) || bytes.ContainsRune(raw, 0) {
		return nil, true
	}
	file := &gitdiff.File{NewName: path, NewMode: 0o100644, IsNew: true}
	if info.Mode()&0o100 != 0 {
		file.NewMode = 0o100755
	}
	if len(raw) == 0 {
		return file, false
	}
	hunk := &gitdiff.TextFragment{NewPosition: 1}
	for line := range strings.SplitAfterSeq(string(raw), "\n") {
		if line != "" {
			hunk.Lines = append(hunk.Lines, gitdiff.Line{Op: gitdiff.OpAdd, Line: line})
		}
	}
	hunk.NewLines = int64(len(hunk.Lines))
	hunk.LinesAdded = hunk.NewLines
	file.TextFragments = []*gitdiff.TextFragment{hunk}
	return file, false
}

func redactLiveDiffFile(ctx context.Context, file *gitdiff.File) error {
	for _, field := range []*string{&file.OldName, &file.NewName} {
		clean, _, err := security.Redact(ctx, *field)
		if err != nil {
			return err
		}
		*field = clean
	}
	for _, hunk := range file.TextFragments {
		comment, _, err := security.Redact(ctx, hunk.Comment)
		if err != nil {
			return err
		}
		hunk.Comment = comment
		oldSide, err := redactLiveDiffSide(ctx, hunk.Lines, gitdiff.OpAdd)
		if err != nil {
			return err
		}
		newSide, err := redactLiveDiffSide(ctx, hunk.Lines, gitdiff.OpDelete)
		if err != nil {
			return err
		}
		for i, clean := range oldSide {
			if fromNew, found := newSide[i]; found && fromNew != clean {
				newSide[i] = maskLiveDiffLine(hunk.Lines[i].Line)
			}
			hunk.Lines[i].Line = clean
		}
		for i, clean := range newSide {
			hunk.Lines[i].Line = clean
		}
	}
	return nil
}

func redactLiveDiffSide(ctx context.Context, lines []gitdiff.Line, omit gitdiff.LineOp) (map[int]string, error) {
	// Strip diff markers by reconstructing each side of the hunk before secret detection.
	var text strings.Builder
	var indices []int
	for i, line := range lines {
		if line.Op != omit {
			text.WriteString(line.Line)
			indices = append(indices, i)
		}
	}
	clean, findings, err := security.Redact(ctx, text.String())
	if err != nil || len(findings) == 0 {
		return nil, err
	}
	masked := make(map[int]string)
	cleanLines := strings.SplitAfter(clean, "\n")
	if strings.HasSuffix(clean, "\n") {
		cleanLines = cleanLines[:len(cleanLines)-1]
	}
	sameLineCount := len(indices) == len(cleanLines) && strings.HasSuffix(clean, "\n") == strings.HasSuffix(text.String(), "\n")
	for i, lineIndex := range indices {
		original := lines[lineIndex].Line
		if !sameLineCount {
			// A multiline match may collapse lines. Keep patch coordinates and omit the affected side.
			masked[lineIndex] = maskLiveDiffLine(original)
		} else if cleanLines[i] != original {
			masked[lineIndex] = cleanLines[i]
		}
	}
	return masked, nil
}

func maskLiveDiffLine(original string) string {
	if strings.HasSuffix(original, "\n") {
		return "[REDACTED]\n"
	}
	return "[REDACTED]"
}

var errLiveDiffGitLimit = errors.New("live Git output exceeded its limit")

type liveDiffGitBuffer struct {
	buf bytes.Buffer
	cut bool
}

func (b *liveDiffGitBuffer) Write(p []byte) (int, error) {
	remaining := liveDiffGitLimit - b.buf.Len()
	if len(p) > remaining {
		b.cut = true
		n, _ := b.buf.Write(p[:remaining])
		return n, errLiveDiffGitLimit
	}
	return b.buf.Write(p)
}

func readLiveGit(ctx context.Context, repo gitcmd.Repo, args ...string) (string, bool, error) {
	cmd := repo.IsolatedCommand(ctx, args...)
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=")
	cmd.WaitDelay = 250 * time.Millisecond
	var out liveDiffGitBuffer
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	if out.cut {
		return out.buf.String(), true, nil
	}
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", false, fmt.Errorf("live diff Git command failed with exit code %d", exit.ExitCode())
		}
		return "", false, errors.New("could not run Git for live diff")
	}
	return out.buf.String(), false, nil
}
