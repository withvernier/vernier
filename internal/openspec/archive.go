package openspec

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

const archiveRootRel = "openspec/changes/archive"

var archiveTaskCheckbox = regexp.MustCompile("^(?:[-+*]|[0-9]{1,9}[.)])[ \t]+\\[([ xX])\\](?:[ \t]|$)")

// ArchiveReport describes readiness checks and the result of archiving an OpenSpec change.
type ArchiveReport struct {
	Change       string       `json:"change"`
	DryRun       bool         `json:"dry_run"`
	Ready        bool         `json:"ready"`
	Archived     bool         `json:"archived"`
	Source       string       `json:"source,omitempty"`
	Destination  string       `json:"destination,omitempty"`
	TasksDone    int          `json:"tasks_done,omitempty"`
	TasksPending int          `json:"tasks_pending,omitempty"`
	Gaps         []string     `json:"gaps,omitempty"`
	Reasons      []string     `json:"reasons,omitempty"`
	Remediation  *Remediation `json:"remediation,omitempty"`
}

// ArchiveChange safely validates readiness and optionally moves openspec/changes/<slug>
// to openspec/changes/archive/<slug>. In dryRun mode it performs no filesystem mutations.
func ArchiveChange(repoRoot, changeSlug string, dryRun bool) (ArchiveReport, error) {
	report := ArchiveReport{
		Change: changeSlug,
		DryRun: dryRun,
	}
	if !IsValidChangeSlug(changeSlug) {
		return archiveFailure(report, Remediation{
			Violation:       fmt.Sprintf("некорректное имя изменения %q", changeSlug),
			RuleID:          "spec.archive-invalid-slug",
			AllowedBoundary: "lowercase kebab-case slug under openspec/changes/<slug> (excluding archive, hidden names, and path traversal)",
			RemediationHint: fmt.Sprintf("Use a valid change slug from `vrn agent spec list` instead of %q.", changeSlug),
			NextCmd:         "vrn agent spec list",
		})
	}

	sourceRel := "openspec/changes/" + changeSlug
	destRel := archiveRootRel + "/" + changeSlug
	report.Source = sourceRel
	report.Destination = destRel

	root, err := os.OpenRoot(repoRoot)
	if err != nil {
		return archiveFailure(report, Remediation{
			Violation:       fmt.Sprintf("не удалось открыть каталог репозитория %q: %v", repoRoot, err),
			RuleID:          "spec.archive-invalid-root",
			AllowedBoundary: "existing repository root directory containing openspec/",
			RemediationHint: "Pass a valid repository directory via --dir and re-run `vrn agent spec archive`.",
			NextCmd:         "vrn agent spec list",
		})
	}
	defer root.Close()

	if rem, failed := checkArchivePaths(root, changeSlug, sourceRel, destRel); failed {
		return archiveFailure(report, rem)
	}

	if tasksFile, err := read(root, sourceRel+"/tasks.md"); err == nil {
		done, pending := countArchiveTasks(tasksFile.Body)
		report.TasksDone = done
		report.TasksPending = pending
		if pending > 0 {
			report.Reasons = append(report.Reasons, fmt.Sprintf("в %s/tasks.md остались незавершённые пункты (%d из %d)", sourceRel, pending, done+pending))
		}
	}

	bundle, err := Change(repoRoot, changeSlug, "")
	if err != nil {
		rem := RemediationForSpecValidate(changeSlug, err)
		return archiveFailure(report, rem)
	}

	baselineFiles, err := loadArchiveBaseline(root)
	if err != nil {
		return archiveFailure(report, Remediation{
			Violation:       fmt.Sprintf("не удалось прочитать базовые спецификации: %v", err),
			RuleID:          "spec.archive-baseline-invalid",
			AllowedBoundary: "valid openspec/architecture.yaml and openspec/specs/<capability>/spec.md files",
			RemediationHint: "Fix baseline OpenSpec documents and verify with `vrn agent spec validate` before archiving.",
			NextCmd:         "vrn agent spec validate",
		})
	}

	gaps, err := KnowledgeGaps(bundle, baselineFiles)
	if err != nil {
		return archiveFailure(report, Remediation{
			Violation:       fmt.Sprintf("ошибка сверки с базовыми спецификациями: %v", err),
			RuleID:          "spec.archive-baseline-invalid",
			AllowedBoundary: "valid openspec/architecture.yaml and openspec/specs/<capability>/spec.md baseline",
			RemediationHint: "Fix the baseline OpenSpec files and re-run `vrn agent spec validate`.",
			NextCmd:         "vrn agent spec validate",
		})
	}
	if len(gaps) > 0 {
		report.Gaps = gaps
		report.Reasons = append(report.Reasons, fmt.Sprintf("обнаружены неперенесённые требования или связи C4 (%d)", len(gaps)))
	}

	if report.TasksPending > 0 || len(report.Gaps) > 0 {
		return archiveFailure(report, buildReadinessRemediation(report, changeSlug, sourceRel))
	}

	report.Ready = true
	if dryRun {
		return report, nil
	}

	if err := moveChangeToArchive(root, sourceRel, destRel); err != nil {
		return archiveFailure(report, Remediation{
			Violation:       fmt.Sprintf("не удалось перенести %s в %s: %v", sourceRel, destRel, err),
			RuleID:          "spec.archive-move-failed",
			AllowedBoundary: "atomic directory move from openspec/changes/<slug> to openspec/changes/archive/<slug>",
			RemediationHint: "Check filesystem permissions and absence of conflicting destination entries, then retry archiving.",
			NextCmd:         fmt.Sprintf("vrn agent spec archive %s --dry-run", changeSlug),
		})
	}
	report.Archived = true
	return report, nil
}

