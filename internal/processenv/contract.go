// Package processenv defines the typed inter-process environment contract (ADR-0065 Layer 3)
// used between Vernier processes (vrn-desk, vrn CLI, hooks, coordinator runners, git, and plugins).
//
// It provides deterministic, zero-trust child environment builders and parsers without
// mutating the current process environment via os.Setenv.
package processenv

import (
	"os"
	"slices"
	"strings"
)

// LookupFunc resolves an environment variable value (defaults to os.LookupEnv).
type LookupFunc func(key string) (string, bool)

// Category classifies an IPC environment variable by subsystem.
type Category string

const (
	CategoryRunner Category = "runner"
	CategoryHook   Category = "hook"
	CategoryPlugin Category = "plugin"
	CategoryEval   Category = "eval"
	CategoryGit    Category = "git"
	CategoryEditor Category = "editor"
)

// IPC environment variable keys owned by Vernier's inter-process contract.
const (
	// Desk / Agent / Coordinator runner IPC.
	KeyPort            = "VRN_PORT"
	KeyAgentMode       = "VRN_AGENT_MODE"
	KeyAgentStateDir   = "VRN_AGENT_STATE_DIR"
	KeyDispatchID      = "VRN_DISPATCH_ID"
	KeyTask            = "VRN_TASK"
	KeyPart            = "VRN_PART"
	KeyRun             = "VRN_RUN"
	KeyHolder          = "VRN_HOLDER"
	KeyCoordinatorRole = "VRN_COORDINATOR_ROLE"
	KeyChiefEphemeral  = "VRN_CHIEF_EPHEMERAL"

	// Hook IPC.
	KeyHookLeaseSecret = "VRN_HOOK_LEASE_SECRET"
	KeyHookLeaseKeyID  = "VRN_HOOK_LEASE_KEY_ID"
	KeyAgentToken      = "VRN_AGENT_TOKEN"

	// Out-of-process plugin IPC (ADR-0064).
	KeyPluginID       = "VRN_PLUGIN_ID"
	KeyPluginProtocol = "VRN_PLUGIN_PROTOCOL"
	KeySecretsFD      = "VRN_SECRETS_FD"

	// Eval / regression test runner IPC.
	KeyTestFile    = "VRN_TEST_FILE"
	KeyTestName    = "VRN_TEST_NAME"
	KeyTestPattern = "VRN_TEST_PATTERN"
	KeyJUnitXML    = "VRN_JUNIT_XML"

	// Git askpass IPC.
	KeyGitAskpassUser  = "VRN_GIT_ASKPASS_USER"
	KeyGitAskpassToken = "VRN_GIT_ASKPASS_TOKEN"

	// Editor integration IPC.
	KeyEditorFile = "VRN_EDITOR_FILE"
	KeyEditorLine = "VRN_EDITOR_LINE"
	KeyEditorRoot = "VRN_EDITOR_ROOT"
)

// KeySpec describes a registered inter-process environment variable.
type KeySpec struct {
	Key         string   `json:"key"`
	Category    Category `json:"category"`
	Secret      bool     `json:"secret,omitempty"`
	Description string   `json:"description"`
}

var ipcRegistry = []KeySpec{
	{Key: KeyPort, Category: CategoryRunner, Description: "Локальный порт vrn-desk для дочерних процессов"},
	{Key: KeyAgentMode, Category: CategoryRunner, Description: "Флаг запуска процесса в агентском режиме"},
	{Key: KeyAgentStateDir, Category: CategoryRunner, Description: "Каталог локального состояния агента и кэша хуков"},
	{Key: KeyDispatchID, Category: CategoryRunner, Description: "Идентификатор активного dispatch Координатора"},
	{Key: KeyTask, Category: CategoryRunner, Description: "Ключ задачи текущего запуска раннера"},
	{Key: KeyPart, Category: CategoryRunner, Description: "Ключ части плана текущего запуска раннера"},
	{Key: KeyRun, Category: CategoryRunner, Description: "Числовой идентификатор запуска (run ID)"},
	{Key: KeyHolder, Category: CategoryRunner, Description: "Идентификатор исполнителя (holder) запуска"},
	{Key: KeyCoordinatorRole, Category: CategoryRunner, Description: "Роль процесса Координатора (например, chief)"},
	{Key: KeyChiefEphemeral, Category: CategoryRunner, Description: "Признак эфемерного запуска Chief"},

	{Key: KeyHookLeaseSecret, Category: CategoryHook, Secret: true, Description: "Секрет подписи локальной аренды хуков"},
	{Key: KeyHookLeaseKeyID, Category: CategoryHook, Description: "Идентификатор ключа подписи аренды хуков"},
	{Key: KeyAgentToken, Category: CategoryHook, Secret: true, Description: "Токен агента для аутентификации хуков"},

	{Key: KeyPluginID, Category: CategoryPlugin, Description: "Идентификатор запущенного out-of-process плагина"},
	{Key: KeyPluginProtocol, Category: CategoryPlugin, Description: "Версия бинарного протокола плагина"},
	{Key: KeySecretsFD, Category: CategoryPlugin, Description: "Номер файлового дескриптора передачи секретов плагину"},

	{Key: KeyTestFile, Category: CategoryEval, Description: "Путь к тестовому файлу для регрессионного прогона"},
	{Key: KeyTestName, Category: CategoryEval, Description: "Имя целевого теста для регрессионного прогона"},
	{Key: KeyTestPattern, Category: CategoryEval, Description: "Регулярное выражение фильтра теста"},
	{Key: KeyJUnitXML, Category: CategoryEval, Description: "Путь к JUnit XML отчёту регрессионного прогона"},

	{Key: KeyGitAskpassUser, Category: CategoryGit, Description: "Имя пользователя для вспомогательного git askpass"},
	{Key: KeyGitAskpassToken, Category: CategoryGit, Secret: true, Description: "Токен доступа для вспомогательного git askpass"},

	{Key: KeyEditorFile, Category: CategoryEditor, Description: "Путь к открываемому файлу в редакторе"},
	{Key: KeyEditorLine, Category: CategoryEditor, Description: "Номер строки в открываемом файле"},
	{Key: KeyEditorRoot, Category: CategoryEditor, Description: "Корневой каталог проекта для редактора"},
}

