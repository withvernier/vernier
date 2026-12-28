package hook

import (
	"fmt"
	"strings"
)

var (
	kubectlGlobalValueFlags = map[string]bool{
		"-n": true, "--namespace": true,
		"--context": true, "--cluster": true, "--user": true,
		"-v": true, "--v": true, "--vmodule": true,
		"--request-timeout": true,
	}

	kubectlGlobalBoolFlags = map[string]bool{
		"-A": true, "--all-namespaces": true,
		"--warnings-as-errors": true, "--match-server-version": true,
		"--disable-compression": true,
	}

	kubectlDeniedFlags = map[string]bool{
		"--kubeconfig":               true,
		"--token":                    true,
		"--password":                 true,
		"--username":                 true,
		"--client-certificate":       true,
		"--client-key":               true,
		"--certificate-authority":    true,
		"--tls-server-name":          true,
		"--insecure-skip-tls-verify": true,
		"-s":                         true,
		"--server":                   true,
		"--as":                       true,
		"--as-group":                 true,
		"--as-uid":                   true,
		"--raw":                      true,
		"--cache-dir":                true,
		"--log-file":                 true,
		"--log-dir":                  true,
		"--log-file-max-size":        true,
		"--profile":                  true,
		"--profile-output":           true,
		"-f":                         true,
		"--filename":                 true,
		"--follow":                   true,
		"-k":                         true,
		"--kustomize":                true,
		"-w":                         true,
		"--watch":                    true,
		"--watch-only":               true,
	}

	kubectlSubcmdValueFlags = map[string]bool{
		"-n": true, "--namespace": true,
		"--context": true, "--cluster": true, "--user": true,
		"-v": true, "--v": true, "--vmodule": true,
		"--request-timeout": true,
		"-l": true, "--selector": true,
		"--field-selector": true, "--sort-by": true,
		"-o": true, "--output": true,
		"--chunk-size": true, "--subresource": true,
		"-L": true, "--label-columns": true,
		"-c": true, "--container": true,
		"--tail": true, "--since": true, "--since-time": true,
		"--limit-bytes": true, "--max-log-requests": true,
		"--pod-running-timeout": true, "--for": true, "--types": true,
		"--api-version": true, "--api-group": true, "--categories": true,
		"--verbs": true,
	}

	kubectlAllowedSubcommands = map[string]bool{
		"get": true, "describe": true, "logs": true, "top": true,
		"events": true, "explain": true, "api-resources": true,
		"api-versions": true, "version": true, "cluster-info": true,
		"config": true, "auth": true,
	}

	kubectlShortValuePrefixes = []string{"-n", "-c", "-l", "-o", "-v", "-L"}
)

func isReadOnlyKubectl(args []string) (bool, string) {
	sub, rest, ok, reason := parseKubectlSubcommand(args)
	if !ok {
		return false, reason
	}
	if !kubectlAllowedSubcommands[sub] {
		return false, fmt.Sprintf("kubectl subcommand %q is not in read-only allowlist", sub)
	}
	pos, ok, reason := scanKubectlSubcommandArgs(rest)
	if !ok {
		return false, reason
	}
	return validateKubectlSubcommand(sub, pos)
}

func parseKubectlSubcommand(args []string) (string, []string, bool, string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 >= len(args) {
				return "", nil, false, "kubectl missing subcommand"
			}
			return strings.ToLower(args[i+1]), args[i+2:], true, ""
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			return strings.ToLower(a), args[i+1:], true, ""
		}
		if ok, reason := checkKubectlFlagAllowed(a); !ok {
			return "", nil, false, reason
		}
		flagName, _, hasEq := splitKubectlFlag(a)
		if kubectlGlobalBoolFlags[flagName] {
			continue
		}
		if kubectlGlobalValueFlags[flagName] {
			if !hasEq {
				if i+1 >= len(args) {
					return "", nil, false, fmt.Sprintf("kubectl flag %q missing value", flagName)
				}
				i++
			}
			continue
		}
		return "", nil, false, fmt.Sprintf("kubectl global flag %q is not in read-only allowlist", a)
	}
	return "", nil, false, "kubectl missing subcommand"
}

