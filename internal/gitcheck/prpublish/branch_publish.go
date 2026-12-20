package prpublish

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"
	"vernier/internal/gitcheck/gitcmd"
)

// PRPreviewTask describes one Vernier task included in a branch-level PR.
type PRPreviewTask struct {
	TaskKey      string `json:"task_key"`
	Title        string `json:"title,omitempty"`
	SourceBranch string `json:"source_branch,omitempty"`
	ReviewedSHA  string `json:"reviewed_sha,omitempty"`
}

// SanitizeBranchPRText removes internal noise and assistant trailers while
// preserving explicit task keys (VRN-N) needed for branch-level PR summaries.
func SanitizeBranchPRText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if prNoiseLineRe.MatchString(line) {
			continue
		}
		clean := prLeadingCTXRe.ReplaceAllString(line, "")
		for strings.Contains(clean, "  ") {
			clean = strings.ReplaceAll(clean, "  ", " ")
		}
		kept = append(kept, strings.TrimRight(clean, " \t"))
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// BuildMultiTaskPRMetadata constructs a crisp title and structured markdown
// description for a branch-level PR containing one or more tasks.
func BuildMultiTaskPRMetadata(
	source, target string,
	tasks []PRPreviewTask,
	commits []PRPreviewCommit,
	checks []PRPreviewCheck,
) (title, description string) {
	title = buildMultiTaskPRTitle(source, tasks, commits)
	description = buildMultiTaskPRDescription(source, target, tasks, commits, checks)
	return title, description
}

func buildMultiTaskPRTitle(source string, tasks []PRPreviewTask, commits []PRPreviewCommit) string {
	jiraSources := make([]string, 0, 1+len(tasks)+len(commits))
	jiraSources = append(jiraSources, source)
	for _, t := range tasks {
		jiraSources = append(jiraSources, t.Title)
	}
	for _, c := range commits {
		jiraSources = append(jiraSources, c.Subject)
	}
	jiraKey := ExtractJiraKey(jiraSources...)

	if len(tasks) == 0 {
		return buildCleanPRTitle(source, commits)
	}
	if len(tasks) == 1 {
		subject := SanitizePRText(tasks[0].Title)
		if subject == "" {
			return buildCleanPRTitle(source, commits)
		}
		if jiraKey != "" && !strings.HasPrefix(strings.ToUpper(subject), jiraKey) {
			return jiraKey + ": " + subject
		}
		return subject
	}

	slug := prBranchVRNSlugRe.ReplaceAllString(prBranchLeadRe.ReplaceAllString(strings.TrimSpace(source), ""), "")
	if jiraKey != "" {
		slug = regexp.MustCompile(`(?i)^`+regexp.QuoteMeta(jiraKey)+`[-_\s:]*`).ReplaceAllString(slug, "")
	}
	label := SanitizePRText(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(slug))
	if label == "" {
		label = strings.TrimSpace(source)
	}
	if label == "" {
		label = "Branch changes"
	}
	summary := fmt.Sprintf("%s (%d tasks)", label, len(tasks))
	if jiraKey != "" && !strings.HasPrefix(strings.ToUpper(summary), jiraKey) {
		return jiraKey + ": " + summary
	}
	return summary
}

