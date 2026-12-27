package processenv

import (
	"slices"
	"strings"
	"testing"
)

func mapLookup(m map[string]string) LookupFunc {
	return func(key string) (string, bool) {
		v, ok := m[key]
		return v, ok
	}
}

func envSliceToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, entry := range env {
		if k, v, ok := strings.Cut(entry, "="); ok {
			m[k] = v
		}
	}
	return m
}

func TestRegistryAndPredicates(t *testing.T) {
	t.Parallel()
	specs := SpecRegistry()
	if len(specs) == 0 {
		t.Fatal("expected non-empty IPC spec registry")
	}
	keys := AllIPCKeys()
	if !slices.IsSorted(keys) {
		t.Fatalf("AllIPCKeys must be sorted: %v", keys)
	}
	if len(keys) != len(specs) {
		t.Fatalf("keys len %d != specs len %d", len(keys), len(specs))
	}
	for _, k := range []string{KeyPort, KeyDispatchID, KeyAgentStateDir, KeyHookLeaseSecret, KeyPluginID, KeySecretsFD, KeyTestFile} {
		if !IsIPCKey(k) {
			t.Errorf("expected %q to be registered IPC key", k)
		}
		if _, ok := LookupKeySpec(k); !ok {
			t.Errorf("expected LookupKeySpec(%q) to succeed", k)
		}
	}
	if IsIPCKey("VRN_UNKNOWN_KEY") {
		t.Error("unexpected IsIPCKey(VRN_UNKNOWN_KEY) == true")
	}
	for _, forbidden := range []string{"VRN_OPERATOR_TOKEN", "VRN_MASTER_KEY", "DATABASE_URL", "VRN_DATABASE_URL", "VRN_SESSION_SECRET"} {
		if !IsForbiddenKey(forbidden) {
			t.Errorf("expected %q to be forbidden", forbidden)
		}
	}
	if IsForbiddenKey("PATH") {
		t.Error("PATH must not be forbidden")
	}
}

func TestBuildAndParseRunnerEnv(t *testing.T) {
	t.Parallel()
	hostEnv := map[string]string{
		"PATH":               "/usr/bin:/bin",
		"HOME":               "/home/dev",
		"LANG":               "en_US.UTF-8",
		"VRN_OPERATOR_TOKEN": "super-secret-operator",
		"VRN_MASTER_KEY":     "master-key-secret",
		"DATABASE_URL":       "postgres://u:p@host/db",
	}
	built := BuildRunnerEnv(RunnerSpec{
		Host:            "127.0.0.1:8793",
		DefaultPort:     "8791",
		AgentMode:       true,
		AgentStateDir:   "/tmp/agent-state",
		DispatchID:      42,
		TaskKey:         "VRN-1302",
		Part:            "R2",
		RunID:           2484,
		Holder:          "worker-1",
		CoordinatorRole: "chief",
		ChiefEphemeral:  true,
		Extra: map[string]string{
			"CUSTOM_SAFE":        "ok",
			"VRN_OPERATOR_TOKEN": "must-be-dropped",
			"VRN_MASTER_KEY":     "must-be-dropped",
		},
	}, mapLookup(hostEnv))

	if !slices.IsSorted(built) {
		t.Fatalf("expected sorted env slice, got %v", built)
	}
	envMap := envSliceToMap(built)
	if envMap["PATH"] != "/usr/bin:/bin" || envMap["CUSTOM_SAFE"] != "ok" {
		t.Fatalf("missing expected safe vars: %v", envMap)
	}
	for _, leaked := range []string{"VRN_OPERATOR_TOKEN", "VRN_MASTER_KEY", "DATABASE_URL"} {
		if _, ok := envMap[leaked]; ok {
			t.Fatalf("secret %q leaked into runner env", leaked)
		}
	}

	parsed := ParseRunnerEnv(mapLookup(envMap))
	if parsed.Port != "8793" || !parsed.AgentMode || parsed.AgentStateDir != "/tmp/agent-state" ||
		parsed.DispatchID != 42 || parsed.TaskKey != "VRN-1302" || parsed.Part != "R2" ||
		parsed.RunID != 2484 || parsed.Holder != "worker-1" || parsed.CoordinatorRole != "chief" || !parsed.ChiefEphemeral {
		t.Fatalf("unexpected parsed RunnerSpec: %+v", parsed)
	}
}

