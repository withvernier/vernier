package main

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"

	"vernier/internal/agentcli/deskclient"
	"vernier/internal/vernieruri"
)

const openURITestProject = "22222222-2222-4222-8222-222222222222"
const openURITestInstance = "s-11111111-1111-4111-8111-111111111111"

func TestOpenURIResolve(t *testing.T) {
	profiles := deskclient.CLIConfig{
		CurrentProfile: "remote",
		Profiles: map[string]deskclient.ProfileConfig{
			"remote":            {URL: "https://desk.example.org/tools/vrn", Project: "payments"},
			"other":             {URL: "https://other.example.org:8443/desk/p/shipping"},
			openURITestInstance: {URL: "https://stable.example.org/proxy"},
		},
	}
	loadConfig := func() (deskclient.CLIConfig, error) { return profiles, nil }
	livePorts := func() []deskclient.RuntimePortRecord {
		return []deskclient.RuntimePortRecord{
			{ProjectID: openURITestProject, ProjectSlug: "team/payments", Port: 9123, RepoHash: strings.Repeat("a", 64)},
			{ProjectID: "different", ProjectSlug: "other", Port: 9124},
		}
	}
	loopback := "http://127.0.0.1:9123/p/" + openURITestProject
	remote := "https://desk.example.org/tools/vrn/p/payments"
	pin := strings.Repeat("a", 40)
	cases := []struct {
		name, input string
		opts        deskclient.TargetOptions
		target      string
		uri, anchor string
	}{
		{name: "local task", input: "vernier://local/id/" + openURITestProject + "/-/tasks/1079", target: loopback + "/#task-1079"},
		{
			name: "canonical stable instance", input: "vernier://" + openURITestInstance + "/id/" + openURITestProject + "/-/letters/1262",
			target: "https://stable.example.org/proxy/p/" + openURITestProject + "/#msg-1262",
		},
		{name: "local namespace", input: "vernier://local/team/payments/-/letters/1262", target: loopback + "/#msg-1262"},
		{name: "registered DNS and proxy path", input: "VERNIER://DESK.EXAMPLE.ORG:443/this/-/requests/42", target: remote + "/#review-42"},
		{name: "non-active profile with explicit port", input: "vernier://other.example.org:8443/-/tasks/4", target: "https://other.example.org:8443/desk/p/shipping/#task-4"},
		{name: "bound self", input: "vernier://self/this/-/tasks/1079", target: remote + "/#task-1079"},
		{name: "prefixed task", input: "vernier://self/this/-/tasks/VRN-1079", target: remote + "/api/tasks/VRN-1079"},
		{
			name: "pinned document", input: "vernier://self/this/-/repos/docs/files/a%20b.md?at=" + pin + "&tier=l2#intro",
			target: remote + "/api/knowledge/doc", anchor: "intro",
			uri: "vernier://self/this/-/repos/docs/files/a%20b.md?at=" + pin + "&tier=l2",
		},
		{
			name: "named knowledge source", input: "vernier://self/-/knowledge/sources/manuals/docs/%d1%82.md#heading",
			target: remote + "/api/rag/read", anchor: "heading",
			uri: "vernier://self/-/knowledge/sources/manuals/docs/%D1%82.md",
		},
		{
			name: "resources alias", input: "VERNIER://RESOURCES/git/local-repo/docs/a.md",
			target: remote + "/api/knowledge/doc", uri: "vernier://resources/git/local-repo/docs/a.md",
		},
		{
			name: "viking alias", input: "viking://resources/local/docs/a.md", opts: deskclient.TargetOptions{Project: openURITestProject},
			target: loopback + "/api/knowledge/doc", uri: "vernier://resources/local/docs/a.md",
		},
		{
			name: "rag alias", input: "RAG://manuals/docs/a.md#heading", target: remote + "/api/rag/read",
			uri: "rag://manuals/docs/a.md", anchor: "heading",
		},
		{name: "legacy task", input: "vernier://task/42?project=" + strings.Repeat("a", 64), target: loopback + "/#task-42"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := openURIURL(tc.input, tc.opts, loadConfig, livePorts)
			if err != nil {
				t.Fatal(err)
			}
			if tc.uri != "" {
				target, err := url.Parse(got)
				if err != nil {
					t.Fatal(err)
				}
				if gotURI := target.Query().Get("uri"); gotURI != tc.uri || target.Fragment != tc.anchor {
					t.Fatalf("URI %q, anchor %q, want %q and %q", gotURI, target.Fragment, tc.uri, tc.anchor)
				}
				target.RawQuery, target.Fragment, target.RawFragment = "", "", ""
				got = target.String()
			}
			if got != tc.target {
				t.Fatalf("URL = %q, want %q", got, tc.target)
			}
		})
	}
}

