package main

import (
	"fmt"
	"strings"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
)

// LoginCmd authenticates the CLI against a remote vrn-desk server and stores credentials.
type LoginCmd struct {
	JSON bool `name:"json" help:"Вывести результат входа в формате JSON."`
}

func (c *LoginCmd) Run(env *ctxRunEnv) error {
	return agentcli.RunLogin(env.ctx, agentcli.LoginOptions{
		Server:  env.rawServer,
		Project: env.rawProject,
		Token:   env.rawToken,
		CACert:  env.rawCACert,
		Profile: env.rawProfile,
		JSON:    c.JSON,
	}, env.in, env.out, env.errOut)
}

// LogoutCmd removes stored credentials for a remote vrn-desk server.
type LogoutCmd struct {
	JSON bool `name:"json" help:"Вывести результат выхода в формате JSON."`
}

func (c *LogoutCmd) Run(env *ctxRunEnv) error {
	return agentcli.RunLogoutContext(env.ctx, agentcli.LogoutOptions{
		Server:  env.rawServer,
		Profile: env.rawProfile,
		JSON:    c.JSON,
	}, env.out)
}

func (env *ctxRunEnv) baseURL() string {
	if env != nil && strings.TrimSpace(env.target.BaseURL) != "" {
		return strings.TrimRight(env.target.BaseURL, "/")
	}
	return deskclient.LocalBaseURL(env.port)
}

func (env *ctxRunEnv) deskClient(actor string) (deskclient.Client, error) {
	if env.target.Remote {
		return deskclient.NewRemoteClient(deskclient.RemoteConfig{
			ServerURL: env.target.BaseURL,
			Project:   env.target.ProjectID,
			Token:     env.target.Token,
			CACert:    env.target.CACert,
			Actor:     actor,
		})
	}
	c := deskclient.NewLocalClient(env.port, actor, env.portExplicit || env.target.PortPinned)
	if env.target.Token != "" {
		c.Bearer = env.target.Token
	}
	return c, nil
}

func hasNamedFlag(args []string, name string) bool {
	short := "-" + name
	long := "--" + name
	shortEq := short + "="
	longEq := long + "="
	for _, a := range args {
		if a == "--" {
			return false
		}
		if a == short || a == long || strings.HasPrefix(a, shortEq) || strings.HasPrefix(a, longEq) {
			return true
		}
	}
	return false
}

func hasLeadingNamedFlag(args []string, name string) bool {
	short := "-" + name
	long := "--" + name
	shortEq := short + "="
	longEq := long + "="
	expectValue := false
	for _, a := range args {
		if expectValue {
			expectValue = false
			continue
		}
		if a == "--" || !strings.HasPrefix(a, "-") {
			return false
		}
		if a == short || a == long || strings.HasPrefix(a, shortEq) || strings.HasPrefix(a, longEq) {
			return true
		}
		if !strings.Contains(a, "=") && a != "--pretty" && a != "-pretty" {
			expectValue = true
		}
	}
	return false
}

func appendForwardedRemoteFlags(dst []string, env *ctxRunEnv, agentArgs []string) []string {
	if env.rawServer != "" && !hasNamedFlag(agentArgs, "server") {
		dst = append(dst, "--server="+env.rawServer)
	}
	if env.rawProject != "" && !hasNamedFlag(agentArgs, "project") && !hasNamedFlag(agentArgs, "remote-project") {
		dst = append(dst, "--remote-project="+env.rawProject)
	}
	if env.rawToken != "" && !hasNamedFlag(agentArgs, "token") {
		dst = append(dst, "--token="+env.rawToken)
	}
	if env.rawCACert != "" && !hasNamedFlag(agentArgs, "ca-cert") {
		dst = append(dst, "--ca-cert="+env.rawCACert)
	}
	if env.rawProfile != "" && !hasLeadingNamedFlag(agentArgs, "profile") && !hasNamedFlag(agentArgs, "remote-profile") {
		dst = append(dst, "--remote-profile="+env.rawProfile)
	}
	return dst
}

func isRootValueFlag(arg string) (canonical string, hasEq bool, ok bool) {
	flags := []string{"port", "lang", "server", "project", "token", "ca-cert", "profile"}
	for _, name := range flags {
		if arg == "-"+name || arg == "--"+name {
			return "--" + name, false, true
		}
		if strings.HasPrefix(arg, "-"+name+"=") {
			return "--" + arg[1:], true, true
		}
		if strings.HasPrefix(arg, "--"+name+"=") {
			return arg, true, true
		}
	}
	return "", false, false
}

func formatRemoteDeskUnsupported(subcmd string) error {
	return fmt.Errorf("команда vrn desk %s доступна только для локального сервера (для проверки удалённого используйте vrn desk status)", subcmd)
}
