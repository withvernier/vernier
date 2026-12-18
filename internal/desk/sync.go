package desk

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"vernier/internal/desk/dbgen"
)

// SyncRequest describes one diverged/conflicting integration card for request_sync.
type SyncRequest struct {
	Source    string   `json:"source"`
	Target    string   `json:"target"`
	SHA       string   `json:"sha,omitempty"`
	Conflicts []string `json:"conflicts,omitempty"`
	Tasks     []string `json:"tasks,omitempty"`
}

var (
	syncTaskCodePattern = regexp.MustCompile(`^VRN-([1-9][0-9]*)$`)
	syncUUIDPattern     = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	syncSHAPattern      = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)
)

func (w work) requestSync(c Command, out *actionResult) (string, error) {
	items := c.SyncItems
	if len(items) == 0 {
		tasks := slices.Clone(c.Tasks)
		if len(tasks) == 0 && strings.TrimSpace(c.Task) != "" {
			tasks = []string{strings.TrimSpace(c.Task)}
		}
		items = []SyncRequest{{
			Source:    c.Source,
			Target:    c.Target,
			SHA:       c.SHA,
			Conflicts: c.Conflicts,
			Tasks:     tasks,
		}}
	}
	if len(items) > 64 {
		return "", problem("Слишком много карточек для одного запроса синхронизации (максимум 64)")
	}

	seen := map[int64]bool{}
	var letters []int64
	firstTask := ""

	for _, raw := range items {
		source, target, sha, conflicts, err := validateSyncRequest(raw)
		if err != nil {
			return "", err
		}
		if len(raw.Tasks) == 0 {
			return "", problem("Укажите хотя бы одну задачу для запроса синхронизации")
		}
		for _, ref := range raw.Tasks {
			taskID, err := w.resolveMergeDueTask(ref)
			if err != nil {
				return "", err
			}
			letterID, err := w.syncLetter(taskID, source, target, sha, conflicts)
			if err != nil {
				return "", err
			}
			if seen[letterID] {
				continue
			}
			seen[letterID] = true
			if firstTask == "" {
				firstTask = taskID
			}
			letters = append(letters, letterID)
		}
	}
	if len(letters) == 0 {
		return "", problem("Не выбрано ни одной задачи для запроса синхронизации")
	}
	out.Letter = letters[0]
	out.Letters = letters
	out.Synced = len(letters)
	return firstTask, nil
}