func TestOpenURIRejectsUnsafeTargets(t *testing.T) {
	loadConfig := func() (deskclient.CLIConfig, error) {
		return deskclient.CLIConfig{Profiles: map[string]deskclient.ProfileConfig{
			"remote":    {URL: "https://desk.example.org/proxy"},
			"duplicate": {URL: "https://desk.example.org:443/other-proxy"},
			"insecure":  {URL: "http://insecure.example.org"},
		}}, nil
	}
	livePorts := func() []deskclient.RuntimePortRecord {
		t.Fatal("URI unexpectedly consulted local discovery")
		return nil
	}
	cases := []struct {
		name, input string
		opts        deskclient.TargetOptions
		want        vernieruri.Code
	}{
		{name: "unknown DNS", input: "vernier://unregistered.example.org/team/project/-/tasks/1", want: vernieruri.InstanceUnknown},
		{name: "port mismatch", input: "vernier://desk.example.org:8443/this/-/tasks/1", want: vernieruri.InstanceUnknown},
		{name: "duplicate origin", input: "vernier://desk.example.org/project/-/tasks/1", want: vernieruri.InstanceUnknown},
		{name: "HTTP profile", input: "vernier://insecure.example.org/project/-/tasks/1", want: vernieruri.InstanceUnknown},
		{name: "unknown stable instance", input: "vernier://" + openURITestInstance + "/id/" + openURITestProject + "/-/letters/1", want: vernieruri.InstanceUnknown},
		{name: "unknown channel", input: "vernier://c-726bd2aa5ae7017bd0ad69d09e783167/-/results/QA-17/revisions/3", want: vernieruri.InstanceUnknown},
		{name: "legacy result without connection", input: "vernier://results/QA-17/revisions/3", want: vernieruri.InstanceUnknown},
		{name: "channel scope mixing", input: "vernier://c-726bd2aa5ae7017bd0ad69d09e783167/project/-/results/QA-17", want: vernieruri.InvalidURI},
		{name: "userinfo", input: "vernier://user@desk.example.org/project/-/tasks/1", want: vernieruri.InvalidURI},
		{name: "malformed v3 with legacy authority", input: "vernier://resources/local/-/files/a.md", want: vernieruri.InvalidURI},
		{name: "escaped marker", input: "vernier://resources/local/%2D/files/a.md", want: vernieruri.InvalidURI},
		{name: "double encoding", input: "vernier://self/this/-/files/a%252Fb", want: vernieruri.InvalidURI},
		{name: "traversal", input: "viking://resources/git/repo/%2e%2e/a.md", want: vernieruri.InvalidURI},
		{name: "action link", input: "vernier://auth-callback?code=private&state=secret", want: vernieruri.InvalidURI},
		{
			name: "unbound project", input: "vernier://self/this/-/letters/1",
			opts: deskclient.TargetOptions{Server: "https://desk.example.org", ServerExplicit: true}, want: vernieruri.ContextRequired,
		},
		{
			name: "conflicting selected project", input: "vernier://self/project/-/letters/1",
			opts: deskclient.TargetOptions{Server: "https://desk.example.org", Project: "other"}, want: vernieruri.ResourceNotFound,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := openURIURL(tc.input, tc.opts, loadConfig, livePorts)
			if got != "" || !errors.Is(err, tc.want) {
				t.Fatalf("got URL %q and error %v, want %v", got, err, tc.want)
			}
		})
	}
}

func TestOpenURILocalRequiresMatchingRegistration(t *testing.T) {
	input := "vernier://local/id/" + openURITestProject + "/-/tasks/1"
	loadConfig := func() (deskclient.CLIConfig, error) {
		t.Fatal("local URI unexpectedly consulted remote profiles")
		return deskclient.CLIConfig{}, nil
	}
	livePorts := func() []deskclient.RuntimePortRecord {
		return []deskclient.RuntimePortRecord{
			{ProjectID: openURITestProject, Port: 9123},
			{ProjectID: "other", Port: 9124},
			{Port: 9125},
		}
	}
	for _, port := range []int{9124, 9125, 9126} {
		opts := deskclient.TargetOptions{Port: port, PortExplicit: true}
		got, err := openURIURL(input, opts, loadConfig, livePorts)
		if got != "" || !errors.Is(err, vernieruri.ContextRequired) {
			t.Fatalf("port %d returned URL %q and error %v", port, got, err)
		}
	}
}

func TestOpenURICLI(t *testing.T) {
	t.Setenv("VRN_PORT", "8791")
	t.Setenv("VRN_PROFILE", "")
	t.Setenv("VRN_PROJECT", "")
	t.Setenv("VRN_REPO", "")
	t.Setenv("VRN_CONFIG_DIR", t.TempDir())
	var opened []string
	original := openURIBrowserURLFn
	openURIBrowserURLFn = func(_ context.Context, address string) error {
		opened = append(opened, address)
		return nil
	}
	t.Cleanup(func() { openURIBrowserURLFn = original })

	var out, errOut bytes.Buffer
	run := func(args ...string) error {
		out.Reset()
		errOut.Reset()
		args = append([]string{"--server=https://desk.example.org/proxy", "--project=payments", "open"}, args...)
		return runWithProgram(t.Context(), "vrn", args, strings.NewReader(""), &out, &errOut)
	}
	want := "https://desk.example.org/proxy/p/payments/#msg-7"
	if err := run("--print", "vernier://self/this/-/letters/7"); err != nil || out.String() != want+"\n" || len(opened) != 0 {
		t.Fatalf("print returned %q, %v, browser calls %v", out.String(), err, opened)
	}
	if err := run("vernier://unregistered.example.org/this/-/letters/7"); !errors.Is(err, vernieruri.InstanceUnknown) ||
		out.Len() != 0 || errOut.Len() != 0 || len(opened) != 0 {
		t.Fatalf("unknown authority returned %q, stderr %q, %v, browser calls %v", &out, &errOut, err, opened)
	}
	if err := run("vernier://self/this/-/letters/7"); err != nil || out.String() != want+"\n" || len(opened) != 1 || opened[0] != want {
		t.Fatalf("open returned %q, %v, browser calls %v", out.String(), err, opened)
	}
}