func TestBuildAndParsePluginEnvZeroTrust(t *testing.T) {
	t.Parallel()
	hostEnv := map[string]string{
		"PATH":               "/usr/bin",
		"HOME":               "/Users/operator",
		"TMPDIR":             "/var/tmp",
		"TZ":                 "UTC",
		"VRN_OPERATOR_TOKEN": "secret",
		"VRN_MASTER_KEY":     "secret",
		"OPENAI_API_KEY":     "sk-secret",
	}
	built := BuildPluginEnv(PluginSpec{
		PluginID:        "jira-sync",
		ProtocolVersion: 1,
		ScratchDir:      "/tmp/plugin-scratch",
		HasSecretsFD3:   true,
	}, mapLookup(hostEnv))

	envMap := envSliceToMap(built)
	if envMap["HOME"] != "/tmp/plugin-scratch" || envMap["TMPDIR"] != "/tmp/plugin-scratch" {
		t.Fatalf("plugin HOME/TMPDIR must be pinned to scratchDir: %v", envMap)
	}
	if envMap["PATH"] != "/usr/bin" || envMap["TZ"] != "UTC" {
		t.Fatalf("allowlisted host vars missing: %v", envMap)
	}
	for _, leaked := range []string{"VRN_OPERATOR_TOKEN", "VRN_MASTER_KEY", "OPENAI_API_KEY"} {
		if _, ok := envMap[leaked]; ok {
			t.Fatalf("secret %q leaked into plugin env", leaked)
		}
	}
	parsed := ParsePluginEnv(mapLookup(envMap))
	if parsed.PluginID != "jira-sync" || parsed.ProtocolVersion != 1 || !parsed.HasSecretsFD3 {
		t.Fatalf("unexpected parsed PluginSpec: %+v", parsed)
	}
}

func TestBuildAndParseHookGitEvalEnv(t *testing.T) {
	t.Parallel()
	host := mapLookup(map[string]string{"PATH": "/bin", "HOME": "/home/u", "VRN_MASTER_KEY": "secret"})

	hookEnv := envSliceToMap(BuildHookEnv(HookSpec{
		Port:          "8791",
		AgentStateDir: "/tmp/state",
		DispatchID:    99,
		LeaseSecret:   "lease-sec",
		LeaseKeyID:    "kid-1",
		AgentToken:    "tok-1",
	}, host))
	if _, leaked := hookEnv["VRN_MASTER_KEY"]; leaked {
		t.Fatal("VRN_MASTER_KEY leaked into hook env")
	}
	parsedHook := ParseHookEnv(mapLookup(hookEnv))
	if parsedHook.Port != "8791" || parsedHook.DispatchID != 99 || parsedHook.LeaseSecret != "lease-sec" || parsedHook.LeaseKeyID != "kid-1" || parsedHook.AgentToken != "tok-1" {
		t.Fatalf("unexpected parsed HookSpec: %+v", parsedHook)
	}

	gitEnv := envSliceToMap(BuildGitEnv(GitSpec{
		IsolatedConfig: true,
		AskpassUser:    "bot",
		AskpassToken:   "ghp_test",
		Extra:          map[string]string{"VRN_SESSION_SECRET": "drop"},
	}, host))
	if gitEnv["LC_ALL"] != "C" || gitEnv["GIT_TERMINAL_PROMPT"] != "0" || gitEnv["GIT_CONFIG_GLOBAL"] != "/dev/null" || gitEnv[KeyGitAskpassUser] != "bot" {
		t.Fatalf("unexpected git env: %v", gitEnv)
	}
	if _, leaked := gitEnv["VRN_SESSION_SECRET"]; leaked {
		t.Fatal("VRN_SESSION_SECRET leaked into git env")
	}

	evalEnv := envSliceToMap(BuildEvalTestEnv(EvalTestSpec{
		TestFile:    "foo_test.go",
		TestName:    "TestFoo",
		TestPattern: "^TestFoo$",
		JUnitXML:    "/tmp/out.xml",
	}, []string{"PATH=/bin", "VRN_OPERATOR_TOKEN=drop", "DATABASE_URL=postgres://u:p@h/db"}))
	if evalEnv[KeyTestFile] != "foo_test.go" || evalEnv[KeyJUnitXML] != "/tmp/out.xml" {
		t.Fatalf("missing eval test vars: %v", evalEnv)
	}
	if _, leaked := evalEnv["VRN_OPERATOR_TOKEN"]; leaked {
		t.Fatal("VRN_OPERATOR_TOKEN leaked into eval env")
	}
	if _, leaked := evalEnv["DATABASE_URL"]; leaked {
		t.Fatal("DATABASE_URL leaked into eval env")
	}
}
