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

var IsInteractiveOperatorTTY = isInteractiveOperatorTTY

var agentEnvVars = []string{
	"VRN_AGENT_MODE",
	"VRN_TASK",
	"VRN_RUN",
	"VRN_PART",
	"CLAUDECODE",
	"CLAUDE_CODE_ENTRYPOINT",
	"CODEX_CI",
	"CODEX_THREAD_ID",
	"CODEX_SANDBOX",
	"ANTIGRAVITY_AGENT",
	"ANTIGRAVITY_CONVERSATION_ID",
	"CURSOR_AGENT",
	"CI",
}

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

	switch ev.Event {
	case hook.EventGitPreCommit:
		return hookGitPreCommitCheck(ctx, dir, branch)
	case hook.EventGitPrePush:
		return hookGitPrePushCheck(ctx, dir, branch, ev.ToolPayload)
	default:
		return hook.LifecycleResult{
			Allowed: false,
			Reason:  fmt.Sprintf("git-хук: fail-closed: неподдерживаемое событие %q", ev.Event),
		}, nil
	}
}

func hookGitPreCommitCheck(ctx context.Context, dir, branch string) (hook.LifecycleResult, error) {
	if workflow.IsTargetMainBranch(branch) && os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"прямая операция git (%s) в ветку %s заблокирована Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				hook.EventGitPreCommit, branch,
			),
		}, nil
	}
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

type prePushRefUpdate struct {
	localRef  string
	localSHA  string
	remoteRef string
	remoteSHA string
}

func hookGitPrePushCheck(ctx context.Context, dir, branch, toolPayload string) (hook.LifecycleResult, error) {
	updates, err := parsePrePushUpdates(toolPayload)
	if err != nil {
		if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
			return hook.LifecycleResult{
				Allowed: false,
				Reason:  fmt.Sprintf("pre-push: fail-closed: %v (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)", err),
			}, nil
		}
		return checkPrePushReflexion(dir)
	}
	if len(updates) == 0 {
		if workflow.IsTargetMainBranch(branch) && os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
			return hook.LifecycleResult{
				Allowed: false,
				Reason: fmt.Sprintf(
					"прямой git push из ветки %s без списка ссылок заблокирован Vernier; используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
					branch,
				),
			}, nil
		}
		return checkPrePushReflexion(dir)
	}
	if os.Getenv("VRN_ALLOW_DIRECT_MAIN") != "1" {
		for _, u := range updates {
			targetBranch, protected := protectedMainRemoteBranch(u.remoteRef)
			if !protected {
				continue
			}
			if res, denied := validateProtectedMainPush(ctx, dir, targetBranch, u); denied {
				return res, nil
			}
		}
	}
	return checkPrePushReflexion(dir)
}

func parsePrePushUpdates(payload string) ([]prePushRefUpdate, error) {
	var updates []prePushRefUpdate
	for line := range strings.SplitSeq(payload, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) != 4 {
			return nil, fmt.Errorf("некорректная строка pre-push stdin: %q", trimmed)
		}
		updates = append(updates, prePushRefUpdate{
			localRef:  fields[0],
			localSHA:  fields[1],
			remoteRef: fields[2],
			remoteSHA: fields[3],
		})
	}
	return updates, nil
}

func protectedMainRemoteBranch(remoteRef string) (string, bool) {
	ref := strings.TrimSpace(remoteRef)
	if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok && workflow.IsTargetMainBranch(b) {
		return b, true
	}
	if workflow.IsTargetMainBranch(ref) {
		return ref, true
	}
	return "", false
}

func validateProtectedMainPush(ctx context.Context, dir, targetBranch string, u prePushRefUpdate) (hook.LifecycleResult, bool) {
	if envName, ok := detectAgentEnv(); ok {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier в агентской среде (%s); используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch, envName,
			),
		}, true
	}
	if IsInteractiveOperatorTTY == nil || !IsInteractiveOperatorTTY() {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier в неинтерактивной среде (нет TTY оператора); используйте vrn pair start или vrn agent start (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch,
			),
		}, true
	}
	if isZeroGitOID(u.localSHA) {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"удаление защищённой ветки %s (refs/heads/%s) заблокировано Vernier (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch,
			),
		}, true
	}
	if !isValidGitHexOID(u.localSHA) {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier: некорректный local SHA %q (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch, u.localSHA,
			),
		}, true
	}
	if isZeroGitOID(u.remoteSHA) {
		return hook.LifecycleResult{}, false
	}
	if !isValidGitHexOID(u.remoteSHA) {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"прямой git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier: некорректный remote SHA %q (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch, u.remoteSHA,
			),
		}, true
	}
	if _, err := workflow.RunGitCommandOutput(ctx, dir, "merge-base", "--is-ancestor", u.remoteSHA, u.localSHA); err != nil {
		return hook.LifecycleResult{
			Allowed: false,
			Reason: fmt.Sprintf(
				"force-push или не fast-forward git push в защищённую ветку %s (refs/heads/%s) заблокирован Vernier (аварийный обход оператора: VRN_ALLOW_DIRECT_MAIN=1)",
				targetBranch, targetBranch,
			),
		}, true
	}
	return hook.LifecycleResult{}, false
}

func detectAgentEnv() (string, bool) {
	for _, name := range agentEnvVars {
		if strings.TrimSpace(os.Getenv(name)) != "" {
			return name, true
		}
	}
	return "", false
}

func isInteractiveOperatorTTY() bool {
	devNull, _ := os.Stat(os.DevNull)
	for _, f := range []*os.File{os.Stdin, os.Stdout, os.Stderr} {
		if f == nil {
			continue
		}
		fi, err := f.Stat()
		if err != nil || (fi.Mode()&os.ModeCharDevice) == 0 {
			continue
		}
		if devNull != nil && os.SameFile(fi, devNull) {
			continue
		}
		return true
	}
	tty, err := os.OpenFile("/dev/tty", os.O_RDONLY, 0)
	if err != nil {
		return false
	}
	_ = tty.Close()
	return true
}

func isZeroGitOID(sha string) bool {
	s := strings.TrimSpace(sha)
	if s == "" {
		return true
	}
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	return strings.Trim(s, "0") == ""
}

func isValidGitHexOID(sha string) bool {
	if len(sha) != 40 && len(sha) != 64 {
		return false
	}
	for i := 0; i < len(sha); i++ {
		c := sha[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func checkPrePushReflexion(dir string) (hook.LifecycleResult, error) {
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
