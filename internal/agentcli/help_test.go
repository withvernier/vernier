package agentcli

import (
	"bytes"
	"context"
	"reflect"
	"strings"
	"testing"
)

func TestSplitCommandFlagsAndArgsRemoteFlags(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCmd    string
		wantRest   []string
		wantPretty bool
	}{
		{
			name:     "double-dash server before setup",
			args:     []string{"--server", "https://desk.example.com", "setup"},
			wantCmd:  "setup",
			wantRest: []string{},
		},
		{
			name:     "single-dash server before setup",
			args:     []string{"-server", "https://desk.example.com", "setup", "--force"},
			wantCmd:  "setup",
			wantRest: []string{"--force"},
		},
		{
			name:     "remote-profile and token before logout",
			args:     []string{"--remote-profile", "prod", "--token", "xxx", "logout"},
			wantCmd:  "logout",
			wantRest: []string{},
		},
		{
			name:     "server equals form before search",
			args:     []string{"--server=https://desk.example.com", "search", "vrn-1"},
			wantCmd:  "search",
			wantRest: []string{"vrn-1"},
		},
		{
			name:       "all value flags separate forms with pretty",
			args:       []string{"-port", "8793", "-lang", "en", "-server", "https://host", "-project", "p1", "-remote-project", "rp1", "-token", "tok", "-ca-cert", "/tmp/ca.pem", "-profile", "dev", "-remote-profile", "prod", "--pretty", "brief", "--json"},
			wantCmd:    "brief",
			wantRest:   []string{"--json"},
			wantPretty: true,
		},
		{
			name:     "all value flags equals forms",
			args:     []string{"--port=8793", "--lang=ru", "--server=https://host", "--project=p1", "--remote-project=rp1", "--token=tok", "--ca-cert=/tmp/ca.pem", "--profile=dev", "--remote-profile=prod", "login"},
			wantCmd:  "login",
			wantRest: []string{},
		},
		{
			name:     "single-dash equals forms",
			args:     []string{"-server=https://host", "-remote-project=rp1", "-ca-cert=/tmp/ca.pem", "-remote-profile=prod", "demo"},
			wantCmd:  "demo",
			wantRest: []string{},
		},
		{
			name:     "dangling value flag does not panic",
			args:     []string{"--server"},
			wantCmd:  "",
			wantRest: nil,
		},
		{
			name:     "terminator stops scanning",
			args:     []string{"--server", "https://host", "--", "setup"},
			wantCmd:  "",
			wantRest: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cmd, rest, pretty := splitCommandFlagsAndArgs(tc.args)
			if cmd != tc.wantCmd {
				t.Fatalf("cmd = %q, want %q", cmd, tc.wantCmd)
			}
			if !reflect.DeepEqual(rest, tc.wantRest) {
				t.Fatalf("rest = %#v, want %#v", rest, tc.wantRest)
			}
			if pretty != tc.wantPretty {
				t.Fatalf("pretty = %v, want %v", pretty, tc.wantPretty)
			}
		})
	}
}

func TestOperatorOnlyCommandsIncludeAuthAndDemo(t *testing.T) {
	for _, cmd := range []string{"login", "logout", "demo", "setup"} {
		if !operatorOnlyCommands[cmd] {
			t.Errorf("operatorOnlyCommands[%q] = false, want true", cmd)
		}
	}
}

func TestRunAgentRejectsOperatorCommandsWithRemoteFlags(t *testing.T) {
	cases := [][]string{
		{"agent", "login"},
		{"agent", "logout"},
		{"agent", "demo"},
		{"agent", "setup"},
		{"agent", "--server", "https://desk.example.com", "setup"},
		{"agent", "--remote-profile", "prod", "--token", "xxx", "logout"},
		{"agent", "--server=https://desk.example.com", "login"},
	}

	for _, args := range cases {
		var out bytes.Buffer
		err := RunAgent(context.Background(), "vrn", args, strings.NewReader(""), &out)
		if err == nil {
			t.Fatalf("RunAgent(%v) = nil, want operator-only error", args)
		}
		if !strings.Contains(err.Error(), "vrn "+args[len(args)-1]) {
			t.Fatalf("RunAgent(%v) error = %q, want mention of operator command %q", args, err.Error(), "vrn "+args[len(args)-1])
		}
	}
}

func TestRunAgentPassthroughHelpWithRemoteFlags(t *testing.T) {
	var out bytes.Buffer
	err := RunAgent(context.Background(), "vrn", []string{"agent", "--server", "https://desk.example.com", "proposal", "--help"}, strings.NewReader(""), &out)
	if err != nil {
		t.Fatalf("RunAgent passthrough help returned error: %v", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Fatalf("expected non-empty passthrough help output")
	}
}
