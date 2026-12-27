package hook

import (
	"strings"
	"testing"
)

func TestEvaluatePreToolPolicyKubectlReadOnlyAllowed(t *testing.T) {
	allowed := []struct {
		name    string
		command string
	}{
		{"get pods default", `kubectl get pods`},
		{"get pods namespace short", `kubectl -n app get pods -o wide`},
		{"get pods namespace attached", `kubectl -napp get pods`},
		{"get pods all namespaces", `kubectl get pods -A --sort-by=.status.startTime`},
		{"get pods context and selector", `kubectl --context=staging -n app get pods -l app=worker --no-headers`},
		{"get deploy json piped", `kubectl get deploy/worker -n app -o json | jq '.spec.replicas'`},
		{"get configmap", `kubectl get cm app-config -n app -o yaml`},
		{"get pod named with secret substring", `kubectl get pod my-secret-service -n app`},
		{"describe pod", `kubectl describe pod worker-0 -n app`},
		{"describe deployment", `kubectl -n app describe deploy/worker`},
		{"logs with tail and since", `kubectl logs worker-0 -n app -c main --tail=200 --since=15m --timestamps`},
		{"logs previous container", `kubectl logs worker-0 -n app -p --tail=50`},
		{"top pods", `kubectl top pods -n app --containers`},
		{"top nodes", `kubectl top nodes`},
		{"events", `kubectl events -n app --types=Warning`},
		{"cluster-info", `kubectl cluster-info`},
		{"version", `kubectl version`},
		{"api-resources", `kubectl api-resources --namespaced=true`},
		{"api-versions", `kubectl api-versions`},
		{"explain", `kubectl explain pod.spec.containers`},
		{"config current-context", `kubectl config current-context`},
		{"config get-contexts", `kubectl config get-contexts`},
		{"config get-clusters", `kubectl config get-clusters`},
		{"config get-namespaces", `kubectl config get-namespaces`},
		{"auth can-i", `kubectl auth can-i get pods -n app`},
		{"auth whoami", `kubectl auth whoami`},
	}

	for _, phase := range []Phase{PhaseSpec, PhaseReview} {
		for _, tc := range allowed {
			t.Run(string(phase)+"/"+tc.name, func(t *testing.T) {
				dec := EvaluatePreToolPolicy(PolicyInput{
					Phase:   phase,
					Command: tc.command,
				})
				if !dec.Allowed || dec.Rule != RuleAllow {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) = %+v, want Allowed=true Rule=%q",
						phase, tc.command, dec, RuleAllow)
				}
			})
		}
	}

	// Verify Chief coordinator role allows read-only kubectl as well.
	for _, tc := range []string{
		`kubectl get pods -n app`,
		`kubectl logs worker-0 -n app --tail=100`,
		`kubectl top pods -n app`,
		`kubectl config current-context`,
	} {
		dec := EvaluatePreToolPolicy(PolicyInput{
			Phase:           PhaseImplement,
			CoordinatorRole: CoordinatorRoleChief,
			Command:         tc,
		})
		if !dec.Allowed || dec.Rule != RuleAllow {
			t.Fatalf("Chief EvaluatePreToolPolicy(%q) = %+v, want Allowed=true", tc, dec)
		}
	}
}

