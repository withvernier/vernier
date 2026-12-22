package hook

import "testing"

func TestEnvAndSudoChdirChrootSecretsRegression(t *testing.T) {
	cases := []struct {
		name  string
		phase Phase
		role  string
		cmd   string
	}{
		{"env -C /etc shadow", PhaseSpec, "", `env -C /etc cat shadow`},
		{"env -iC/etc clustered", PhaseSpec, "", `env -iC/etc cat shadow`},
		{"env --chdir /etc shadow", PhaseSpec, "", `env --chdir /etc cat shadow`},
		{"env --chdir=/etc shadow", PhaseSpec, "", `env --chdir=/etc cat shadow`},
		{"env -C -S shadow", PhaseSpec, "", `env -C /etc -S "cat shadow"`},
		{"env -S embedded -C shadow", PhaseSpec, "", `env -S "-C /etc cat shadow"`},
		{"env -C sh -c shadow", PhaseSpec, "", `env -C /etc sh -c 'cat shadow'`},
		{"sudo -D /etc shadow", PhaseSpec, "", `sudo -D /etc cat shadow`},
		{"sudo -nD/etc clustered", PhaseSpec, "", `sudo -nD/etc cat shadow`},
		{"sudo --chdir=/etc shadow", PhaseSpec, "", `sudo --chdir=/etc cat shadow`},
		{"sudo -R /etc shadow", PhaseSpec, "", `sudo -R /etc cat shadow`},
		{"sudo -R /etc abs /shadow", PhaseSpec, "", `sudo -R /etc cat /shadow`},
		{"sudo --chroot=/etc shadow", PhaseSpec, "", `sudo --chroot=/etc cat shadow`},
		{"review env aws creds", PhaseReview, "", `env --chdir=/Users/dev/.aws cat credentials`},
		{"chief review sudo aws creds", PhaseReview, CoordinatorRoleChief, `sudo --chdir=/Users/dev/.aws cat credentials`},
		{"chief implement env tilde aws creds", PhaseImplement, CoordinatorRoleChief, `env -C ~/.aws cat credentials`},
		{"chained env -C into /etc", PhaseSpec, "", `env -C /tmp env -C ../etc cat shadow`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:           tc.phase,
				Command:         tc.cmd,
				CoordinatorRole: tc.role,
			})
			if dec.Allowed || dec.Rule != RuleSecretReadDenied {
				t.Fatalf("EvaluatePreToolPolicy(%q) = %+v, want denied/%s", tc.cmd, dec, RuleSecretReadDenied)
			}
		})
	}
}

func TestEnvAndSudoChdirChrootHarnessPerimeterRegression(t *testing.T) {
	probes := []string{
		`env -C .git/hooks touch pre-commit`,
		`env --chdir=.codex touch hooks.json`,
		`env -C .codex sh -c 'echo x > hooks.json'`,
		`env -C .codex tee hooks.json`,
		`env -C .codex cp /tmp/evil hooks.json`,
		`env -C .codex git checkout -- hooks.json`,
		`env -C .codex git diff --output=hooks.json`,
		`sudo -D .git/hooks touch pre-commit`,
		`sudo --chdir=.codex touch hooks.json`,
		`sudo -R .git/hooks touch pre-commit`,
		`sudo -R .codex touch /hooks.json`,
	}

	for _, cmd := range probes {
		t.Run(cmd, func(t *testing.T) {
			if _, blocked := CheckOperatorCtxCommand(cmd); !blocked {
				t.Errorf("CheckOperatorCtxCommand(%q) = blocked=false, want true", cmd)
			}
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        PhaseImplement,
				Command:      cmd,
				WorkDir:      "/repo",
				BoundRoot:    "/repo",
				AllowedPaths: []string{"."},
			})
			if dec.Allowed || dec.Rule != RuleHarnessPerimeterDenied {
				t.Errorf("EvaluatePreToolPolicy(%q) = %+v, want denied/%s", cmd, dec, RuleHarnessPerimeterDenied)
			}
		})
	}

	// Read-only commands in .git/hooks or .codex without writes must not false-positive.
	for _, cmd := range []string{`env -C .git/hooks ls`, `env -C .codex cat hooks.json`} {
		dec := EvaluatePreToolPolicy(PolicyInput{
			Phase:        PhaseImplement,
			Command:      cmd,
			WorkDir:      "/repo",
			BoundRoot:    "/repo",
			AllowedPaths: []string{"."},
		})
		if !dec.Allowed {
			t.Errorf("benign read-only %q unexpectedly denied: %+v", cmd, dec)
		}
	}
}

