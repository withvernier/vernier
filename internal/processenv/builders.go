package processenv

import (
	"net"
	"path/filepath"
	"strconv"
	"strings"
)

// RunnerSpec defines the typed IPC parameters passed to a spawned agent/coordinator runner.
type RunnerSpec struct {
	Port            string
	Host            string
	DefaultPort     string
	AgentMode       bool
	AgentStateDir   string
	DispatchID      int64
	TaskKey         string
	Part            string
	RunID           int64
	Holder          string
	CoordinatorRole string
	ChiefEphemeral  bool
	Extra           map[string]string
}

// BuildRunnerEnv constructs a deterministic, allowlisted child environment for a runner process.
// Operator secrets and forbidden keys are never forwarded from the host or Extra.
func BuildRunnerEnv(spec RunnerSpec, lookup LookupFunc) []string {
	lookup = defaultLookup(lookup)
	merged := make(map[string]string, len(hostAllowlistRunner)+12)
	for _, k := range hostAllowlistRunner {
		if v, ok := lookup(k); ok && v != "" {
			merged[k] = v
		}
	}
	if spec.AgentMode {
		merged[KeyAgentMode] = "1"
	}
	if v := strings.TrimSpace(spec.AgentStateDir); v != "" {
		merged[KeyAgentStateDir] = v
	}
	if spec.DispatchID > 0 {
		merged[KeyDispatchID] = strconv.FormatInt(spec.DispatchID, 10)
	}
	if v := strings.TrimSpace(spec.TaskKey); v != "" {
		merged[KeyTask] = v
	}
	if v := strings.TrimSpace(spec.Part); v != "" {
		merged[KeyPart] = v
	}
	if spec.RunID > 0 {
		merged[KeyRun] = strconv.FormatInt(spec.RunID, 10)
	}
	if v := strings.TrimSpace(spec.Holder); v != "" {
		merged[KeyHolder] = v
	}
	if v := strings.TrimSpace(spec.CoordinatorRole); v != "" {
		merged[KeyCoordinatorRole] = v
	}
	if spec.ChiefEphemeral {
		merged[KeyChiefEphemeral] = "1"
	}
	port := resolveRunnerPort(spec.Port, spec.Host, spec.DefaultPort)
	if port != "" {
		merged[KeyPort] = port
	}
	for k, v := range spec.Extra {
		key := strings.TrimSpace(k)
		if key == "" || IsForbiddenKey(key) {
			continue
		}
		merged[key] = v
	}
	return sortedEnvSlice(merged)
}

func resolveRunnerPort(explicitPort, host, defaultPort string) string {
	if p := strings.TrimSpace(explicitPort); p != "" {
		return p
	}
	if h := strings.TrimSpace(host); h != "" {
		if _, p, err := net.SplitHostPort(h); err == nil && p != "" {
			return p
		}
	}
	return strings.TrimSpace(defaultPort)
}

// ParseRunnerEnv reads runner IPC variables using lookup (defaults to os.LookupEnv).
func ParseRunnerEnv(lookup LookupFunc) RunnerSpec {
	lookup = defaultLookup(lookup)
	var spec RunnerSpec
	if v, ok := lookup(KeyPort); ok {
		spec.Port = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyAgentMode); ok {
		spec.AgentMode = isTruthy(v)
	}
	if v, ok := lookup(KeyAgentStateDir); ok {
		spec.AgentStateDir = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyDispatchID); ok {
		if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
			spec.DispatchID = id
		}
	}
	if v, ok := lookup(KeyTask); ok {
		spec.TaskKey = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyPart); ok {
		spec.Part = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyRun); ok {
		if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
			spec.RunID = id
		}
	}
	if v, ok := lookup(KeyHolder); ok {
		spec.Holder = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyCoordinatorRole); ok {
		spec.CoordinatorRole = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyChiefEphemeral); ok {
		spec.ChiefEphemeral = isTruthy(v)
	}
	return spec
}