func archiveFailure(report ArchiveReport, rem Remediation) (ArchiveReport, error) {
	report.Ready = false
	report.Archived = false
	if len(report.Reasons) == 0 && rem.Violation != "" {
		report.Reasons = []string{rem.Violation}
	}
	cp := rem
	report.Remediation = &cp
	return report, WrapRemediation(errors.New(rem.Violation), rem)
}

func checkArchivePaths(root *os.Root, changeSlug, sourceRel, destRel string) (Remediation, bool) {
	srcInfo, err := root.Lstat(sourceRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, archErr := root.Lstat(destRel); archErr == nil {
				return Remediation{
					Violation:       fmt.Sprintf("изменение %s уже находится в архиве (%s)", changeSlug, destRel),
					RuleID:          "spec.archive-already-archived",
					AllowedBoundary: "unarchived change directory under openspec/changes/<slug>",
					RemediationHint: fmt.Sprintf("Change %q is already archived at %s; check active changes with `vrn agent spec list`.", changeSlug, destRel),
					NextCmd:         "vrn agent spec list",
				}, true
			}
			return Remediation{
				Violation:       fmt.Sprintf("изменение %s не найдено (%s)", changeSlug, sourceRel),
				RuleID:          "spec.archive-not-found",
				AllowedBoundary: "existing change directory under openspec/changes/<slug>",
				RemediationHint: fmt.Sprintf("Check active change slugs with `vrn agent spec list` before archiving %q.", changeSlug),
				NextCmd:         "vrn agent spec list",
			}, true
		}
		return Remediation{
			Violation:       fmt.Sprintf("не удалось проверить %s: %v", sourceRel, err),
			RuleID:          "spec.archive-invalid-source",
			AllowedBoundary: "accessible directory under openspec/changes/<slug>",
			RemediationHint: "Verify repository permissions and change directory structure.",
			NextCmd:         "vrn agent spec list",
		}, true
	}
	if srcInfo.Mode()&os.ModeSymlink != 0 || !srcInfo.IsDir() {
		return Remediation{
			Violation:       fmt.Sprintf("путь %s должен быть обычным каталогом", sourceRel),
			RuleID:          "spec.archive-invalid-source",
			AllowedBoundary: "non-symlink directory under openspec/changes/<slug>",
			RemediationHint: "Replace symlinks or files at the change path with a standard OpenSpec change directory.",
			NextCmd:         "vrn agent spec list",
		}, true
	}
	if archInfo, err := root.Lstat(archiveRootRel); err == nil {
		if archInfo.Mode()&os.ModeSymlink != 0 || !archInfo.IsDir() {
			return Remediation{
				Violation:       fmt.Sprintf("путь %s должен быть обычным каталогом", archiveRootRel),
				RuleID:          "spec.archive-invalid-destination",
				AllowedBoundary: "non-symlink directory openspec/changes/archive",
				RemediationHint: "Ensure openspec/changes/archive is a regular directory before archiving.",
				NextCmd:         "vrn agent spec list",
			}, true
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return Remediation{
			Violation:       fmt.Sprintf("не удалось проверить %s: %v", archiveRootRel, err),
			RuleID:          "spec.archive-invalid-destination",
			AllowedBoundary: "accessible directory openspec/changes/archive",
			RemediationHint: "Verify permissions on openspec/changes/archive before archiving.",
			NextCmd:         "vrn agent spec list",
		}, true
	}
	if _, err := root.Lstat(destRel); err == nil {
		return Remediation{
			Violation:       fmt.Sprintf("коллизия архива: каталог %s уже существует", destRel),
			RuleID:          "spec.archive-collision",
			AllowedBoundary: "destination openspec/changes/archive/<slug> must not already exist",
			RemediationHint: fmt.Sprintf("Inspect existing archive directory %s and resolve the collision manually before archiving %q.", destRel, changeSlug),
			NextCmd:         "vrn agent spec list",
		}, true
	} else if !errors.Is(err, os.ErrNotExist) {
		return Remediation{
			Violation:       fmt.Sprintf("не удалось проверить %s: %v", destRel, err),
			RuleID:          "spec.archive-invalid-destination",
			AllowedBoundary: "accessible path openspec/changes/archive/<slug>",
			RemediationHint: "Check filesystem permissions under openspec/changes/archive/.",
			NextCmd:         "vrn agent spec list",
		}, true
	}
	return Remediation{}, false
}

