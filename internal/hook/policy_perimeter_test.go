package hook

import "testing"

type perimeterCase struct {
	name         string
	command      string
	workDir      string
	boundRoot    string
	allowedPaths []string
	wantAllowed  bool
	wantRule     string
}

func runPerimeterCases(t *testing.T, cases []perimeterCase) {
	t.Helper()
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

func TestEvaluatePreToolPolicyDirTrackingAndBoundRoot(t *testing.T) {
	runPerimeterCases(t, []perimeterCase{
		{"cd into subdir blocks root filename", `cd internal && echo '// x' > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd into subdir without workDir tracks relative dir", `cd internal && echo '// x' > allowed.go`, "", "", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd escaping workspace blocks write", `cd ../outside && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd into allowed subdir permits nested target", `cd web && echo ok >> src/App.tsx`, "/repo", "/repo", []string{"web/src/App.tsx"}, true, RuleAllow},
		{"subdir workDir resolves against boundRoot", `echo ok >> src/App.tsx`, "/repo/web", "/repo", []string{"web/src/App.tsx"}, true, RuleAllow},
		{"subdir workDir blocks root-only allowed filename", `echo ok >> allowed.go`, "/repo/web", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"subdir workDir cd up to boundRoot allows root target", `cd .. && echo ok >> allowed.go`, "/repo/web", "/repo", []string{"allowed.go"}, true, RuleAllow},
		{"pushd tracks subdir and blocks out-of-scope write", `pushd internal && echo x > allowed.go && popd`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"pushd then popd restores original dir", `pushd internal && git status && popd && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, true, RuleAllow},
		{"subshell cd does not leak to following command", `(cd internal && git status) && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, true, RuleAllow},
		{"subshell cd applies inside subshell", `(cd internal && echo x > allowed.go)`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd into openspec triggers protected contract denial", `cd openspec && echo x > architecture.yaml`, "/repo", "/repo", []string{"allowed.go"}, false, RuleProtectedContractPath},
		{"git -C subdir tracks target relative to subdir", `git -C internal restore allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd to home marks dir unknown fail-closed", `cd ~ && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
		{"cd with dynamic env var marks dir unknown", `cd $TARGET && echo x > allowed.go`, "/repo", "/repo", []string{"allowed.go"}, false, RuleWriteScopeDenied},
	})
}

func TestEvaluatePreToolPolicyOpaqueInterpreters(t *testing.T) {
	runPerimeterCases(t, []perimeterCase{
		{"python3 open write outside scope denied", `python3 -c "open('internal/b.go','w').write('x')"`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"python3 open write inside scope allowed", `python3 -c "open('internal/a.go','w').write('x')"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"python3 pathlib write_text outside scope denied", `python3 -c "from pathlib import Path; Path('internal/b.go').write_text('x')"`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"python3 dynamic write target denied fail-closed", `python3 -c "p='internal/b.go'; open(p,'w').write('x')"`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"python3 os.chdir plus write denied fail-closed", `python3 -c "import os; os.chdir('internal'); open('a.go','w').write('x')"`, "/repo", "/repo", []string{"a.go"}, false, RuleWriteScopeDenied},
		{"python3 read-only json script allowed", `python3 -c "import json, sys; print(json.load(sys.stdin)['key'])"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"python3 read-only open outside scope allowed", `python3 -c "import json; print(json.load(open('package.json'))['version'])"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"python3 stdout write allowed", `python3 -c "import sys; sys.stdout.write('ok\n')"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"cd plus python3 write resolves relative to cd dir", `cd internal && python3 -c "open('b.go','w').write('x')"`, "/repo", "/repo", []string{"b.go"}, false, RuleWriteScopeDenied},
		{"node writeFileSync outside scope denied", `node -e "require('fs').writeFileSync('internal/b.go', 'x')"`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"node writeFileSync inside scope with dotted content allowed", `node -e "require('fs').writeFileSync('internal/a.go', 'package a // foo.bar')"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"node read-only readFileSync allowed", `node -e "console.log(require('fs').readFileSync('package.json','utf8'))"`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"awk redirect outside scope denied", `awk 'BEGIN{print "x" > "internal/b.go"}'`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"awk read-only allowed", `awk '{print $1}' internal/b.go`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"perl in-place edit outside scope denied", `perl -pi -e 's/a/b/' internal/b.go`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"perl inline open write outside scope denied", `perl -e 'open(F, ">internal/b.go"); print F "x"'`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"ruby File.write outside scope denied", `ruby -e 'File.write("internal/b.go", "x")'`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
	})
}

func TestEvaluatePreToolPolicyOpaquePatchesShellAndScopeCase(t *testing.T) {
	runPerimeterCases(t, []perimeterCase{
		{"sh -c wrapping python3 write outside scope denied", `sh -c "python3 -c \"open('internal/b.go','w').write('x')\""`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"sh -s stdin execution denied", `echo "echo x > internal/b.go" | sh -s`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"repo shell script stays allowed", `sh scripts/check-quality.sh --base main --skip-sync`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"git apply denied with narrow scope", `git apply /tmp/b.patch`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"git apply --check allowed as read-only", `git apply --check /tmp/b.patch`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"patch without explicit file target denied", `patch -p1 < /tmp/b.patch`, "/repo", "/repo", []string{"internal/a.go"}, false, RuleWriteScopeDenied},
		{"patch targeting in-scope file allowed", `patch internal/a.go < /tmp/a.patch`, "/repo", "/repo", []string{"internal/a.go"}, true, RuleAllow},
		{"case mismatch denied in pathAllowedByScope", `echo x > internal/foo.go`, "/repo", "/repo", []string{"internal/Foo.go"}, false, RuleWriteScopeDenied},
		{"exact case match allowed in pathAllowedByScope", `echo x > internal/Foo.go`, "/repo", "/repo", []string{"internal/Foo.go"}, true, RuleAllow},
		{"leading dot-slash normalized in shell target", `echo x > ./pkg/a.go`, "/repo", "/repo", []string{"pkg/a.go"}, true, RuleAllow},
	})
}