// PluginSpec defines the typed IPC parameters passed to an out-of-process plugin worker (ADR-0064).
type PluginSpec struct {
	PluginID        string
	ProtocolVersion int
	ScratchDir      string
	HasSecretsFD3   bool
}

// BuildPluginEnv constructs a strict zero-trust environment slice for a plugin worker.
// Only PATH, LANG, LC_ALL, TZ, and NO_COLOR are forwarded from the host.
func BuildPluginEnv(spec PluginSpec, lookup LookupFunc) []string {
	lookup = defaultLookup(lookup)
	merged := make(map[string]string, len(hostAllowlistPlugin)+5)
	for _, k := range hostAllowlistPlugin {
		if v, ok := lookup(k); ok && v != "" {
			merged[k] = v
		}
	}
	if trimmed := strings.TrimSpace(spec.ScratchDir); trimmed != "" {
		clean := filepath.Clean(trimmed)
		if clean != "" && clean != "." {
			merged["HOME"] = clean
			merged["TMPDIR"] = clean
		}
	}
	if id := strings.TrimSpace(spec.PluginID); id != "" {
		merged[KeyPluginID] = id
	}
	if spec.ProtocolVersion > 0 {
		merged[KeyPluginProtocol] = strconv.Itoa(spec.ProtocolVersion)
	}
	if spec.HasSecretsFD3 {
		merged[KeySecretsFD] = "3"
	}
	return sortedEnvSlice(merged)
}

// ParsePluginEnv reads plugin IPC variables using lookup (defaults to os.LookupEnv).
func ParsePluginEnv(lookup LookupFunc) PluginSpec {
	lookup = defaultLookup(lookup)
	var spec PluginSpec
	if v, ok := lookup(KeyPluginID); ok {
		spec.PluginID = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyPluginProtocol); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
			spec.ProtocolVersion = n
		}
	}
	if v, ok := lookup(KeySecretsFD); ok {
		spec.HasSecretsFD3 = strings.TrimSpace(v) == "3"
	}
	return spec
}

// HookSpec defines the typed IPC parameters exchanged with vrn hook processes.
type HookSpec struct {
	Port          string
	AgentStateDir string
	DispatchID    int64
	LeaseSecret   string
	LeaseKeyID    string
	AgentToken    string
}

// BuildHookEnv constructs a deterministic environment slice for hook invocations.
func BuildHookEnv(spec HookSpec, lookup LookupFunc) []string {
	lookup = defaultLookup(lookup)
	merged := make(map[string]string, len(hostAllowlistRunner)+6)
	for _, k := range hostAllowlistRunner {
		if v, ok := lookup(k); ok && v != "" {
			merged[k] = v
		}
	}
	if v := strings.TrimSpace(spec.Port); v != "" {
		merged[KeyPort] = v
	}
	if v := strings.TrimSpace(spec.AgentStateDir); v != "" {
		merged[KeyAgentStateDir] = v
	}
	if spec.DispatchID > 0 {
		merged[KeyDispatchID] = strconv.FormatInt(spec.DispatchID, 10)
	}
	if v := strings.TrimSpace(spec.LeaseSecret); v != "" {
		merged[KeyHookLeaseSecret] = v
	}
	if v := strings.TrimSpace(spec.LeaseKeyID); v != "" {
		merged[KeyHookLeaseKeyID] = v
	}
	if v := strings.TrimSpace(spec.AgentToken); v != "" {
		merged[KeyAgentToken] = v
	}
	return sortedEnvSlice(merged)
}