func loadArchiveBaseline(root *os.Root) (map[string]string, error) {
	files := map[string]string{}
	archFile, err := read(root, manifest)
	if err != nil {
		return nil, err
	}
	files[manifest] = archFile.Body

	dirs, err := entries(root, "openspec/specs")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return files, nil
		}
		return nil, err
	}
	for _, d := range dirs {
		if strings.HasPrefix(d.Name(), ".") || !d.IsDir() || !slug.MatchString(d.Name()) {
			continue
		}
		specFile, err := read(root, "openspec/specs/"+d.Name()+"/spec.md")
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		files[specFile.Path] = specFile.Body
	}
	return files, nil
}

func buildReadinessRemediation(report ArchiveReport, changeSlug, sourceRel string) Remediation {
	nextCmd := fmt.Sprintf("vrn agent spec archive %s --dry-run", changeSlug)
	switch {
	case len(report.Gaps) > 0 && report.TasksPending > 0:
		return Remediation{
			Violation:       strings.Join(report.Reasons, "; "),
			RuleID:          "spec.archive-not-ready",
			AllowedBoundary: "no open [ ] tasks in tasks.md and zero unpromoted requirements/C4 gaps",
			RemediationHint: fmt.Sprintf("Complete %d open [ ] item(s) in %s/tasks.md and promote %d gap(s) into openspec/specs/ and openspec/architecture.yaml, then re-run dry-run archive.", report.TasksPending, sourceRel, len(report.Gaps)),
			NextCmd:         nextCmd,
		}
	case len(report.Gaps) > 0:
		return Remediation{
			Violation:       fmt.Sprintf("изменение %s содержит неперенесённые требования или связи C4 (%d): %s", changeSlug, len(report.Gaps), report.Gaps[0]),
			RuleID:          "spec.archive-unpromoted-knowledge",
			AllowedBoundary: "all delta requirements and C4 links must be promoted to openspec/specs/ and openspec/architecture.yaml before archiving",
			RemediationHint: fmt.Sprintf("Promote the %d reported requirement/C4 gap(s) into openspec/specs/ and openspec/architecture.yaml, validate with `vrn agent spec validate`, then re-run dry-run archive.", len(report.Gaps)),
			NextCmd:         nextCmd,
		}
	default:
		return Remediation{
			Violation:       fmt.Sprintf("в %s/tasks.md остались незавершённые пункты (%d из %d)", sourceRel, report.TasksPending, report.TasksDone+report.TasksPending),
			RuleID:          "spec.archive-incomplete-tasks",
			AllowedBoundary: "all checklist items in tasks.md must be completed ([x]) before archiving",
			RemediationHint: fmt.Sprintf("Finish the remaining %d open [ ] item(s) in %s/tasks.md, then re-run dry-run archive.", report.TasksPending, sourceRel),
			NextCmd:         nextCmd,
		}
	}
}

func moveChangeToArchive(root *os.Root, sourceRel, destRel string) error {
	if _, err := root.Lstat(archiveRootRel); errors.Is(err, os.ErrNotExist) {
		if mkErr := root.Mkdir(archiveRootRel, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mkErr
		}
	} else if err != nil {
		return err
	}
	archInfo, err := root.Lstat(archiveRootRel)
	if err != nil {
		return err
	}
	if archInfo.Mode()&os.ModeSymlink != 0 || !archInfo.IsDir() {
		return fmt.Errorf("%s is not a regular directory", archiveRootRel)
	}
	if _, err := root.Lstat(destRel); err == nil {
		return fmt.Errorf("destination %s already exists", destRel)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return root.Rename(sourceRel, destRel)
}

func countArchiveTasks(body string) (done, pending int) {
	var fence string
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "~~~") || strings.HasPrefix(line, "```") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			continue
		}
		match := archiveTaskCheckbox.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		if match[1] == " " {
			pending++
		} else {
			done++
		}
	}
	return done, pending
}
