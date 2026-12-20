package prpublish

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"vernier/internal/gitcheck/gitcmd"
	"vernier/internal/runtimeconfig"
)

// SanitizePRText strips internal tool prefixes, task markers, and assistant lines.
func SanitizePRText(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if prNoiseLineRe.MatchString(line) {
			continue
		}
		clean := prVRNInlineRe.ReplaceAllString(prVRNPrefixRe.ReplaceAllString(prLeadingCTXRe.ReplaceAllString(line, ""), ""), "")
		for strings.Contains(clean, "  ") {
			clean = strings.ReplaceAll(clean, "  ", " ")
		}
		kept = append(kept, strings.TrimRight(clean, " \t"))
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

// ExtractJiraKey returns the first external Jira issue key (excluding VRN-* and CTX-*).
func ExtractJiraKey(texts ...string) string {
	for _, text := range texts {
		for _, match := range prJiraKeyRe.FindAllStringSubmatch(text, -1) {
			if len(match) >= 2 {
				if key := strings.ToUpper(match[1]); !strings.HasPrefix(key, "VRN-") && !strings.HasPrefix(key, "CTX-") {
					return key
				}
			}
		}
	}
	return ""
}

// BuildPRPreviewData collects branch diff metadata and builds a clean PR title, description, and URL.
func BuildPRPreviewData(ctx context.Context, repo gitcmd.Repo, remoteName, source, target string, checks []PRPreviewCheck) (PRPreviewData, error) {
	remote, err := validateRemoteName(remoteName)
	if err != nil {
		return PRPreviewData{}, err
	}
	source, target = strings.TrimSpace(source), strings.TrimSpace(target)
	if err := repo.ValidateLocalBranch(ctx, source); err != nil {
		return PRPreviewData{}, err
	}
	if err := repo.ValidateLocalBranch(ctx, target); err != nil {
		return PRPreviewData{}, err
	}
	headSHA, err := repo.Head(ctx, source)
	if err != nil {
		return PRPreviewData{}, err
	}
	targetRef, err := resolvePRTargetRef(repo, ctx, remote, target)
	if err != nil {
		return PRPreviewData{}, err
	}
	cfg, err := runtimeconfig.Load()
	if err != nil {
		return PRPreviewData{}, err
	}
	remoteInfo, _ := detectPRRemoteWithProfile(ctx, repo, remote, cfg.Integrations)
	sourceRef := "refs/heads/" + source
	var behind, ahead int
	if out, err := repo.Run(ctx, "rev-list", "--left-right", "--count", targetRef+"..."+sourceRef); err == nil {
		if fields := strings.Fields(out); len(fields) == 2 {
			behind, _ = strconv.Atoi(fields[0])
			ahead, _ = strconv.Atoi(fields[1])
		}
	}
	commits := prPreviewCommits(repo, ctx, targetRef, sourceRef)
	files := prPreviewFiles(repo, ctx, targetRef, sourceRef)
	diffStat, _ := repo.Run(ctx, "diff", "--stat", targetRef+"..."+sourceRef, "--")
	cleanChecks := make([]PRPreviewCheck, 0, len(checks))
	for _, c := range checks {
		if name := SanitizePRText(c.Name); name != "" {
			cleanChecks = append(cleanChecks, PRPreviewCheck{Name: name, Passed: c.Passed})
		}
	}
	title := buildCleanPRTitle(source, commits)
	description := buildCleanPRDescription(commits, strings.TrimSpace(diffStat), files, cleanChecks)
	return PRPreviewData{
		Remote: remoteInfo, Source: source, Target: target, HeadSHA: headSHA,
		Title: title, Description: description,
		CreatePRURL: BuildCreatePRURL(remoteInfo, source, target, title, description),
		Ahead:       ahead, Behind: behind, Commits: commits, Files: files,
		DiffStat: strings.TrimSpace(diffStat), Checks: cleanChecks,
	}, nil
}

func resolvePRTargetRef(r gitcmd.Repo, ctx context.Context, remote, target string) (string, error) {
	for _, ref := range []string{"refs/remotes/" + remote + "/" + target, "refs/heads/" + target} {
		if _, err := r.Run(ctx, "rev-parse", "--verify", ref+"^{commit}"); err == nil {
			return ref, nil
		}
	}
	return "", fmt.Errorf("target branch %q not found locally or on %s", target, remote)
}

func prPreviewCommits(r gitcmd.Repo, ctx context.Context, targetRef, sourceRef string) []PRPreviewCommit {
	out, err := r.Run(ctx, "log", fmt.Sprintf("--max-count=%d", prMaxPreviewCommits), "--format=%H%x1f%s", targetRef+".."+sourceRef, "--")
	if err != nil || out == "" {
		return []PRPreviewCommit{}
	}
	commits := make([]PRPreviewCommit, 0)
	for line := range strings.SplitSeq(out, "\n") {
		if sha, subj, ok := strings.Cut(line, "\x1f"); ok {
			cleanSubj := SanitizePRText(subj)
			if cleanSubj == "" {
				cleanSubj = "Update changes"
			}
			commits = append(commits, PRPreviewCommit{SHA: strings.TrimSpace(sha), Subject: cleanSubj})
		}
	}
	return commits
}

func prPreviewFiles(r gitcmd.Repo, ctx context.Context, targetRef, sourceRef string) []string {
	out, err := r.Run(ctx, "diff", "--name-only", targetRef+"..."+sourceRef, "--")
	if err != nil || out == "" {
		return []string{}
	}
	files := make([]string, 0)
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			files = append(files, line)
		}
	}
	slices.Sort(files)
	return slices.Compact(files)
}

