package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
	"vernier/internal/runtimeconfig"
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
	var cli struct {
		Key       string   `name:"key"`
		Path      string   `name:"path"`
		Title     string   `name:"title"`
		Authority int      `name:"authority" default:"3"`
		Trust     string   `name:"trust" default:"trusted"`
		Extra     []string `arg:"" optional:""`
	}
	valueFlags := map[string]bool{"key": true, "path": true, "title": true, "authority": true, "trust": true}
	if err := parseRAGKong("rag mount", &cli, args, valueFlags, nil); err != nil || len(cli.Extra) > 0 {
		return errors.New("использование: vrn rag mount -key KEY -path DIR [-title TITLE] [-authority 1..4] [-trust trusted|untrusted]")
	}
	if strings.TrimSpace(cli.Key) == "" || strings.TrimSpace(cli.Path) == "" {
		return errors.New("укажите -key и -path")
	}
	absDir, err := filepath.Abs(strings.TrimSpace(cli.Path))
	if err != nil {
		return fmt.Errorf("некорректный -path: %w", err)
	}
	if cli.Authority < 1 || cli.Authority > 4 {
		return errors.New("-authority должен быть в диапазоне 1..4")
	}
	t := strings.ToLower(strings.TrimSpace(cli.Trust))
	if t != "trusted" && t != "untrusted" {
		return errors.New("-trust должен быть trusted или untrusted")
	}
	payload := map[string]any{
		"source_key": strings.TrimSpace(cli.Key),
		"title":      strings.TrimSpace(cli.Title),
		"root_path":  absDir,
		"authority":  cli.Authority,
		"trust":      t,
	}
	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/sources", payload, 15*time.Second)
	if err != nil {
		return err
	}
	return writePrettyJSON(env.out, raw)
}

func runRAGUnmount(env *ctxRunEnv, args []string) error {
	var cli struct {
		Key   string   `arg:""`
		Extra []string `arg:"" optional:""`
	}
	if err := parseRAGKong("rag unmount", &cli, args, nil, nil); err != nil || len(cli.Extra) > 0 || strings.TrimSpace(cli.Key) == "" || strings.HasPrefix(cli.Key, "-") {
		return errors.New("использование: vrn rag unmount <KEY>")
	}
	key := strings.TrimSpace(cli.Key)
	raw, err := callDeskOperatorRAG(env, http.MethodDelete, "/api/rag/sources/"+url.PathEscape(key), nil, 15*time.Second)
	if err != nil {
		return err
	}
	return writePrettyJSON(env.out, raw)
}

