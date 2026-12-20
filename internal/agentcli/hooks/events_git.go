package hooks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"vernier/internal/agentcli/workflow"
	"vernier/internal/hook"
	"vernier/internal/openspec"
)

func IsBoundProjectWorktree(workDir string) bool {
	return workflow.IsBoundProjectWorktree(workDir, UserHomeDir)
}

func GitCheck(ctx context.Context, workDir string, ev hook.HookEvent) (hook.LifecycleResult, error) {
	dir := strings.TrimSpace(workDir)
	if dir == "" {
		dir = strings.TrimSpace(ev.WorkDir)
	}
	if dir == "" {
		if cwd, err := os.Getwd(); err == nil {
			dir = cwd
		}
	}

	branch, err := workflow.GitCurrentBranch(ctx, dir)
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("git-хук (%s): fail-closed: не удалось определить текущую ветку: %v", ev.Event, err),
		}, nil
	}
	if workflow.IsTargetMainBranch(branch) {
		if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
			return hook.LifecycleResult{
				Allowed: false,
				Reason: fmt.Sprintf(
					"прямая операция git (%s) в ветку %s заблокирована Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
					ev.Event, branch,
				),
			}, nil
		}
	}

	switch ev.Event {
	case hook.EventGitPreCommit:
		return hookGitPreCommitCheck(ctx, dir)
	case hook.EventGitPrePush:
		return hookGitPrePushCheck(dir, ev.ToolPayload)
	default:
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("git-хук: fail-closed: неподдерживаемое событие %q", ev.Event),
		}, nil
	}
}

func hookGitPreCommitCheck(ctx context.Context, dir string) (hook.LifecycleResult, error) {
	namesOut, err := workflow.RunGitCommandOutput(ctx, dir, "diff", "--cached", "--name-only")
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-commit: fail-closed: не удалось получить список staged-файлов: %v", err),
		}, nil
	}
	for line := range strings.SplitSeq(string(namesOut), "\n") {
		p := strings.TrimSpace(line)
		if p == "" {
			continue
		}
		if m, blocked := hook.CheckSensitivePath(p); blocked {
			return hook.LifecycleResult{Allowed: false, Reason: "pre-commit: " + m.Reason}, nil
		}
	}
	diffOut, err := workflow.RunGitCommandOutput(ctx, dir, "diff", "--cached", "--unified=0")
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-commit: fail-closed: не удалось получить staged-дифф: %v", err),
		}, nil
	}
	if len(diffOut) > 0 {
		var added strings.Builder
		for line := range strings.SplitSeq(string(diffOut), "\n") {
			if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
				added.WriteString(strings.TrimPrefix(line, "+"))
				added.WriteByte('\n')
			}
		}
		if added.Len() > 0 {
			if m, matched, err := hook.CheckContentSecrets(ctx, added.String()); err != nil {
				return hook.LifecycleResult{
					Allowed: false,
					Reason:  "pre-commit: проверка staged-диффа на секреты завершилась ошибкой; коммит отклонён",
				}, nil
			} else if matched {
				return hook.LifecycleResult{Allowed: false, Reason: "pre-commit: " + m.Reason}, nil
			}
		}
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func hookGitPrePushCheck(dir, toolPayload string) (hook.LifecycleResult, error) {
	if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
		if branch, blocked := workflow.ProtectedPrePushRemoteBranch(toolPayload); blocked {
			return hook.LifecycleResult{
				Allowed: false,
				Reason: fmt.Sprintf(
					"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
					branch, branch,
				),
			}, nil
		}
	}
	archPath := filepath.Join(dir, "openspec", "architecture.yaml")
	if _, err := os.Stat(archPath); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: fail-closed: не удалось проверить openspec/architecture.yaml: %v", err),
			}, nil
		}
		return hook.LifecycleResult{Allowed: true}, nil
	}
	catalog, err := openspec.Load(dir)
	if err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("pre-push: ошибка OpenSpec/C4: %v", err),
		}, nil
	}
	if len(catalog.Architecture.Components) > 0 {
		rep, err := openspec.CheckReflexion(dir, catalog.Architecture)
		if err != nil {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: ошибка Reflexion AST: %v", err),
			}, nil
		}
		if !rep.OK {
			parts := make([]string, 0, len(rep.Divergences))
			for _, d := range rep.Divergences {
				parts = append(parts, fmt.Sprintf("%s->%s", d.From, d.To))
			}
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: обнаружены расхождения Reflexion AST (%d): %s", len(rep.Divergences), strings.Join(parts, ", ")),
			}, nil
		}
	}
	return hook.LifecycleResult{Allowed: true}, nil
}

func evalUnboundShellPolicy(ev hook.HookEvent, workDir string) (hook.LifecycleResult, bool) {
	if strings.TrimSpace(ev.Command) == "" {
		return hook.LifecycleResult{}, false
	}
	dec := hook.EvaluatePreToolPolicy(hook.PolicyInput{
		Phase:   hook.PhaseImplement,
		Command: ev.Command,
		WorkDir: workDir,
	})
	if !dec.Allowed {
		return hook.LifecycleResult{Allowed: false, Reason: dec.Reason}, true
	}
	return hook.LifecycleResult{}, false
}

func checkUnboundMainBranch(ctx context.Context, workDir string, ev hook.HookEvent) (hook.LifecycleResult, bool) {
	if !IsBoundProjectWorktree(workDir) {
		return hook.LifecycleResult{}, false
	}
	branch, err := workflow.GitCurrentBranch(ctx, workDir)
	if err != nil {
		if ok, _ := workflow.IsUnboundMainReadOnly(ev, workDir); ok {
			return hook.LifecycleResult{}, false
		}
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("fail-closed: не удалось определить текущую ветку git в привязанном worktree: %v", err),
		}, true
	}
	if !workflow.IsTargetMainBranch(branch) {
		return hook.LifecycleResult{}, false
	}
	ok, reason := workflow.IsUnboundMainReadOnly(ev, workDir)
	if ok {
		return hook.LifecycleResult{}, false
	}
	msg := fmt.Sprintf("запись в защищённую ветку %s без активного запуска запрещена; откройте интерактивную сессию vrn pair start или задачу vrn agent start", branch)
	if reason != "" {
		msg = fmt.Sprintf("запись в защищённую ветку %s без активного запуска запрещена (read-only проверка: %s); используйте read-only команды или откройте интерактивную сессию vrn pair start или задачу vrn agent start", branch, reason)
	}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("VRN_HOOK_UNBOUND_MAIN")), "ask") {
		return hook.LifecycleResult{Allowed: false, Ask: true, Reason: msg}, true
	}
	return hook.LifecycleResult{Allowed: false, Reason: msg}, true
}
