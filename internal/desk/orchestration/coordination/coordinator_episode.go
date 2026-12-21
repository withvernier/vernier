package coordination

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"vernier/internal/coordinator"
	"vernier/internal/gitcheck"
	"vernier/internal/gitcheck/gitcmd"
)

const episodeFinalizeGitTimeout = 4 * time.Second

func newDispatchEpisodeRecorder(profile coordinator.RunnerProfile, worktreeDir string) *coordinator.EpisodeRecorder {
	return coordinator.NewEpisodeRecorder(coordinator.EpisodeRecorderOptions{
		Parser:      profile.Parser,
		WorktreeDir: strings.TrimSpace(worktreeDir),
	})
}

// ConfigureEpisodeRepo sets the worktree path and base SHA used during episode finalization.
func (ad *ActiveDispatch) ConfigureEpisodeRepo(worktreePath, baseSHA string) {
	if ad == nil {
		return
	}
	if wt := strings.TrimSpace(worktreePath); wt != "" {
		ad.worktreePath = wt
		if ad.telemetry != nil {
			ad.telemetry.mu.Lock()
			ad.telemetry.worktreePath = wt
			ad.telemetry.mu.Unlock()
		}
	}
	if base := strings.TrimSpace(baseSHA); base != "" {
		ad.baseSHA = base
	}
}

// EpisodeRecorder returns the live streaming EpisodeRecorder attached to the dispatch.
func (ad *ActiveDispatch) EpisodeRecorder() *coordinator.EpisodeRecorder {
	if ad == nil || ad.telemetry == nil {
		return nil
	}
	return ad.telemetry.episode
}

// FinalizedEpisode returns the finalized EpisodeTrace if FinalizeEpisode has completed.
func (ad *ActiveDispatch) FinalizedEpisode() (coordinator.EpisodeTrace, bool) {
	if ad == nil || ad.telemetry == nil {
		return coordinator.EpisodeTrace{}, false
	}
	ad.telemetry.mu.Lock()
	defer ad.telemetry.mu.Unlock()
	if ad.telemetry.finalEpisode == nil {
		return coordinator.EpisodeTrace{}, false
	}
	return *ad.telemetry.finalEpisode, true
}

func (ad *ActiveDispatch) observeEpisodeEvent(ev coordinator.ParsedEvent) {
	if rec := ad.EpisodeRecorder(); rec != nil {
		rec.Observe(ev)
	}
}

func (ad *ActiveDispatch) observeEpisodeRot(dec coordinator.RotDecision) {
	if rec := ad.EpisodeRecorder(); rec != nil {
		rec.ObserveRot(dec)
	}
}

func (ad *ActiveDispatch) finalizeEpisodeBestEffort(ctx context.Context) {
	_, _ = ad.FinalizeEpisode(ctx)
}

// FinalizeEpisode cross-checks the recorded worker stream against the Git worktree
// diff and baseSHA via gitcheck, caches the compact EpisodeTrace on the dispatch, and returns it.
func (ad *ActiveDispatch) FinalizeEpisode(ctx context.Context) (coordinator.EpisodeTrace, bool) {
	rec := ad.EpisodeRecorder()
	if rec == nil {
		return coordinator.EpisodeTrace{}, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	gitCtx, cancel := context.WithTimeout(ctx, episodeFinalizeGitTimeout)
	defer cancel()

	repoDir := ad.episodeGitDir()
	baseSHA := strings.TrimSpace(ad.baseSHA)
	finalDiffFiles := collectEpisodeDiffFiles(gitCtx, repoDir, baseSHA)
	baseExists := makeEpisodeBaseExistsChecker(gitCtx, repoDir, baseSHA)

	trace := rec.Finalize(finalDiffFiles, baseExists)
	ad.telemetry.mu.Lock()
	copyTrace := trace
	ad.telemetry.finalEpisode = &copyTrace
	ad.telemetry.mu.Unlock()
	return trace, true
}

func (ad *ActiveDispatch) episodeGitDir() string {
	if ad == nil {
		return ""
	}
	if wt := strings.TrimSpace(ad.worktreePath); wt != "" {
		return wt
	}
	if ad.telemetry != nil {
		ad.telemetry.mu.Lock()
		wt := strings.TrimSpace(ad.telemetry.worktreePath)
		ad.telemetry.mu.Unlock()
		if wt != "" {
			return wt
		}
	}
	return strings.TrimSpace(ad.repoPath)
}

// MarshalEpisodeTraceJSON serializes a finalized EpisodeTrace within MaxEpisodeTraceBytes.
func MarshalEpisodeTraceJSON(trace coordinator.EpisodeTrace) (json.RawMessage, error) {
	raw, err := trace.MarshalCompactJSON()
	if err != nil {
		return nil, err
	}
	return json.RawMessage(raw), nil
}

func collectEpisodeDiffFiles(ctx context.Context, repoDir, baseSHA string) []string {
	if strings.TrimSpace(repoDir) == "" {
		return nil
	}
	repo := gitcmd.Repo{Path: repoDir, Timeout: episodeFinalizeGitTimeout}
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p != "" && gitcmd.ValidPath(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}

	if gitcmd.SHAPattern.MatchString(baseSHA) {
		// Include committed changes via gitcheck.Repository.DiffStats when clean,
		// and prefer net worktree diff relative to baseSHA so reverted edits stay excluded.
		if raw, err := repo.Raw(ctx, "diff", "--name-only", "-z", "--no-renames", baseSHA, "--"); err == nil {
			for p := range strings.SplitSeq(string(raw), "\x00") {
				add(p)
			}
		} else if headSHA, hErr := repo.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}"); hErr == nil && gitcmd.SHAPattern.MatchString(headSHA) {
			if stats, sErr := (gitcheck.Repository{Path: repoDir}).DiffStats(ctx, baseSHA, headSHA); sErr == nil {
				for _, p := range stats.Paths {
					add(p)
				}
			}
		}
	} else if raw, err := repo.Raw(ctx, "diff", "--name-only", "-z", "--no-renames", "HEAD", "--"); err == nil {
		for p := range strings.SplitSeq(string(raw), "\x00") {
			add(p)
		}
	}

	if raw, err := repo.Raw(ctx, "ls-files", "--others", "--exclude-standard", "-z"); err == nil {
		for p := range strings.SplitSeq(string(raw), "\x00") {
			add(p)
		}
	}
	slices.Sort(out)
	return out
}

func makeEpisodeBaseExistsChecker(ctx context.Context, repoDir, baseSHA string) func(string) bool {
	dir := strings.TrimSpace(repoDir)
	if dir == "" {
		return nil
	}
	repo := gitcmd.Repo{Path: dir, Timeout: episodeFinalizeGitTimeout}
	rev := strings.TrimSpace(baseSHA)
	if !gitcmd.SHAPattern.MatchString(rev) {
		headSHA, err := repo.Run(ctx, "rev-parse", "--verify", "HEAD^{commit}")
		if err != nil || !gitcmd.SHAPattern.MatchString(headSHA) {
			return nil
		}
		rev = headSHA
	}
	cache := make(map[string]bool)
	return func(relPath string) bool {
		p := strings.TrimPrefix(strings.TrimSpace(relPath), "./")
		if p == "" || !gitcmd.ValidPath(p) {
			return false
		}
		if exists, ok := cache[p]; ok {
			return exists
		}
		_, err := repo.Raw(ctx, "cat-file", "-e", rev+":"+p)
		exists := err == nil
		cache[p] = exists
		return exists
	}
}