// ParseHookEnv reads hook IPC variables using lookup (defaults to os.LookupEnv).
func ParseHookEnv(lookup LookupFunc) HookSpec {
	lookup = defaultLookup(lookup)
	var spec HookSpec
	if v, ok := lookup(KeyPort); ok {
		spec.Port = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyAgentStateDir); ok {
		spec.AgentStateDir = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyDispatchID); ok {
		if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil && id > 0 {
			spec.DispatchID = id
		}
	}
	if v, ok := lookup(KeyHookLeaseSecret); ok {
		spec.LeaseSecret = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyHookLeaseKeyID); ok {
		spec.LeaseKeyID = strings.TrimSpace(v)
	}
	if v, ok := lookup(KeyAgentToken); ok {
		spec.AgentToken = strings.TrimSpace(v)
	}
	return spec
}

// GitSpec defines options for spawning isolated git subprocesses.
type GitSpec struct {
	IsolatedConfig bool
	AskpassUser    string
	AskpassToken   string
	Extra          map[string]string
}

// BuildGitEnv constructs a clean, deterministic environment for git subprocesses.
func BuildGitEnv(spec GitSpec, lookup LookupFunc) []string {
	lookup = defaultLookup(lookup)
	merged := make(map[string]string, len(hostAllowlistGit)+10)
	for _, k := range hostAllowlistGit {
		if v, ok := lookup(k); ok && v != "" {
			merged[k] = v
		}
	}
	merged["LC_ALL"] = "C"
	merged["GIT_TERMINAL_PROMPT"] = "0"
	if spec.IsolatedConfig {
		merged["GIT_NO_LAZY_FETCH"] = "1"
		merged["GIT_NO_REPLACE_OBJECTS"] = "1"
		merged["GIT_OPTIONAL_LOCKS"] = "0"
		merged["GIT_CONFIG_GLOBAL"] = "/dev/null"
		merged["GIT_CONFIG_NOSYSTEM"] = "1"
	}
	if v := strings.TrimSpace(spec.AskpassUser); v != "" {
		merged[KeyGitAskpassUser] = v
	}
	if v := strings.TrimSpace(spec.AskpassToken); v != "" {
		merged[KeyGitAskpassToken] = v
	}
	for k, v := range spec.Extra {
		key := strings.TrimSpace(k)
		if key == "" || IsForbiddenKey(key) {
			continue
		}
		merged[key] = v
	}
	return sortedEnvSlice(merged)
}

// EvalTestSpec defines the IPC variables passed to regression test runners in internal/eval.
type EvalTestSpec struct {
	TestFile    string
	TestName    string
	TestPattern string
	JUnitXML    string
}

// BuildEvalTestEnv returns a copy of baseEnv sanitized of forbidden keys with EvalTestSpec applied.
func BuildEvalTestEnv(spec EvalTestSpec, baseEnv []string) []string {
	extra := make(map[string]string, 4)
	if v := strings.TrimSpace(spec.TestFile); v != "" {
		extra[KeyTestFile] = v
	}
	if v := strings.TrimSpace(spec.TestName); v != "" {
		extra[KeyTestName] = v
	}
	if v := strings.TrimSpace(spec.TestPattern); v != "" {
		extra[KeyTestPattern] = v
	}
	if v := strings.TrimSpace(spec.JUnitXML); v != "" {
		extra[KeyJUnitXML] = v
	}
	return SanitizeChildEnv(baseEnv, extra)
}

// SanitizeChildEnv filters forbidden operator secret keys out of baseEnv and merges extra
// (also rejecting forbidden keys in extra), returning a sorted KEY=VALUE slice.
func SanitizeChildEnv(baseEnv []string, extra map[string]string) []string {
	merged := make(map[string]string, len(baseEnv)+len(extra))
	for _, entry := range baseEnv {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		key := strings.TrimSpace(k)
		if key == "" || IsForbiddenKey(key) {
			continue
		}
		merged[key] = v
	}
	for k, v := range extra {
		key := strings.TrimSpace(k)
		if key == "" || IsForbiddenKey(key) {
			continue
		}
		merged[key] = v
	}
	return sortedEnvSlice(merged)
}

func isTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
