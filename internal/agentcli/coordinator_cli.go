package agentcli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
)

func init() {
	passthroughCommandHelp["intake"] = `Использование:
  vrn agent intake list [-status STATUS] [-limit N]
  vrn agent intake show <ID>

Read-only доступ агента к санитизированным публичным IntakeBrief (Контур 1).
Приватные задания (confidentiality=private) сервером не возвращаются.

Подкоманды:
  list               Список публичных заданий intake (опционально -status, -limit)
  show <ID>          Показать одно публичное задание intake и его IntakeBrief`

	passthroughCommandHelp["fleet"] = `Использование:
  vrn agent fleet status
  vrn agent fleet logs <DISPATCH_ID> [-tail N]

Read-only доступ агента к статусу воркеров координатора и хвосту санитизированных логов.

Подкоманды:
  status             Показать статус флота воркеров, очередь диспатчей и waiting
  logs <ID>          Показать хвост логов диспатча ID (опционально -tail N)`

	for _, cmd := range []string{"intake", "fleet"} {
		if !slices.Contains(publicAgentCommands, cmd) {
			publicAgentCommands = append(publicAgentCommands, cmd)
		}
	}
}

func runCoordinatorAgentCLI(ctx context.Context, cmd string, fullArgs, rest []string, pretty bool, out io.Writer) error {
	port, err := parseGlobalAgentPort(fullArgs, cmd)
	if err != nil {
		return err
	}
	c := local(port)
	defer c.http.CloseIdleConnections()

	var res object
	switch cmd {
	case "intake":
		res, err = c.intakeCommand(ctx, rest)
	case "fleet":
		res, err = c.fleetCommand(ctx, rest)
	default:
		err = errors.New(usage)
	}
	rc := &cliContext{ctx: ctx, out: out, pretty: pretty, client: c}
	return rc.writeJSON(res, err)
}

func parseGlobalAgentPort(args []string, cmd string) (int, error) {
	port := 8791
	if envPort := strings.TrimSpace(os.Getenv("VRN_PORT")); envPort != "" {
		p, err := strconv.Atoi(envPort)
		if err != nil || p < 1 || p > 65535 {
			return 0, errors.New(usage)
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
				return 0, errors.New(usage)
			}
			i++
			p, err := strconv.Atoi(strings.TrimSpace(args[i]))
			if err != nil || p < 1 || p > 65535 {
				return 0, errors.New(usage)
			}
			port = p
		case strings.HasPrefix(arg, "-port=") || strings.HasPrefix(arg, "--port="):
			_, val, _ := strings.Cut(arg, "=")
			p, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || p < 1 || p > 65535 {
				return 0, errors.New(usage)
			}
			port = p
		}
	}
	return port, nil
}

func (c client) intakeCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду intake: list или show <ID>")
	}
	sub, tail := args[0], args[1:]
	switch sub {
	case "list":
		f := flags("intake list")
		status := f.String("status", "", "")
		limit := f.Int("limit", 0, "")
		if err := f.Parse(normalizeLegacySubFlags(tail)); err != nil || f.NArg() != 0 {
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
		if err := c.request(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "show":
		id, err := parseSinglePositiveID("intake show", tail, nil)
		if err != nil {
			return nil, errors.New("использование: vrn agent intake show <ID>")
		}
		var out object
		if err := c.request(ctx, http.MethodGet, fmt.Sprintf("/api/agent/coordinator/intake/%d", id), nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("неизвестная подкоманда intake %q (доступны только read-only: list, show)", sub)
	}
}

func (c client) fleetCommand(ctx context.Context, args []string) (object, error) {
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
		if err := c.request(ctx, http.MethodGet, "/api/agent/coordinator/fleet/status", nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "logs":
		tailLines := 0
		id, err := parseSinglePositiveID("fleet logs", tail, &tailLines)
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
		if err := c.request(ctx, http.MethodGet, path, nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	default:
		return nil, fmt.Errorf("неизвестная подкоманда fleet %q (доступны только read-only: status, logs)", sub)
	}
}

func normalizeLegacySubFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for _, a := range args {
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			out = append(out, a[1:])
		} else {
			out = append(out, a)
		}
	}
	return out
}

func parseSinglePositiveID(name string, args []string, tailOut *int) (int64, error) {
	f := flags(name)
	idFlag := f.Int64("id", 0, "")
	var tailFlag *int
	if tailOut != nil {
		tailFlag = f.Int("tail", 0, "")
	}
	var pos []string
	norm := normalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		if arg == "-id" || (tailOut != nil && arg == "-tail") {
			if i+1 >= len(norm) {
				return 0, errors.New("missing flag value")
			}
			if err := f.Parse(norm[i : i+2]); err != nil {
				return 0, err
			}
			i++
			continue
		}
		if strings.HasPrefix(arg, "-id=") || (tailOut != nil && strings.HasPrefix(arg, "-tail=")) {
			if err := f.Parse([]string{arg}); err != nil {
				return 0, err
			}
			continue
		}
		if strings.HasPrefix(arg, "-") {
			return 0, fmt.Errorf("unknown flag %s", arg)
		}
		pos = append(pos, arg)
	}
	if tailOut != nil && tailFlag != nil {
		*tailOut = *tailFlag
	}
	if *idFlag > 0 && len(pos) == 0 {
		return *idFlag, nil
	}
	if *idFlag == 0 && len(pos) == 1 {
		id, err := strconv.ParseInt(strings.TrimSpace(pos[0]), 10, 64)
		if err == nil && id > 0 {
			return id, nil
		}
	}
	return 0, errors.New("invalid id")
}