func TestEvaluatePreToolPolicyKubectlReadOnlyDenied(t *testing.T) {
	denied := []struct {
		name           string
		command        string
		wantRule       string
		wantReasonPart string
	}{
		{"missing subcommand", `kubectl`, RulePhaseReadOnly, `missing subcommand`},
		{"apply", `kubectl apply -f deploy.yaml`, RulePhaseReadOnly, `apply`},
		{"delete pod", `kubectl delete pod worker-0 -n app`, RulePhaseReadOnly, `delete`},
		{"patch deploy", `kubectl patch deploy worker -p '{}'`, RulePhaseReadOnly, `patch`},
		{"edit deploy", `kubectl edit deploy worker`, RulePhaseReadOnly, `edit`},
		{"exec", `kubectl exec -it worker-0 -- sh`, RulePhaseReadOnly, `exec`},
		{"cp", `kubectl cp worker-0:/etc/hosts ./hosts`, RulePhaseReadOnly, `cp`},
		{"port-forward", `kubectl port-forward pod/worker-0 8080:8080`, RulePhaseReadOnly, `port-forward`},
		{"proxy", `kubectl proxy --port=8001`, RulePhaseReadOnly, `proxy`},
		{"scale", `kubectl scale deploy/worker --replicas=5`, RulePhaseReadOnly, `scale`},
		{"rollout restart", `kubectl rollout restart deploy/worker`, RulePhaseReadOnly, `rollout`},
		{"drain", `kubectl drain node-1`, RulePhaseReadOnly, `drain`},
		{"run pod", `kubectl run tmp --image=alpine`, RulePhaseReadOnly, `run`},
		{"get secret", `kubectl get secret db-creds -n app`, RulePhaseReadOnly, `secrets`},
		{"get secrets", `kubectl get secrets -n app`, RulePhaseReadOnly, `secrets`},
		{"get secret slash", `kubectl get secret/db-creds -n app`, RulePhaseReadOnly, `secrets`},
		{"get secrets dotted", `kubectl get secrets.v1 -n app`, RulePhaseReadOnly, `secrets`},
		{"get comma list with secret", `kubectl get pods,secrets -n app`, RulePhaseReadOnly, `secrets`},
		{"describe secret", `kubectl describe secret db-creds -n app`, RulePhaseReadOnly, `secrets`},
		{"config view leaks creds", `kubectl config view`, RulePhaseReadOnly, `view`},
		{"config use-context mutates", `kubectl config use-context prod`, RulePhaseReadOnly, `use-context`},
		{"config set-context mutates", `kubectl config set-context --current --namespace=app`, RulePhaseReadOnly, `set-context`},
		{"cluster-info dump", `kubectl cluster-info dump`, RulePhaseReadOnly, `dump`},
		{"top invalid target", `kubectl top secrets`, RulePhaseReadOnly, `secrets`},
		{"auth reconcile", `kubectl auth reconcile`, RulePhaseReadOnly, `reconcile`},
		{"auth reconcile with filename", `kubectl auth reconcile -f rbac.yaml`, RulePhaseReadOnly, `-f`},
		{"global kubeconfig override", `kubectl --kubeconfig=/tmp/evil get pods`, RulePhaseReadOnly, `--kubeconfig`},
		{"subcmd kubeconfig override", `kubectl get pods --kubeconfig=/tmp/evil`, RulePhaseReadOnly, `--kubeconfig`},
		{"token override", `kubectl --token=abc get pods`, RulePhaseReadOnly, `--token`},
		{"server ssrf override", `kubectl --server=https://evil.invalid get pods`, RulePhaseReadOnly, `--server`},
		{"short server override", `kubectl -s https://evil.invalid get pods`, RulePhaseReadOnly, `-s`},
		{"impersonate as", `kubectl auth can-i get pods --as=system:admin`, RulePhaseReadOnly, `--as`},
		{"raw endpoint", `kubectl get --raw=/api/v1/secrets`, RulePhaseReadOnly, `--raw`},
		{"filename short", `kubectl get -f manifest.yaml`, RulePhaseReadOnly, `-f`},
		{"filename long", `kubectl get --filename=manifest.yaml`, RulePhaseReadOnly, `--filename`},
		{"kustomize", `kubectl get -k ./overlay`, RulePhaseReadOnly, `-k`},
		{"logs follow short", `kubectl logs worker-0 -f`, RulePhaseReadOnly, `-f`},
		{"logs follow long", `kubectl logs worker-0 --follow`, RulePhaseReadOnly, `--follow`},
		{"get watch short", `kubectl get pods -w`, RulePhaseReadOnly, `-w`},
		{"get watch clustered", `kubectl get pods -Aw`, RulePhaseReadOnly, `-Aw`},
		{"get watch long", `kubectl get pods --watch`, RulePhaseReadOnly, `--watch`},
		{"cache-dir write", `kubectl get pods --cache-dir=/tmp/kcache`, RulePhaseReadOnly, `--cache-dir`},
		{"log-file write", `kubectl get pods --log-file=/tmp/k.log`, RulePhaseReadOnly, `--log-file`},
		{"go-template-file read", `kubectl get pods -o go-template-file=/etc/passwd`, RulePhaseReadOnly, `go-template-file`},
		{"custom-columns-file read", `kubectl get pods --output=custom-columns-file=/etc/passwd`, RulePhaseReadOnly, `custom-columns-file`},
		{"attached output template file", `kubectl get pods -ogo-template-file=/etc/passwd`, RulePhaseReadOnly, `go-template-file`},
		{"unknown global flag smuggling", `kubectl --unknown-flag get delete pod worker-0`, RulePhaseReadOnly, `--unknown-flag`},
		{"output redirect", `kubectl get pods > /tmp/pods.txt`, RulePhaseReadOnly, `output redirection`},
		{"sensitive file kubeconfig arg", `kubectl get pods --kubeconfig ~/.kube/config`, RuleSecretReadDenied, `kube`},
	}

	for _, phase := range []Phase{PhaseSpec, PhaseReview} {
		for _, tc := range denied {
			t.Run(string(phase)+"/"+tc.name, func(t *testing.T) {
				dec := EvaluatePreToolPolicy(PolicyInput{
					Phase:   phase,
					Command: tc.command,
				})
				if dec.Allowed || dec.Rule != tc.wantRule {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) = %+v, want Allowed=false Rule=%q",
						phase, tc.command, dec, tc.wantRule)
				}
				if tc.wantReasonPart != "" && !strings.Contains(dec.Reason, tc.wantReasonPart) {
					t.Fatalf("EvaluatePreToolPolicy(%s, %q) reason=%q, want substring %q",
						phase, tc.command, dec.Reason, tc.wantReasonPart)
				}
			})
		}
	}

	// Verify Chief coordinator role blocks mutating/secret kubectl commands.
	for _, tc := range []string{
		`kubectl delete pod worker-0`,
		`kubectl get secrets -n app`,
		`kubectl config view`,
		`kubectl exec worker-0 -- sh`,
	} {
		dec := EvaluatePreToolPolicy(PolicyInput{
			Phase:           PhaseImplement,
			CoordinatorRole: CoordinatorRoleChief,
			Command:         tc,
		})
		if dec.Allowed || dec.Rule != RuleChiefReadOnly {
			t.Fatalf("Chief EvaluatePreToolPolicy(%q) = %+v, want Allowed=false Rule=%q", tc, dec, RuleChiefReadOnly)
		}
	}
}