func buildCleanPRTitle(source string, commits []PRPreviewCommit) string {
	sources := make([]string, 0, 1+len(commits))
	sources = append(sources, source)
	for _, c := range commits {
		sources = append(sources, c.Subject)
	}
	jiraKey := ExtractJiraKey(sources...)
	subject := ""
	if len(commits) == 1 {
		subject = SanitizePRText(commits[0].Subject)
	}
	if subject == "" {
		slug := prBranchVRNSlugRe.ReplaceAllString(prBranchLeadRe.ReplaceAllString(strings.TrimSpace(source), ""), "")
		if jiraKey != "" {
			slug = regexp.MustCompile(`(?i)^`+regexp.QuoteMeta(jiraKey)+`[-_\s:]*`).ReplaceAllString(slug, "")
		}
		subject = SanitizePRText(strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(slug))
	}
	if subject == "" && len(commits) > 0 {
		subject = SanitizePRText(commits[0].Subject)
	}
	if subject == "" {
		subject = "Update changes"
	}
	if jiraKey != "" && !strings.HasPrefix(strings.ToUpper(subject), jiraKey) {
		return jiraKey + ": " + subject
	}
	return subject
}

func buildCleanPRDescription(commits []PRPreviewCommit, diffStat string, files []string, checks []PRPreviewCheck) string {
	var b bytes.Buffer
	b.WriteString("## Summary\n")
	if len(commits) == 0 {
		b.WriteString("- No commits ahead of target branch.\n")
	}
	for _, c := range commits {
		fmt.Fprintf(&b, "- `%s` %s\n", c.SHA[:min(len(c.SHA), 7)], c.Subject)
	}
	if diffStat != "" || len(files) > 0 {
		b.WriteString("\n## Changes\n")
		if diffStat != "" {
			fmt.Fprintf(&b, "```text\n%s\n```\n", diffStat)
		}
		if len(files) > 0 {
			b.WriteString("\nChanged files:\n")
			limit := min(len(files), 30)
			for _, f := range files[:limit] {
				fmt.Fprintf(&b, "- `%s`\n", f)
			}
			if len(files) > limit {
				fmt.Fprintf(&b, "- ... and %d more files\n", len(files)-limit)
			}
		}
	}
	if len(checks) > 0 {
		b.WriteString("\n## Verification\n")
		for _, chk := range checks {
			mark := " "
			if chk.Passed {
				mark = "x"
			}
			fmt.Fprintf(&b, "- [%s] %s\n", mark, chk.Name)
		}
	}
	return SanitizePRText(b.String())
}
