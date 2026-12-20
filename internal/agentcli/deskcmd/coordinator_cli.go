package deskcmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"vernier/internal/agentcli/deskclient"
)

func RunCoordinatorAgentCLI(ctx context.Context, cmd string, fullArgs, rest []string, pretty bool, out io.Writer) error {
	port, err := parseGlobalAgentPort(fullArgs, cmd)
	if err != nil {
		return err
	}
	c := deskclient.Local(port)
	defer c.HTTP.CloseIdleConnections()

	var res object
	switch cmd {
	case "intake":
		res, err = intakeCommand(c, ctx, rest)
	case "fleet":
		res, err = fleetCommand(c, ctx, rest)
	default:
		err = errors.New(deskclient.UsageText)
	}
	rc := &Context{Ctx: ctx, Out: out, Pretty: pretty, Client: &c}
	return rc.WriteJSON(res, err)
}

func parseGlobalAgentPort(args []string, cmd string) (int, error) {
	port := 8791
	if envPort := strings.TrimSpace(os.Getenv("VRN_PORT")); envPort != "" {
		p, err := strconv.Atoi(envPort)
		if err != nil || p < 1 || p > 65535 {
			return 0, errors.New(deskclient.UsageText)
		}
		port = p
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == cmd || arg == "--" {
			break
		}
		switch {
		case arg == "-port" || arg == "--port":
			if i+1 >= len(args) {
				return 0, errors.New(deskclient.UsageText)
			}
			i++
			p, err := strconv.Atoi(strings.TrimSpace(args[i]))
			if err != nil || p < 1 || p > 65535 {
				return 0, errors.New(deskclient.UsageText)
			}
			port = p
		case strings.HasPrefix(arg, "-port=") || strings.HasPrefix(arg, "--port="):
			_, val, _ := strings.Cut(arg, "=")
			p, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || p < 1 || p > 65535 {
				return 0, errors.New(deskclient.UsageText)
			}
			port = p
		}
	}
	return port, nil
}

func intakeCommand(c deskclient.Client, ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду intake: list или show <ID>")
	}
	sub, tail := args[0], args[1:]
	switch sub {
	case "list":
		f := deskclient.Flags("intake list")
		status := f.String("status", "", "")
		limit := f.Int("limit", 0, "")
		if err := f.Parse(deskclient.NormalizeLegacySubFlags(tail)); err != nil || f.NArg() != 0 {
			return nil, errors.New("использование: vrn agent intake list [-status STATUS] [-limit N]")
		}
		if *limit < 0 {
			return nil, errors.New("значение -limit должно быть >= 0")
		}
		q := url.Values{}
		if s := strings.TrimSpace(*status); s != "" {
			q.Set("status", s)
		}
		if *limit > 0 {
			q.Set("limit", strconv.Itoa(*limit))
		}
		path := "/api/agent/coordinator/intake"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		var out object
		if err := c.Request(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "show":
		id, err := deskclient.ParseSinglePositiveID("intake show", tail, nil)
		if err != nil {
			return nil, errors.New("использование: vrn agent intake show <ID>")
		}
		var out object
		if err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/agent/coordinator/intake/%d", id), nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("неизвестная подкоманда intake %q (доступны только read-only: list, show)", sub)
	}
}

func fleetCommand(c deskclient.Client, ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду fleet: status или logs <DISPATCH_ID>")
	}
	sub, tail := args[0], args[1:]
	switch sub {
	case "status":
		if len(tail) != 0 {
			return nil, errors.New("использование: vrn agent fleet status")
		}
		var out object
		if err := c.Request(ctx, http.MethodGet, "/api/agent/coordinator/fleet/status", nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "logs":
		tailLines := 0
		id, err := deskclient.ParseSinglePositiveID("fleet logs", tail, &tailLines)
		if err != nil {
			return nil, errors.New("использование: vrn agent fleet logs <DISPATCH_ID> [-tail N]")
		}
		if tailLines < 0 {
			return nil, errors.New("значение -tail должно быть >= 0")
		}
		path := fmt.Sprintf("/api/agent/coordinator/fleet/logs/%d", id)
		if tailLines > 0 {
			path += "?tail=" + strconv.Itoa(tailLines)
		}
		var out object
		if err := c.Request(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("неизвестная подкоманда fleet %q (доступны только read-only: status, logs)", sub)
	}
}