// The task UUID identifies the project. Only service messages advance the sync state.
func (w work) syncLetter(taskID, source, target, sha string, conflicts []string) (int64, error) {
	const account = "git-sync"
	key := fmt.Sprintf("v1:%x:", sha256.Sum256([]byte(taskID+"\x00"+source+"\x00"+target)))
	state := fmt.Sprintf("%s%x:", key, sha256.Sum256([]byte(strings.ToLower(sha)+"\x00"+strings.Join(conflicts, "\x00"))))
	var latest, root int64
	var external string
	row, err := dbgen.New(w.Tx).SyncGetLatestLetter(w.Context, dbgen.SyncGetLatestLetterParams{
		Account: account,
		TaskID:  taskID,
		Prefix:  key,
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	if err == nil {
		latest, external, root = row.ID, row.ExternalID, row.RootID
	}
	if strings.HasPrefix(external, state) {
		return latest, nil
	}

	// A previous state can recur after the branch changes again.
	_, id, err := w.receiveID(Command{
		ID: root, Task: taskID, Sender: "Вы",
		Title: formatSyncTitle(source, target), Body: formatSyncBody(source, target, sha, conflicts),
	}, account, state+strconv.FormatInt(latest, 10))
	return id, err
}

func validateSyncRequest(req SyncRequest) (source, target, sha string, conflicts []string, err error) {
	source = strings.TrimSpace(req.Source)
	target = strings.TrimSpace(req.Target)
	sha = strings.TrimSpace(req.SHA)
	if source == "" || target == "" || len(source) > 255 || len(target) > 255 ||
		strings.ContainsAny(source, "\x00\r\n") || strings.ContainsAny(target, "\x00\r\n") {
		return "", "", "", nil, problem("Укажите корректные исходную и целевую ветки для синхронизации")
	}
	if sha != "" && !syncSHAPattern.MatchString(sha) {
		return "", "", "", nil, problem("Укажите корректный SHA коммита")
	}
	if len(req.Conflicts) > 256 {
		return "", "", "", nil, problem("Слишком много конфликтующих файлов (максимум 256)")
	}
	seen := map[string]bool{}
	for _, rawPath := range req.Conflicts {
		p := strings.TrimSpace(rawPath)
		if p == "" || len(p) > 512 || !utf8.ValidString(p) || strings.ContainsAny(p, "\x00\r\n") {
			return "", "", "", nil, problem("Некорректный путь в списке конфликтов")
		}
		if !seen[p] {
			seen[p] = true
			conflicts = append(conflicts, p)
		}
	}
	slices.Sort(conflicts)
	return source, target, sha, conflicts, nil
}

func (w work) resolveMergeDueTask(ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	q := dbgen.New(w.Tx)
	var taskID, repo, state string
	var err error
	if m := syncTaskCodePattern.FindStringSubmatch(strings.ToUpper(ref)); m != nil {
		num, _ := strconv.Atoi(m[1])
		num32 := int32(num)
		row, qErr := q.SyncGetTaskByNumber(w.Context, &num32)
		err = qErr
		if err == nil {
			taskID, repo, state = row.TaskID, row.Repo, row.State
		}
	} else if syncUUIDPattern.MatchString(ref) {
		row, qErr := q.SyncGetTaskByID(w.Context, ref)
		err = qErr
		if err == nil {
			taskID, repo, state = row.TaskID, row.Repo, row.State
		}
	} else {
		return "", problem("Укажите задачу в формате VRN-N или UUID")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return "", problem(fmt.Sprintf("Задача %s не найдена", ref))
	}
	if err != nil {
		return "", err
	}
	if w.app.project != "" && repo != w.app.project {
		return "", problem(fmt.Sprintf("Задача %s относится к другому проекту", ref))
	}
	if state != "merge_due" {
		return "", problem(fmt.Sprintf("Задача %s не ожидает слияния (состояние %s)", ref, state))
	}
	return taskID, nil
}

func formatSyncTitle(source, target string) string {
	title := fmt.Sprintf("Синхронизация ветки %s с %s", source, target)
	runes := []rune(title)
	if len(runes) > 160 {
		return string(runes[:157]) + "..."
	}
	return title
}

func formatSyncBody(source, target, sha string, conflicts []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Требуется синхронизировать ветку `%s` с целевой веткой `%s`.\n", source, target)
	if sha != "" {
		short := sha
		if len(short) > 12 {
			short = short[:12]
		}
		fmt.Fprintf(&b, "Принятая версия: `%s`.\n", short)
	}
	if len(conflicts) > 0 {
		b.WriteString("\nКонфликтующие файлы:\n")
		for _, path := range conflicts {
			fmt.Fprintf(&b, "- `%s`\n", path)
		}
	}
	b.WriteString("\nИнструкция для агента:\n")
	if target != "" && target != "main" {
		fmt.Fprintf(&b, "1. Выполните в worktree ветки `%s`: `vrn-agent merge-sync --target %s`\n", source, target)
	} else {
		fmt.Fprintf(&b, "1. Выполните в worktree ветки `%s`: `vrn-agent merge-sync`\n", source)
	}
	b.WriteString("2. При наличии конфликтов разрешите их, выполните `git add <файлы>` и завершите слияние командой `vrn-agent merge-sync --continue`.\n")
	b.WriteString("3. После синхронизации обновите отправку результата (`submit`) с новым SHA.")
	return b.String()
}