func scanKubectlSubcommandArgs(args []string) ([]string, bool, string) {
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !endOpts && a == "--" {
			endOpts = true
			continue
		}
		if endOpts || !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		if ok, reason := checkKubectlFlagAllowed(a); !ok {
			return nil, false, reason
		}
		flagName, flagVal, hasEq := splitKubectlFlag(a)
		if flagName == "-o" || flagName == "--output" {
			val := flagVal
			if !hasEq {
				if i+1 >= len(args) {
					return nil, false, fmt.Sprintf("kubectl flag %q missing value", flagName)
				}
				i++
				val = args[i]
			}
			if isKubectlFileOutputFormat(val) {
				return nil, false, fmt.Sprintf("kubectl output format %q reads local template files", val)
			}
			continue
		}
		if kubectlSubcmdValueFlags[flagName] && !hasEq {
			if i+1 >= len(args) {
				return nil, false, fmt.Sprintf("kubectl flag %q missing value", flagName)
			}
			i++
		}
	}
	return pos, true, ""
}

func validateKubectlSubcommand(sub string, pos []string) (bool, string) {
	switch sub {
	case "get", "describe":
		if len(pos) == 0 {
			return false, fmt.Sprintf("kubectl %s requires a resource argument", sub)
		}
		for _, tok := range pos {
			if hasKubectlSecretResource(tok) {
				return false, fmt.Sprintf("kubectl %s cannot access Kubernetes secrets (%q)", sub, tok)
			}
		}
		return true, ""
	case "logs":
		if len(pos) == 0 {
			return false, "kubectl logs requires a target pod or resource"
		}
		return true, ""
	case "top":
		if len(pos) == 0 {
			return false, "kubectl top requires subcommand (pod/node)"
		}
		switch strings.ToLower(pos[0]) {
		case "pod", "pods", "po", "node", "nodes", "no":
			return true, ""
		default:
			return false, fmt.Sprintf("kubectl top target %q is not in read-only allowlist", pos[0])
		}
	case "events", "explain", "api-resources", "api-versions", "version":
		return true, ""
	case "cluster-info":
		if len(pos) > 0 {
			return false, fmt.Sprintf("kubectl cluster-info subcommand %q is not allowed in read-only mode", pos[0])
		}
		return true, ""
	case "config":
		if len(pos) == 0 {
			return false, "kubectl config requires a read-only subcommand"
		}
		switch strings.ToLower(pos[0]) {
		case "current-context", "get-contexts", "get-clusters", "get-namespaces":
			return true, ""
		default:
			return false, fmt.Sprintf("kubectl config subcommand %q is not in read-only allowlist", pos[0])
		}
	case "auth":
		if len(pos) == 0 {
			return false, "kubectl auth requires a read-only subcommand"
		}
		switch strings.ToLower(pos[0]) {
		case "can-i", "whoami":
			return true, ""
		default:
			return false, fmt.Sprintf("kubectl auth subcommand %q is not in read-only allowlist", pos[0])
		}
	default:
		return false, fmt.Sprintf("kubectl subcommand %q is not in read-only allowlist", sub)
	}
}

func splitKubectlFlag(arg string) (flagName, val string, hasVal bool) {
	if !strings.HasPrefix(arg, "--") && len(arg) > 2 {
		for _, pref := range kubectlShortValuePrefixes {
			if strings.HasPrefix(arg, pref) {
				v := strings.TrimPrefix(arg[len(pref):], "=")
				return pref, v, true
			}
		}
	}
	if name, v, eq := strings.Cut(arg, "="); eq {
		return name, v, true
	}
	return arg, "", false
}

func checkKubectlFlagAllowed(arg string) (bool, string) {
	flagName, _, _ := splitKubectlFlag(arg)
	lower := strings.ToLower(flagName)
	if kubectlDeniedFlags[flagName] || kubectlDeniedFlags[lower] {
		return false, fmt.Sprintf("kubectl flag %q is not allowed in read-only mode", arg)
	}
	if !strings.HasPrefix(arg, "--") && len(arg) > 2 {
		for _, pref := range kubectlShortValuePrefixes {
			if strings.HasPrefix(arg, pref) {
				return true, ""
			}
		}
		if strings.ContainsAny(arg[1:], "fksw") {
			return false, fmt.Sprintf("kubectl flag %q is not allowed in read-only mode", arg)
		}
	}
	return true, ""
}

func isKubectlFileOutputFormat(val string) bool {
	lower := strings.ToLower(strings.TrimSpace(val))
	return strings.HasPrefix(lower, "go-template-file") || strings.HasPrefix(lower, "custom-columns-file")
}

func hasKubectlSecretResource(token string) bool {
	for part := range strings.SplitSeq(token, ",") {
		res := strings.TrimSpace(part)
		if res == "" {
			continue
		}
		if beforeSlash, _, ok := strings.Cut(res, "/"); ok {
			res = beforeSlash
		}
		if beforeDot, _, ok := strings.Cut(res, "."); ok {
			res = beforeDot
		}
		switch strings.ToLower(res) {
		case "secret", "secrets":
			return true
		}
	}
	return false
}
