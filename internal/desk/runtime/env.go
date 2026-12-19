// Package runtime provides runner environment and log handling without a Desk session.
package runtime

import (
	"net"
	"os"
	"strconv"
	"strings"
)

// RunnerEnv builds a child environment using only the allowed host variables.
// The caller supplies the Desk address and its fallback port.
func RunnerEnv(taskKey, part string, runID int64, holder, host, defaultPort string) []string {
	safeKeys := []string{"PATH", "HOME", "USER", "TMPDIR", "TERM", "LANG", "LC_ALL"}
	env := make([]string, 0, len(safeKeys)+6)
	for _, k := range safeKeys {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	_, port, err := net.SplitHostPort(strings.TrimSpace(host))
	if err != nil || port == "" {
		port = defaultPort
	}
	return append(env,
		"VRN_AGENT_MODE=1",
		"VRN_TASK="+taskKey,
		"VRN_PART="+part,
		"VRN_RUN="+strconv.FormatInt(runID, 10),
		"VRN_HOLDER="+holder,
		"VRN_PORT="+port,
	)
}
