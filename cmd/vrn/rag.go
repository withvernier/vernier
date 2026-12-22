package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
)

func init() {
	if !slices.Contains(publicRootCommands, "rag") {
		publicRootCommands = append(publicRootCommands, "rag")
	}
}

type RAGCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *RAGCmd) Run(env *ctxRunEnv) error {
	return runRAGCommandEnv(env, c.Args)
}

func runRAGCommandEnv(env *ctxRunEnv, args []string) error {
	if len(args) == 0 || agentcli.WantsHelp(args) {
		_, err := fmt.Fprintln(env.out, `Использование:
  vrn rag mount -key KEY -path DIR [-title TITLE] [-authority 1..4] [-trust trusted|untrusted]
  vrn rag unmount <KEY>
  vrn rag reindex [-source KEY] [-force]
  vrn rag status [-json]
  vrn rag model pull [embed|rerank] [-json]

Операторское управление локальной базой знаний RAG на сервере vrn-desk.`)
		return err
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	tail := args[1:]
	switch sub {
	case "mount":
		return runRAGMount(env, tail)
	case "unmount":
		return runRAGUnmount(env, tail)
	case "reindex":
		return runRAGReindex(env, tail)
	case "status":
		return runRAGStatus(env, tail)
	case "model":
		return runRAGModel(env, tail)
	default:
		return fmt.Errorf("неизвестная подкоманда vrn rag %q (доступны: mount, unmount, reindex, status, model)", sub)
	}
}

func runRAGMount(env *ctxRunEnv, args []string) error {
	fs := flag.NewFlagSet("rag mount", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	key := fs.String("key", "", "")
	dir := fs.String("path", "", "")
	title := fs.String("title", "", "")
	authority := fs.Int("authority", 3, "")
	trust := fs.String("trust", "trusted", "")
	if err := fs.Parse(normalizeRAGFlags(args)); err != nil || fs.NArg() > 0 {
		return errors.New("использование: vrn rag mount -key KEY -path DIR [-title TITLE] [-authority 1..4] [-trust trusted|untrusted]")
	}
	if strings.TrimSpace(*key) == "" || strings.TrimSpace(*dir) == "" {
		return errors.New("укажите -key и -path")
	}
	absDir, err := filepath.Abs(strings.TrimSpace(*dir))
	if err != nil {
		return fmt.Errorf("некорректный -path: %w", err)
	}
	if *authority < 1 || *authority > 4 {
		return errors.New("-authority должен быть в диапазоне 1..4")
	}
	t := strings.ToLower(strings.TrimSpace(*trust))
	if t != "trusted" && t != "untrusted" {
		return errors.New("-trust должен быть trusted или untrusted")
	}
	payload := map[string]any{
		"source_key": strings.TrimSpace(*key),
		"title":      strings.TrimSpace(*title),
		"root_path":  absDir,
		"authority":  *authority,
		"trust":      t,
	}
	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/sources", payload, 15*time.Second)
	if err != nil {
		return err
	}
	return writePrettyJSON(env.out, raw)
}

func runRAGUnmount(env *ctxRunEnv, args []string) error {
	if len(args) != 1 || strings.TrimSpace(args[0]) == "" || strings.HasPrefix(args[0], "-") {
		return errors.New("использование: vrn rag unmount <KEY>")
	}
	key := strings.TrimSpace(args[0])
	raw, err := callDeskOperatorRAG(env, http.MethodDelete, "/api/rag/sources/"+url.PathEscape(key), nil, 15*time.Second)
	if err != nil {
		return err
	}
	return writePrettyJSON(env.out, raw)
}

func runRAGReindex(env *ctxRunEnv, args []string) error {
	fs := flag.NewFlagSet("rag reindex", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	source := fs.String("source", "", "")
	force := fs.Bool("force", false, "")
	if err := fs.Parse(normalizeRAGFlags(args)); err != nil || fs.NArg() > 0 {
		return errors.New("использование: vrn rag reindex [-source KEY] [-force]")
	}
	payload := map[string]any{}
	if s := strings.TrimSpace(*source); s != "" {
		payload["source_key"] = s
	}
	if *force {
		payload["force"] = true
	}
	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/reindex", payload, 5*time.Minute)
	if err != nil {
		return err
	}
	return writePrettyJSON(env.out, raw)
}

type ragModelStatusView struct {
	ID        string `json:"id"`
	File      string `json:"file"`
	Path      string `json:"path,omitempty"`
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	SizeMB    int    `json:"size_mb"`
}

type ragRuntimeStatusView struct {
	LlamaBinaryFound  bool               `json:"llama_binary_found"`
	LlamaBinarySource string             `json:"llama_binary_source"`
	ModelsDir         string             `json:"models_dir"`
	IdleTTLSeconds    int                `json:"idle_ttl_seconds"`
	EmbedModel        ragModelStatusView `json:"embed_model"`
	RerankModel       ragModelStatusView `json:"rerank_model"`
}

type ragStatusResponseView struct {
	Sources []struct {
		SourceKey     string `json:"source_key"`
		Title         string `json:"title"`
		DocCount      int64  `json:"doc_count"`
		ChunkCount    int64  `json:"chunk_count"`
		EmbeddedCount int64  `json:"embedded_count"`
	} `json:"sources"`
	Embedder struct {
		Provider  string `json:"provider"`
		Model     string `json:"model"`
		Available bool   `json:"available"`
		Mode      string `json:"mode"`
	} `json:"embedder"`
	Runtime *ragRuntimeStatusView `json:"runtime,omitempty"`
}

func runRAGStatus(env *ctxRunEnv, args []string) error {
	fs := flag.NewFlagSet("rag status", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(normalizeRAGFlags(args)); err != nil || fs.NArg() > 0 {
		return errors.New("использование: vrn rag status [-json]")
	}
	raw, err := callDeskOperatorRAG(env, http.MethodGet, "/api/rag/sources", nil, 15*time.Second)
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(env.out, raw)
	}
	var st ragStatusResponseView
	if json.Unmarshal(raw, &st) != nil {
		return writePrettyJSON(env.out, raw)
	}
	return writeRAGStatusSummary(env.out, st)
}

func writeRAGStatusSummary(out io.Writer, st ragStatusResponseView) error {
	mode := st.Embedder.Mode
	if mode == "" {
		mode = "lexical_only"
	}
	if st.Embedder.Available && st.Embedder.Provider != "" {
		if _, err := fmt.Fprintf(out, "Режим RAG: %s (%s · %s)\n", mode, st.Embedder.Provider, st.Embedder.Model); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintf(out, "Режим RAG: %s\n", mode); err != nil {
			return err
		}
	}
	if rt := st.Runtime; rt != nil {
		binState := "не найден"
		if rt.LlamaBinaryFound {
			binState = "найден"
			if rt.LlamaBinarySource != "" {
				binState += " (" + rt.LlamaBinarySource + ")"
			}
		}
		if _, err := fmt.Fprintf(out, "llama-server: %s · idle_ttl=%ds · dir=%s\n", binState, rt.IdleTTLSeconds, rt.ModelsDir); err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "  embed:  %s\n  rerank: %s\n", formatRAGModelLine(rt.EmbedModel), formatRAGModelLine(rt.RerankModel)); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(out, "Источники (%d):\n", len(st.Sources)); err != nil {
		return err
	}
	for _, s := range st.Sources {
		if _, err := fmt.Fprintf(out, "  - %s (%s): %d док., %d чанк., %d вект.\n", s.SourceKey, s.Title, s.DocCount, s.ChunkCount, s.EmbeddedCount); err != nil {
			return err
		}
	}
	return nil
}

func formatRAGModelLine(m ragModelStatusView) string {
	state := "не установлена"
	if m.Installed {
		state = "установлена"
	}
	if m.Running {
		state += ", запущена"
	}
	return fmt.Sprintf("%s (%s, %d MB) - %s", m.ID, m.File, m.SizeMB, state)
}

func runRAGModel(env *ctxRunEnv, args []string) error {
	if len(args) == 0 || agentcli.WantsHelp(args) {
		return errors.New("использование: vrn rag model pull [embed|rerank] [-json]")
	}
	sub := strings.ToLower(strings.TrimSpace(args[0]))
	if sub != "pull" {
		return fmt.Errorf("неизвестная подкоманда vrn rag model %q (доступно: pull)", sub)
	}
	fs := flag.NewFlagSet("rag model pull", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(normalizeRAGFlags(args[1:])); err != nil || fs.NArg() > 1 {
		return errors.New("использование: vrn rag model pull [embed|rerank] [-json]")
	}
	role := "embed"
	if fs.NArg() == 1 {
		role = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	if role != "embed" && role != "rerank" {
		return errors.New("укажите роль embed или rerank")
	}
	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/models/pull", map[string]any{"role": role}, 15*time.Minute)
	if err != nil {
		return err
	}
	if *asJSON {
		return writePrettyJSON(env.out, raw)
	}
	var resp struct {
		Role     string             `json:"role"`
		Model    ragModelStatusView `json:"model"`
		Embedder struct {
			Provider string `json:"provider"`
			Mode     string `json:"mode"`
		} `json:"embedder"`
	}
	if json.Unmarshal(raw, &resp) != nil || resp.Model.ID == "" {
		return writePrettyJSON(env.out, raw)
	}
	_, err = fmt.Fprintf(env.out, "Модель %s (%s) установлена: %s (режим: %s)\n", resp.Role, resp.Model.ID, resp.Model.Path, resp.Embedder.Mode)
	return err
}

func normalizeRAGFlags(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			out[i] = a[1:]
		} else {
			out[i] = a
		}
	}
	return out
}

func callDeskOperatorRAG(env *ctxRunEnv, method, reqPath string, payload any, timeout time.Duration) ([]byte, error) {
	ctx := env.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	var reqBody []byte
	if payload != nil {
		var err error
		reqBody, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	if env.target.Remote {
		return callRemoteDeskOperatorRAG(ctx, env, method, reqPath, reqBody, timeout)
	}
	origin := deskclient.LocalBaseURL(env.port)
	fullURL := origin + reqPath
	tr, err := deskclient.BuildHTTPTransport(env.target.CACert)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: timeout, Transport: tr}

	tokens := loadOperatorTokenCandidates(env.port, probeDataDirFromContext(ctx))
	if envTok := strings.TrimSpace(os.Getenv("VRN_OPERATOR_TOKEN")); envTok != "" {
		tokens = append([]string{envTok}, tokens...)
	}
	if len(tokens) == 0 {
		return nil, errors.New("токен оператора vrn-desk не найден (запустите vrn desk start)")
	}
	var lastStatus int
	var lastBody []byte
	for _, tok := range tokens {
		var rdr io.Reader
		if reqBody != nil {
			rdr = bytes.NewReader(reqBody)
		}
		req, err := http.NewRequestWithContext(ctx, method, fullURL, rdr)
		if err != nil {
			return nil, err
		}
		req.Header.Set("X-VRN-Desk", "1")
		req.Header.Set("Origin", origin)
		req.Header.Set("Authorization", "Bearer "+tok)
		if reqBody != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("запрос %s %s: %w", method, fullURL, err)
		}
		body, readErr := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		_ = res.Body.Close()
		if readErr != nil {
			return nil, readErr
		}
		if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated {
			return body, nil
		}
		lastStatus, lastBody = res.StatusCode, body
		if res.StatusCode != http.StatusUnauthorized && res.StatusCode != http.StatusForbidden {
			return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
		}
	}
	return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", lastStatus, strings.TrimSpace(string(lastBody)))
}

func callRemoteDeskOperatorRAG(ctx context.Context, env *ctxRunEnv, method, reqPath string, reqBody []byte, timeout time.Duration) ([]byte, error) {
	c, err := env.deskClient("operator")
	if err != nil {
		return nil, err
	}
	c.HTTP.Timeout = timeout
	defer c.HTTP.CloseIdleConnections()
	res, err := c.DoDesk(ctx, method, reqPath, reqBody, "")
	if err != nil {
		return nil, fmt.Errorf("запрос %s %s%s: %w", method, c.EffectiveBaseURL(), reqPath, deskclient.UnwrapProjectIsolationError(err))
	}
	body, readErr := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	_ = res.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if res.StatusCode == http.StatusOK || res.StatusCode == http.StatusCreated {
		return body, nil
	}
	return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
}

func writePrettyJSON(out io.Writer, raw []byte) error {
	var buf bytes.Buffer
	if json.Indent(&buf, bytes.TrimSpace(raw), "", "  ") == nil {
		buf.WriteByte('\n')
		_, err := out.Write(buf.Bytes())
		return err
	}
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	_, err := out.Write(raw)
	return err
}