func runRAGReindex(env *ctxRunEnv, args []string) error {
	var cli struct {
		Source string   `name:"source"`
		Force  bool     `name:"force"`
		Extra  []string `arg:"" optional:""`
	}
	if err := parseRAGKong("rag reindex", &cli, args, map[string]bool{"source": true}, map[string]bool{"force": true}); err != nil || len(cli.Extra) > 0 {
		return errors.New("использование: vrn rag reindex [-source KEY] [-force]")
	}
	payload := map[string]any{}
	if s := strings.TrimSpace(cli.Source); s != "" {
		payload["source_key"] = s
	}
	if cli.Force {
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
	var cli struct {
		JSON  bool     `name:"json"`
		Extra []string `arg:"" optional:""`
	}
	if err := parseRAGKong("rag status", &cli, args, nil, map[string]bool{"json": true}); err != nil || len(cli.Extra) > 0 {
		return errors.New("использование: vrn rag status [-json]")
	}
	raw, err := callDeskOperatorRAG(env, http.MethodGet, "/api/rag/sources", nil, 15*time.Second)
	if err != nil {
		return err
	}
	if cli.JSON {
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
	var cli struct {
		JSON bool     `name:"json"`
		Args []string `arg:"" optional:""`
	}
	if err := parseRAGKong("rag model pull", &cli, args[1:], nil, map[string]bool{"json": true}); err != nil || len(cli.Args) > 1 {
		return errors.New("использование: vrn rag model pull [embed|rerank] [-json]")
	}
	role := "embed"
	if len(cli.Args) == 1 {
		role = strings.ToLower(strings.TrimSpace(cli.Args[0]))
	}
	if role != "embed" && role != "rerank" {
		return errors.New("укажите роль embed или rerank")
	}
	raw, err := callDeskOperatorRAG(env, http.MethodPost, "/api/rag/models/pull", map[string]any{"role": role}, 15*time.Minute)
	if err != nil {
		return err
	}
	if cli.JSON {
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

func parseRAGKong(name string, target any, args []string, valueFlags, boolFlags map[string]bool) error {
	parser, err := kong.New(
		target,
		kong.Name(name),
		kong.Writers(io.Discard, io.Discard),
		kong.NoDefaultHelp(),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		return err
	}
	norm, err := normalizeRAGFlags(args, valueFlags, boolFlags)
	if err != nil {
		return err
	}
	_, err = parser.Parse(norm)
	return err
}

func normalizeRAGFlags(args []string, valueFlags, boolFlags map[string]bool) ([]string, error) {
	out := make([]string, 0, len(args))
	afterTerminator := false
	expectValue := false
	lastFlag := ""
	for _, a := range args {
		if afterTerminator {
			out = append(out, a)
			continue
		}
		if expectValue {
			out = append(out, a)
			expectValue = false
			continue
		}
		if a == "--" {
			afterTerminator = true
			out = append(out, a)
			continue
		}
		if strings.HasPrefix(a, "--") && len(a) > 2 {
			name, hasEq := deskclient.SplitFlagName(a[2:])
			out = append(out, a)
			if !hasEq && valueFlags[name] {
				expectValue, lastFlag = true, name
			}
			continue
		}
		if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && len(a) > 2 {
			name, hasEq := deskclient.SplitFlagName(a[1:])
			if valueFlags[name] || boolFlags[name] {
				out = append(out, "--"+a[1:])
				if !hasEq && valueFlags[name] {
					expectValue, lastFlag = true, name
				}
				continue
			}
			out = append(out, "--"+a[1:])
			continue
		}
		out = append(out, a)
	}
	if expectValue {
		return nil, fmt.Errorf("flag needs an argument: -%s", lastFlag)
	}
	return out, nil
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

	tokens := resolveLocalOperatorTokens(env, env.port, probeDataDirFromContext(ctx), nil)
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

// cliRuntimeConfig holds CLI-level settings resolved via the unified runtimeconfig layer
// and bootstrap CLI lookup without ad-hoc os.Getenv calls across command handlers.
type cliRuntimeConfig struct {
	DeskBin          string
	DataDir          string
	OperatorToken    string
	PluginsDir       string
	PluginsCustomDir string
}

func resolveCLIRuntimeConfig(lookup func(string) (string, bool)) cliRuntimeConfig {
	if lookup == nil {
		lookup = lookupFromEnviron(nil)
	}
	get := func(key string) string {
		v, _ := lookup(key)
		return strings.TrimSpace(v)
	}
	cfg := cliRuntimeConfig{
		DeskBin:       get("VRN_DESK_BIN"),
		DataDir:       get("VRN_DATA_DIR"),
		OperatorToken: get("VRN_OPERATOR_TOKEN"),
	}
	if snap, err := runtimeconfig.LoadSnapshot(runtimeconfig.LoadOptions{LookupEnv: lookup}); err == nil {
		cfg.PluginsDir = strings.TrimSpace(snap.Config.Plugins.Dir)
		if customDir := strings.TrimSpace(snap.Config.Plugins.CustomDir); customDir != "" && runtimeconfig.BoolValue(snap.Config.Plugins.AllowCustom, true) {
			cfg.PluginsCustomDir = customDir
		}
	}
	return cfg
}

func resolveLocalOperatorTokens(env *ctxRunEnv, port int, dataDir string, lookup func(string) (string, bool)) []string {
	cfg := resolveCLIRuntimeConfig(lookup)
	var tokens []string
	add := func(raw string) {
		if tok := strings.TrimSpace(raw); tok != "" && !slices.Contains(tokens, tok) {
			tokens = append(tokens, tok)
		}
	}
	// Strict priority: CLI (--token / target token) > env (VRN_OPERATOR_TOKEN) > dataDir/default operator.token files.
	if env != nil {
		add(env.rawToken)
		add(env.target.Token)
	}
	add(cfg.OperatorToken)
	for _, tok := range loadOperatorTokenCandidates(port, dataDir) {
		add(tok)
	}
	return tokens
}
