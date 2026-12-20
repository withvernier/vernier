package deskcmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"vernier/internal/agentcli/deskclient"
)

func resolvePositiveID(idFlag int64, idArg string, usageMsg string) (int64, error) {
	idArg = strings.TrimSpace(idArg)
	if idFlag > 0 && idArg == "" {
		return idFlag, nil
	}
	if idFlag == 0 && idArg != "" {
		id, err := strconv.ParseInt(idArg, 10, 64)
		if err == nil && id > 0 {
			return id, nil
		}
	}
	return 0, errors.New(usageMsg)
}

func RunIntakeList(c deskclient.Client, ctx context.Context, status string, limit int) (object, error) {
	if limit < 0 {
		return nil, errors.New("значение -limit должно быть >= 0")
	}
	q := url.Values{}
	if s := strings.TrimSpace(status); s != "" {
		q.Set("status", s)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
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
}

func RunIntakeShow(c deskclient.Client, ctx context.Context, idFlag int64, idArg string) (object, error) {
	id, err := resolvePositiveID(idFlag, idArg, "использование: vrn agent intake show <ID>")
	if err != nil {
		return nil, err
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/agent/coordinator/intake/%d", id), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunFleetStatus(c deskclient.Client, ctx context.Context) (object, error) {
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/agent/coordinator/fleet/status", nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func RunFleetLogs(c deskclient.Client, ctx context.Context, idFlag int64, idArg string, tailLines int) (object, error) {
	id, err := resolvePositiveID(idFlag, idArg, "использование: vrn agent fleet logs <DISPATCH_ID> [-tail N]")
	if err != nil {
		return nil, err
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
}
