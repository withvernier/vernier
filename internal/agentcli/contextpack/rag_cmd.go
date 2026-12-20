package contextpack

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

func RAGCommand(ctx context.Context, c deskclient.Client, args []string) (deskclient.Object, error) {
	if len(args) == 0 {
		return nil, errors.New("укажите подкоманду rag: sources, search <QUERY> или read <URI>")
	}
	sub, tail := strings.ToLower(strings.TrimSpace(args[0])), args[1:]
	switch sub {
	case "sources":
		if len(tail) > 0 {
			return nil, errors.New("использование: vrn agent rag sources")
		}
		var out object
		if err := c.Request(ctx, http.MethodGet, "/api/rag/sources", nil, &out); err != nil {
			return nil, err
		}
		return out, nil
	case "search":
		return ragSearchCommand(ctx, c, tail)
	case "read":
		return ragReadCommand(ctx, c, tail)
	default:
		return nil, fmt.Errorf("неизвестная подкоманда rag %q (доступны только read-only: sources, search, read)", sub)
	}
}

func ragSearchCommand(ctx context.Context, c deskclient.Client, args []string) (object, error) {
	source, authority, limit, pos, err := parseRAGSearchArgs(args)
	if err != nil {
		return nil, errors.New("использование: vrn agent rag search <QUERY> [-source KEY] [-authority 1..4] [-limit 8]")
	}
	query := strings.TrimSpace(strings.Join(pos, " "))
	if query == "" {
		return nil, errors.New("укажите поисковый запрос: vrn agent rag search <QUERY>")
	}
	if authority != 0 && (authority < 1 || authority > 4) {
		return nil, errors.New("значение -authority должно быть в диапазоне 1..4")
	}
	if limit <= 0 || limit > 50 {
		return nil, errors.New("значение -limit должно быть в диапазоне 1..50")
	}
	q := url.Values{}
	q.Set("q", query)
	q.Set("limit", strconv.Itoa(limit))
	if s := strings.TrimSpace(source); s != "" {
		q.Set("source", s)
	}
	if authority > 0 {
		q.Set("authority", strconv.Itoa(authority))
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/rag/search?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseRAGSearchArgs(args []string) (source string, authority, limit int, pos []string, err error) {
	f := deskclient.Flags("rag search")
	sFlag := f.String("source", "", "")
	aFlag := f.Int("authority", 0, "")
	lFlag := f.Int("limit", 8, "")
	norm := deskclient.NormalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		switch {
		case arg == "-source" || arg == "-authority" || arg == "-limit":
			if i+1 >= len(norm) {
				err = errors.New("missing flag value")
				return
			}
			if err = f.Parse(norm[i : i+2]); err != nil {
				return
			}
			i++
		case strings.HasPrefix(arg, "-source=") || strings.HasPrefix(arg, "-authority=") || strings.HasPrefix(arg, "-limit="):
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
	return *sFlag, *aFlag, *lFlag, pos, nil
}

func ragReadCommand(ctx context.Context, c deskclient.Client, args []string) (object, error) {
	toc, section, maxBytes, pos, err := parseRAGReadArgs(args)
	if err != nil {
		return nil, errors.New("использование: vrn agent rag read <URI> [-toc] [-section TITLE] [-max-bytes 12000]")
	}
	if len(pos) != 1 || strings.TrimSpace(pos[0]) == "" {
		return nil, errors.New("укажите URI документа: vrn agent rag read <URI>")
	}
	if maxBytes <= 0 {
		return nil, errors.New("значение -max-bytes должно быть > 0")
	}
	q := url.Values{}
	q.Set("uri", strings.TrimSpace(pos[0]))
	q.Set("max_bytes", strconv.Itoa(maxBytes))
	if toc {
		q.Set("toc", "1")
	}
	if s := strings.TrimSpace(section); s != "" {
		q.Set("section", s)
	}
	var out object
	if err := c.Request(ctx, http.MethodGet, "/api/rag/read?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func parseRAGReadArgs(args []string) (toc bool, section string, maxBytes int, pos []string, err error) {
	f := deskclient.Flags("rag read")
	tFlag := f.Bool("toc", false, "")
	sFlag := f.String("section", "", "")
	mFlag := f.Int("max-bytes", 12000, "")
	norm := deskclient.NormalizeLegacySubFlags(args)
	for i := 0; i < len(norm); i++ {
		arg := norm[i]
		switch {
		case arg == "-toc" || strings.HasPrefix(arg, "-toc="):
			if err = f.Parse([]string{arg}); err != nil {
				return
			}
		case arg == "-section" || arg == "-max-bytes":
			if i+1 >= len(norm) {
				err = errors.New("missing flag value")
				return
			}
			if err = f.Parse(norm[i : i+2]); err != nil {
				return
			}
			i++
		case strings.HasPrefix(arg, "-section=") || strings.HasPrefix(arg, "-max-bytes="):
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
	return *tFlag, *sFlag, *mFlag, pos, nil
}
