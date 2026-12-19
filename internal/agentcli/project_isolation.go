package agentcli

import "vernier/internal/agentcli/deskclient"

var ErrProjectIsolationMismatch = deskclient.ErrProjectIsolationMismatch
var lookupLivePortFn deskclient.PortLookup = deskclient.LookupLiveRepoPort

func CanonicalGitRepoRoot(dir string) (string, bool) { return deskclient.CanonicalGitRepoRoot(dir) }

func RepoRootHash(root string) string { return deskclient.RepoRootHash(root) }

func LookupLiveRepoPort(dir string) (int, bool) { return deskclient.LookupLiveRepoPort(dir) }

func ResolveAutoClientPort(cwd string, explicitPort int, portExplicit bool) int {
	return lookupLivePortFn.ResolveAutoClientPort(cwd, explicitPort, portExplicit)
}