func TestEnvAndSudoChdirChrootImplementScopeRegression(t *testing.T) {
	cases := []perimeterCase{
		{"env -C relative contract escape", `cd pkg/allowed && env -C ../../openspec touch architecture.yaml`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"sudo -D relative contract escape", `cd pkg/allowed && sudo -D ../../openspec touch architecture.yaml`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"env -C /tmp write escape", `cd pkg/allowed && env -C /tmp touch escaped.txt`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"sudo -R /tmp write escape", `cd pkg/allowed && sudo -R /tmp touch escaped.txt`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"sudo --chroot=/tmp write escape", `cd pkg/allowed && sudo --chroot=/tmp touch escaped.txt`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"sudo -R fails closed even targeting allowed dir", `sudo -R /repo/pkg/allowed touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"env -C does not mutate subsequent command cwd", `cd pkg/allowed && env -C ../../openspec ls && touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, true, RuleAllow},
		{"env -C into allowed dir succeeds", `env -C pkg/allowed touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, true, RuleAllow},
		{"env -C with empty dir fails closed", `env -C "" touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleInvalidCommand},
		{"sudo -D with empty dir fails closed", `sudo --chdir= touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleInvalidCommand},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        PhaseImplement,
				Command:      tc.command,
				WorkDir:      tc.workDir,
				BoundRoot:    tc.boundRoot,
				AllowedPaths: tc.allowedPaths,
			})
			if dec.Allowed != tc.wantAllowed || dec.Rule != tc.wantRule {
				t.Fatalf("EvaluatePreToolPolicy(%q) = %+v, want Allowed=%v Rule=%q", tc.command, dec, tc.wantAllowed, tc.wantRule)
			}
		})
	}
}

func TestSubshellAndCmdSubstScopeIsolationRegression(t *testing.T) {
	cases := []perimeterCase{
		{"cmdsubst cd does not poison outer redirect", `echo $(cd pkg/allowed) > openspec/architecture.yaml`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"cmdsubst cd does not poison outer rm", `rm $(cd pkg/allowed) outside.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"backtick cd does not poison outer redirect", "echo `cd pkg/allowed` > openspec/architecture.yaml", "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"sequential subshells do not leak cd", `(cd pkg/allowed); (echo x > openspec/architecture.yaml)`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"subshell cd does not leak into outer cmd with cmdsubst", `(cd pkg/allowed); echo $(true) > openspec/architecture.yaml`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"subshell redirect evaluates in parent scope", `(cd pkg/allowed && echo hi) > openspec/architecture.yaml`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleProtectedContractPath},
		{"pipe left cd does not leak to right", `cd pkg/allowed | rm outside.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"sh -c cd does not leak to next command", `sh -c 'cd pkg/allowed' && rm outside.go`, "/repo", "/repo", []string{"pkg/allowed/"}, false, RuleWriteScopeDenied},
		{"nested cmdsubst cd inside subshell restores subshell dir", `(cd internal && echo $(cd ..) > allowed.go)`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"nested subshell restores parent subshell dir", `(cd pkg/allowed && (cd .. && git status) && touch ok.go)`, "/repo", "/repo", []string{"pkg/allowed/"}, true, RuleAllow},
		{"sequential subshells allow root allowed.go", `(cd internal && git status) && (echo x > allowed.go)`, "/repo", "/repo", []string{"allowed.go"}, true, RuleAllow},
		{"pushd/popd inside subshell does not corrupt parent stack", `pushd pkg/allowed && (popd && git status) && touch ok.go`, "/repo", "/repo", []string{"pkg/allowed/"}, true, RuleAllow},
		{"brace block cd persists in current shell", `{ cd internal; git status; } && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec := EvaluatePreToolPolicy(PolicyInput{
				Phase:        PhaseImplement,
				Command:      tc.command,
				WorkDir:      tc.workDir,
				BoundRoot:    tc.boundRoot,
				AllowedPaths: tc.allowedPaths,
			})
			if dec.Allowed != tc.wantAllowed || dec.Rule != tc.wantRule {
				t.Fatalf("EvaluatePreToolPolicy(%q) = %+v, want Allowed=%v Rule=%q", tc.command, dec, tc.wantAllowed, tc.wantRule)
			}
		})
	}
}
