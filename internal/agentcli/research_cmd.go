package agentcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

func init() {
	passthroughCommandHelp["research"] = `Использование:
  vrn agent research search <QUERY> [-sources arxiv,openalex] [-limit 5] [-offline] [-refresh]
  vrn agent research fetch <ID> [-offline] [-refresh]

Безопасный read-only канал научного знания (arXiv + OpenAlex) с SSRF-защитой,
двухпроходной IFC-санитизацией (integrity=untrusted, confidentiality=public) и кэшем PG17.

Подкоманды:
  search <QUERY>     Поиск статей в arXiv/OpenAlex или офлайн по PG17 FTS (-offline)
  fetch <ID>         Чтение метаданных статьи по arXiv ID, OpenAlex ID (W...) или DOI`

	if !slices.Contains(publicAgentCommands, "research") {
		publicAgentCommands = append(publicAgentCommands, "research")
	}
}

func (c client) researchCommand(ctx context.Context, args []string) (object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду research: search <QUERY> или fetch <ID>")
	}
	sub, tail := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	switch sub {
	case "search":
		return c.researchSearchCommand(ctx, tail)
	case "fetch":
		return c.researchFetchCommand(ctx, tail)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда research %q (доступны только read-only: search, fetch)", sub)
	}
}

func (c client) researchSearchCommand(ctx context.Context, args []string) (object, error) {
	sourcesRaw, limit, offline, refresh, pos, err := parseResearchSearchArgs(args)
	if err != nil {
		return nil, errors.New("использование: vrn agent research search <QUERY> [-sources arxiv,openalex] [-limit 5] [-offline] [-refresh]")
	}
	query := strings.TrimSpace(strings.Join(pos, " "))
	if query == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent research search <QUERY>")
	}
	if limit <= 0 || limit > 20 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..20")
	}
	sources, err := parseResearchSourcesFlag(sourcesRaw)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"query":   query,
		"sources": sources,
		"limit":   limit,
		"offline": offline,
		"refresh": refresh,
	})
	if err != nil {
		return nil, err
	}
	var out object
	if err := c.requestWithProblem(ctx, http.MethodPost, "/api/agent/research/search", payload, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseResearchSourcesFlag(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{"arxiv", "openalex"}, nil
	}
	seen := map[string]bool{}
	var out []string
	for _, part := range strings.Split(trimmed, ",") {
		s := strings.ToLower(strings.TrimSpace(part))
		if s == "" {
			continue
		}
		if s != "arxiv" && s != "openalex" {
			return nil, fmt.Errorf("неизвестный источник research %q (разрешены: arxiv, openalex)", s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return []string{"arxiv", "openalex"}, nil
	}
	return out, nil
}

func parseResearchSearchArgs(args []string) (sources string, limit int, offline, refresh bool, pos []string, err error) {
	f := flags("research search")
	sFlag := f.String("sources", "", "")
	lFlag := f.Int("limit", 5, "")
	oFlag := f.Bool("offline", false, "")
	rFlag := f.Bool("refresh", false, "")
	norm := normalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		switch {
		case arg == "-offline" || strings.HasPrefix(arg, "-offline=") || arg == "-refresh" || strings.HasPrefix(arg, "-refresh="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case arg == "-sources" || arg == "-limit":
			if i+1 >= len(norm) {
				err = errors.New("missing flag value")
				return
			}
			if err = f.Parse(norm[i : i+2]); err != nil {
				return
			}
			i++
		case strings.HasPrefix(arg, "-sources=") || strings.HasPrefix(arg, "-limit="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case strings.HasPrefix(arg, "-"):
			err = fmt.Errorf("unknown flag %s", arg)
			return
		default:
			pos = append(pos, arg)
		}
	}
	return *sFlag, *lFlag, *oFlag, *rFlag, pos, nil
}

func (c client) researchFetchCommand(ctx context.Context, args []string) (object, error) {
	offline, refresh, pos, err := parseResearchFetchArgs(args)
	if err != nil {
		return nil, errors.New("использование: vrn agent research fetch <ID> [-offline] [-refresh]")
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return nil, errors.New("укажите идентификатор статьи: vrn agent research fetch <ID>")
	}
	paperID := strings.TrimSpace(pos[0])
	path := "/api/agent/research/paper/" + url.PathEscape(paperID)
	q := url.Values{}
	if offline {
		q.Set("offline", "1")
	}
	if refresh {
		q.Set("refresh", "1")
	}
	if enc := q.Encode(); enc != "" {
		path += "?" + enc
	}
	var out object
	if err := c.requestWithProblem(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseResearchFetchArgs(args []string) (offline, refresh bool, pos []string, err error) {
	f := flags("research fetch")
	oFlag := f.Bool("offline", false, "")
	rFlag := f.Bool("refresh", false, "")
	norm := normalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		switch {
		case arg == "-offline" || strings.HasPrefix(arg, "-offline=") || arg == "-refresh" || strings.HasPrefix(arg, "-refresh="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case strings.HasPrefix(arg, "-"):
			err = fmt.Errorf("unknown flag %s", arg)
			return
		default:
			pos = append(pos, arg)
		}
	}
	return *oFlag, *rFlag, pos, nil
}