func buildMultiTaskPRDescription(
	source, target string,
	tasks []PRPreviewTask,
	commits []PRPreviewCommit,
	checks []PRPreviewCheck,
) string {
	var b bytes.Buffer
	fmt.Fprintf(&b, "## Summary\nBranch `%s` -> `%s` (%s, %s).\n",
		strings.TrimSpace(source),
		strings.TrimSpace(target),
		pluralizePRCount(len(tasks), "task", "tasks"),
		pluralizePRCount(len(commits), "commit", "commits"),
	)

	if len(tasks) > 0 {
		b.WriteString("\n## Tasks\n")
		for _, t := range tasks {
			key := strings.ToUpper(strings.TrimSpace(t.TaskKey))
			if key == "" {
				continue
			}
			cleanTitle := SanitizeBranchPRText(t.Title)
			sha := strings.TrimSpace(t.ReviewedSHA)
			if len(sha) > 7 {
				sha = sha[:7]
			}
			switch {
			case cleanTitle != "" && sha != "":
				fmt.Fprintf(&b, "- `%s` — %s (`%s`)\n", key, cleanTitle, sha)
			case cleanTitle != "":
				fmt.Fprintf(&b, "- `%s` — %s\n", key, cleanTitle)
			case sha != "":
				fmt.Fprintf(&b, "- `%s` (`%s`)\n", key, sha)
			default:
				fmt.Fprintf(&b, "- `%s`\n", key)
			}
		}
	}

	if len(commits) > 0 {
		b.WriteString("\n## Commits\n")
		for _, c := range commits {
			shortSHA := c.SHA[:min(len(c.SHA), 7)]
			subj := SanitizeBranchPRText(c.Subject)
			if subj == "" {
				subj = "Update changes"
			}
			fmt.Fprintf(&b, "- `%s` %s\n", shortSHA, subj)
		}
	}

	cleanChecks := make([]PRPreviewCheck, 0, len(checks))
	for _, chk := range checks {
		if name := SanitizeBranchPRText(chk.Name); name != "" {
			cleanChecks = append(cleanChecks, PRPreviewCheck{Name: name, Passed: chk.Passed})
		}
	}
	if len(cleanChecks) > 0 {
		b.WriteString("\n## Verification\n")
		for _, chk := range cleanChecks {
			mark := " "
			if chk.Passed {
				mark = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s\n", mark, chk.Name)
		}
	}
	return SanitizeBranchPRText(b.String())
}

func pluralizePRCount(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func resolveRemoteTargetSHA(r gitcmd.Repo, ctx context.Context, remote, rawTarget string) (string, error) {
	target := strings.TrimSpace(rawTarget)
	target = strings.TrimPrefix(target, "refs/remotes/"+remote+"/")
	target = strings.TrimPrefix(target, "refs/heads/")
	if err := r.ValidateLocalBranch(ctx, target); err != nil {
		return "", err
	}
	candidates := []string{"refs/remotes/" + remote + "/" + target}
	if stripped, ok := strings.CutPrefix(target, remote+"/"); ok && stripped != "" {
		if r.ValidateLocalBranch(ctx, stripped) == nil {
			candidates = append(candidates, "refs/remotes/"+remote+"/"+stripped)
		}
	}
	var lastErr error
	for _, ref := range candidates {
		sha, err := r.Run(ctx, "rev-parse", "--verify", ref+"^{commit}")
		if err == nil && gitcmd.SHAPattern.MatchString(sha) {
			return sha, nil
		}
		lastErr = err
	}
	return "", gitcmd.OpError{Operation: "remote target branch ref not found", Cause: lastErr}
}

func checkBranchSquashMerged(r gitcmd.Repo, ctx context.Context, sourceSHA, remoteTargetSHA string) bool {
	base, err := r.MergeBase(ctx, remoteTargetSHA, sourceSHA)
	if err != nil || base == "" || base == sourceSHA {
		return false
	}
	baseTree, baseErr := r.Run(ctx, "rev-parse", "--verify", base+"^{tree}")
	srcTree, srcErr := r.Run(ctx, "rev-parse", "--verify", sourceSHA+"^{tree}")
	dstTree, dstErr := r.Run(ctx, "rev-parse", "--verify", remoteTargetSHA+"^{tree}")
	if baseErr == nil && srcErr == nil && dstErr == nil && srcTree != "" && srcTree != baseTree && srcTree == dstTree {
		return true
	}
	patchIDCmd := []string{"patch-id", "--stable"}
	squashOut, err := r.Pipe(ctx, []string{"diff", "--binary", "--no-ext-diff", "--no-color", "--no-renames", base, sourceSHA, "--"}, patchIDCmd)
	fields := strings.Fields(squashOut)
	if err != nil || len(fields) == 0 || !gitcmd.SHAPattern.MatchString(fields[0]) {
		return false
	}
	wantPatchID := fields[0]

	if logOut, err := r.Pipe(ctx, []string{"log", "-p", "--first-parent", "--binary", "--no-ext-diff", "--no-color", "--no-renames", "--max-count=100", base + ".." + remoteTargetSHA, "--"}, patchIDCmd); err == nil && logOut != "" {
		for line := range strings.SplitSeq(logOut, "\n") {
			if parts := strings.Fields(line); len(parts) >= 2 && parts[0] == wantPatchID {
				return true
			}
		}
	}
	if fullOut, err := r.Pipe(ctx, []string{"diff", "--binary", "--no-ext-diff", "--no-color", "--no-renames", base, remoteTargetSHA, "--"}, patchIDCmd); err == nil {
		if parts := strings.Fields(fullOut); len(parts) > 0 && parts[0] == wantPatchID {
			return true
		}
	}
	return false
}