var ipcKeySet = func() map[string]KeySpec {
	m := make(map[string]KeySpec, len(ipcRegistry))
	for _, spec := range ipcRegistry {
		m[spec.Key] = spec
	}
	return m
}()

// Host environment allowlists for zero-trust child process spawning.
var (
	hostAllowlistRunner = []string{"PATH", "HOME", "USER", "TMPDIR", "TERM", "LANG", "LC_ALL"}
	hostAllowlistPlugin = []string{"PATH", "LANG", "LC_ALL", "TZ", "NO_COLOR"}
	hostAllowlistGit    = []string{"PATH", "HOME", "TMPDIR", "LC_ALL"}
)

// forbiddenSecretKeys lists operator secrets and privileged control variables
// that must never leak into untrusted or isolated child processes.
var forbiddenSecretKeys = map[string]bool{
	"VRN_OPERATOR_TOKEN":        true,
	"VRN_CONNECTOR_TOKEN":       true,
	"CTX_OPERATOR_TOKEN":        true,
	"CTX_CONNECTOR_TOKEN":       true,
	"VRN_ALLOW_DIRECT_MAIN":     true,
	"VRN_HOOK_UNBOUND_MAIN":     true,
	"VRN_SESSION_SECRET":        true,
	"CTX_SESSION_SECRET":        true,
	"VRN_MASTER_KEY":            true,
	"VRN_DATABASE_URL":          true,
	"DATABASE_URL":              true,
	"VRN_PR_TOKEN":              true,
	"VRN_JIRA_TOKEN":            true,
	"VRN_RAG_EMBED_API_KEY":     true,
	"VRN_EMBED_KEY":             true,
	"VRN_RAG_RERANK_API_KEY":    true,
	"VRN_RERANK_API_KEY":        true,
	"OPENAI_API_KEY":            true,
	"VRN_OAUTH_GITHUB_CLIENT_SECRET": true,
	"VRN_OAUTH_GITLAB_CLIENT_SECRET": true,
	"VRN_OAUTH_GITEA_CLIENT_SECRET":  true,
}

// SpecRegistry returns a copy of all registered IPC environment variable specifications.
func SpecRegistry() []KeySpec {
	out := make([]KeySpec, len(ipcRegistry))
	copy(out, ipcRegistry)
	return out
}

// AllIPCKeys returns a sorted slice of all registered IPC environment variable names.
func AllIPCKeys() []string {
	out := make([]string, 0, len(ipcRegistry))
	for _, spec := range ipcRegistry {
		out = append(out, spec.Key)
	}
	slices.Sort(out)
	return out
}

// IsIPCKey reports whether key is registered in the internal IPC contract.
func IsIPCKey(key string) bool {
	_, ok := ipcKeySet[strings.TrimSpace(key)]
	return ok
}

// LookupKeySpec returns the KeySpec for a registered IPC environment variable.
func LookupKeySpec(key string) (KeySpec, bool) {
	spec, ok := ipcKeySet[strings.TrimSpace(key)]
	return spec, ok
}

// IsForbiddenKey reports whether key is an operator secret or privileged variable
// that must never be forwarded to child processes.
func IsForbiddenKey(key string) bool {
	return forbiddenSecretKeys[strings.ToUpper(strings.TrimSpace(key))]
}

// HostAllowlistRunner returns a copy of the host env allowlist for runner processes.
func HostAllowlistRunner() []string { return slices.Clone(hostAllowlistRunner) }

// HostAllowlistPlugin returns a copy of the host env allowlist for out-of-process plugins.
func HostAllowlistPlugin() []string { return slices.Clone(hostAllowlistPlugin) }

// HostAllowlistGit returns a copy of the host env allowlist for isolated git subprocesses.
func HostAllowlistGit() []string { return slices.Clone(hostAllowlistGit) }

func defaultLookup(fn LookupFunc) LookupFunc {
	if fn != nil {
		return fn
	}
	return os.LookupEnv
}

func sortedEnvSlice(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+m[k])
	}
	return out
}
