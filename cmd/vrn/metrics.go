package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/alecthomas/kong"

	"vernier/internal/agentcli"
	"vernier/internal/agentcli/deskclient"
)

func init() {
	if !slices.Contains(publicRootCommands, "metrics") {
		publicRootCommands = append(publicRootCommands, "metrics")
	}
}

type MetricsCmd struct {
	Args []string `arg:"" optional:""`
}

func (c *MetricsCmd) Run(env *ctxRunEnv) error {
	return runMetricsCommandEnv(env, c.Args)
}

type cliOptimizationMetrics struct {
	Window          string `json:"window"`
	From            string `json:"from"`
	To              string `json:"to"`
	CurrentSkillSHA string `json:"current_skill_sha"`
	FirstPassYield  struct {
		TotalPartsDecided  int64   `json:"total_parts_decided"`
		FirstPassApproved  int64   `json:"first_pass_approved"`
		ReturnedFirstPass  int64   `json:"returned_first_pass"`
		FirstPassYieldPct  float64 `json:"first_pass_yield_pct"`
		DispatchesTotal    int64   `json:"dispatches_total"`
		DispatchesComplete int64   `json:"dispatches_completed"`
		DispatchesFailed   int64   `json:"dispatches_failed"`
		DispatchSuccessPct float64 `json:"dispatch_success_pct"`
	} `json:"first_pass_yield"`
	CycleTime struct {
		Queue      cliCyclePhase `json:"queue"`
		Agent      cliCyclePhase `json:"agent"`
		Eval       cliCyclePhase `json:"eval"`
		Human      cliCyclePhase `json:"human"`
		TotalAvgMS int64         `json:"total_avg_ms"`
	} `json:"cycle_time"`
	RunnerEconomics []struct {
		RunnerProfile       string  `json:"runner_profile"`
		Runs                int64   `json:"runs"`
		Completed           int64   `json:"completed"`
		Failed              int64   `json:"failed"`
		TokensIn            int64   `json:"tokens_in"`
		TokensOut           int64   `json:"tokens_out"`
		CachedTokens        int64   `json:"cached_tokens"`
		CacheHitRatioPct    float64 `json:"cache_hit_ratio_pct"`
		CostUSD             float64 `json:"cost_usd"`
		AvgDurationMS       int64   `json:"avg_duration_ms"`
		CostPerCompletedUSD float64 `json:"cost_per_completed_usd"`
	} `json:"runner_economics"`
	FrictionSummary struct {
		TotalEvents       int64 `json:"total_events"`
		FirstErrorEvents  int64 `json:"first_error_events"`
		ContextBytesTotal int64 `json:"context_bytes_total"`
	} `json:"friction_summary"`
	TopFriction []struct {
		Kind             string `json:"kind"`
		Code             string `json:"code"`
		Target           string `json:"target"`
		Events           int64  `json:"events"`
		FirstErrorEvents int64  `json:"first_error_events"`
	} `json:"top_friction"`
	TopPathContention []struct {
		Path             string `json:"path"`
		Dispatches       int64  `json:"dispatches"`
		Tasks            int64  `json:"tasks"`
		FailedDispatches int64  `json:"failed_dispatches"`
	} `json:"top_path_contention"`
	SkillVersions []struct {
		SkillSHA         string  `json:"skill_sha"`
		SkillSHAShort    string  `json:"skill_sha_short"`
		IsCurrent        bool    `json:"is_current"`
		Dispatches       int64   `json:"dispatches"`
		Completed        int64   `json:"completed"`
		Failed           int64   `json:"failed"`
		SuccessRatePct   float64 `json:"success_rate_pct"`
		TokensIn         int64   `json:"tokens_in"`
		TokensOut        int64   `json:"tokens_out"`
		CachedTokens     int64   `json:"cached_tokens"`
		CostUSD          float64 `json:"cost_usd"`
		FrictionEvents   int64   `json:"friction_events"`
		FirstErrorEvents int64   `json:"first_error_events"`
	} `json:"skill_versions"`
}

type cliCyclePhase struct {
	Samples int64 `json:"samples"`
	AvgMS   int64 `json:"avg_ms"`
	P50MS   int64 `json:"p50_ms"`
	P95MS   int64 `json:"p95_ms"`
}

type metricsCLI struct {
	Window string   `name:"window" default:"7d" help:"Окно агрегации: 24h, 7d, 30d, all"`
	Export string   `name:"export" help:"Формат экспорта: json, jsonl (OTel GenAI), prometheus"`
	Out    string   `name:"out" help:"Путь для сохранения вывода (по умолчанию stdout)"`
	Extra  []string `arg:"" optional:""`
}

func parseMetricsArgs(args []string) (metricsCLI, error) {
	var cli metricsCLI
	parser, err := kong.New(
		&cli,
		kong.Name("metrics"),
		kong.Writers(io.Discard, io.Discard),
		kong.NoDefaultHelp(),
		kong.WithHyphenPrefixedParameters(true),
		kong.Exit(func(int) {}),
	)
	if err != nil {
		return cli, err
	}
	norm, err := normalizeMetricsFlags(args)
	if err != nil {
		return cli, fmt.Errorf("некорректные аргументы vrn metrics: %w", err)
	}
	if _, err := parser.Parse(norm); err != nil {
		return cli, fmt.Errorf("некорректные аргументы vrn metrics: %w", err)
	}
	if len(cli.Extra) > 0 {
		return cli, fmt.Errorf("лишние аргументы vrn metrics: %s", strings.Join(cli.Extra, " "))
	}
	return cli, nil
}

func normalizeMetricsFlags(args []string) ([]string, error) {
	out := make([]string, 0, len(args))
	afterTerminator := false
	expectValue := false
	lastFlag := ""
	for _, arg := range args {
		if afterTerminator {
			out = append(out, arg)
			continue
		}
		if expectValue {
			out = append(out, arg)
			expectValue = false
			continue
		}
		if arg == "--" {
			afterTerminator = true
			out = append(out, arg)
			continue
		}
		if strings.HasPrefix(arg, "-") && !strings.HasPrefix(arg, "--") && len(arg) > 2 {
			name, hasEq := deskclient.SplitFlagName(arg[1:])
			out = append(out, "--"+arg[1:])
			if !hasEq && (name == "window" || name == "export" || name == "out") {
				expectValue, lastFlag = true, name
			}
			continue
		}
		if strings.HasPrefix(arg, "--") && len(arg) > 2 {
			name, hasEq := deskclient.SplitFlagName(arg[2:])
			out = append(out, arg)
			if !hasEq && (name == "window" || name == "export" || name == "out") {
				expectValue, lastFlag = true, name
			}
			continue
		}
		out = append(out, arg)
	}
	if expectValue {
		return nil, fmt.Errorf("flag needs an argument: -%s", lastFlag)
	}
	return out, nil
}

func runMetricsCommandEnv(env *ctxRunEnv, args []string) error {
	if isRunnerReplay(args) {
		return runRunnerReplay(env.out, args[1:])
	}
	if agentcli.WantsHelp(args) {
		_, err := fmt.Fprintln(env.out, `Использование:
  vrn metrics [-window 7d] [-export json|jsonl|prometheus] [-out PATH]
  vrn metrics replay BUNDLE.json

Показывает метрики оптимизации харнеса и встроенного скилла (skill_sha):
  - First-Pass Yield (%), декомпозицию cycle time (queue/agent/eval/human)
  - экономику по runner_profile, Топ-5 CLI/hook friction, Топ-5 узких путей и сравнение версий skill_sha
  - -export jsonl выводит OTel GenAI-совместимый поток JSONL
  - -export prometheus выводит низкокардинальные метрики Prometheus (/metrics)`)
		return err
	}

	opts, err := parseMetricsArgs(args)
	if err != nil {
		return err
	}

	mode := strings.ToLower(strings.TrimSpace(opts.Export))
	win := strings.TrimSpace(opts.Window)
	if win == "" {
		win = "7d"
	}

	var payload []byte
	switch mode {
	case "":
		raw, fetchErr := fetchDeskMetricsEnv(env, "/api/metrics/optimization?window="+url.QueryEscape(win), true)
		if fetchErr != nil {
			return fetchErr
		}
		var report cliOptimizationMetrics
		if err := json.Unmarshal(raw, &report); err != nil {
			return fmt.Errorf("разбор ответа /api/metrics/optimization: %w", err)
		}
		payload = []byte(formatMetricsReport(report))
	case "json":
		payload, err = fetchDeskMetricsEnv(env, "/api/metrics/optimization?window="+url.QueryEscape(win), true)
		if err != nil {
			return err
		}
		if len(payload) > 0 && payload[len(payload)-1] != '\n' {
			payload = append(payload, '\n')
		}
	case "jsonl":
		payload, err = fetchDeskMetricsEnv(env, "/api/metrics/otel?window="+url.QueryEscape(win), true)
		if err != nil {
			return err
		}
	case "prometheus", "prom":
		payload, err = fetchDeskMetricsEnv(env, "/metrics", false)
		if err != nil {
			return err
		}
	default:
		return errors.New("неподдерживаемый формат -export (доступны: json, jsonl, prometheus)")
	}

	if target := strings.TrimSpace(opts.Out); target != "" {
		if err := os.WriteFile(target, payload, 0o600); err != nil {
			return fmt.Errorf("запись %s: %w", target, err)
		}
		_, err = fmt.Fprintf(env.out, "метрики сохранены в %s (%d байт)\n", target, len(payload))
		return err
	}
	_, err = env.out.Write(payload)
	return err
}

func fetchDeskMetricsEnv(env *ctxRunEnv, reqPath string, needAPIHeaders bool) ([]byte, error) {
	ctx := env.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if env.target.Remote {
		c, err := env.deskClient("operator")
		if err != nil {
			return nil, err
		}
		defer c.HTTP.CloseIdleConnections()
		res, err := c.DoDesk(ctx, http.MethodGet, reqPath, nil, "")
		if err != nil {
			return nil, fmt.Errorf("запрос %s%s: %w", c.EffectiveBaseURL(), reqPath, deskclient.UnwrapProjectIsolationError(err))
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		if err != nil {
			return nil, err
		}
		if res.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(body)))
		}
		return body, nil
	}
	fullURL := deskclient.LocalBaseURL(env.port) + reqPath
	tr, err := deskclient.BuildHTTPTransport(env.target.CACert)
	if err != nil {
		return nil, err
	}
	hc := &http.Client{Timeout: 10 * time.Second, Transport: tr}

	doReq := func(bearer string, asAgent bool) ([]byte, int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
		if err != nil {
			return nil, 0, err
		}
		if needAPIHeaders {
			req.Header.Set("X-VRN-Desk", "1")
			if bearer != "" {
				req.Header.Set("Authorization", "Bearer "+bearer)
			} else if asAgent {
				req.Header.Set("X-VRN-Actor", "agent")
			}
		}
		res, err := hc.Do(req)
		if err != nil {
			return nil, 0, err
		}
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
		return body, res.StatusCode, err
	}

	if !needAPIHeaders {
		body, status, err := doReq("", false)
		if err != nil {
			return nil, fmt.Errorf("запрос %s: %w", fullURL, err)
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", status, strings.TrimSpace(string(body)))
		}
		return body, nil
	}

	for _, tok := range loadOperatorTokenCandidates(env.port, probeDataDirFromContext(ctx)) {
		body, status, err := doReq(tok, false)
		if err != nil {
			return nil, fmt.Errorf("запрос %s: %w", fullURL, err)
		}
		if status == http.StatusOK {
			return body, nil
		}
		if status != http.StatusUnauthorized && status != http.StatusForbidden {
			return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", status, strings.TrimSpace(string(body)))
		}
	}
	body, status, err := doReq("", true)
	if err != nil {
		return nil, fmt.Errorf("запрос %s: %w", fullURL, err)
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("сервер vrn-desk вернул HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	return body, nil
}

func formatMetricsReport(r cliOptimizationMetrics) string {
	var b strings.Builder
	shortSHA := r.CurrentSkillSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	fmt.Fprintf(&b, "Vernier Optimization Metrics (window=%s, skill_sha=%s)\n", r.Window, shortSHA)
	fmt.Fprintf(&b, "First-Pass Yield: %.2f%% (%d/%d parts approved first pass, %d returned) | Dispatches: %d total (%d ok, %d failed, %.2f%%)\n",
		r.FirstPassYield.FirstPassYieldPct, r.FirstPassYield.FirstPassApproved, r.FirstPassYield.TotalPartsDecided,
		r.FirstPassYield.ReturnedFirstPass, r.FirstPassYield.DispatchesTotal, r.FirstPassYield.DispatchesComplete,
		r.FirstPassYield.DispatchesFailed, r.FirstPassYield.DispatchSuccessPct)
	fmt.Fprintf(&b, "Cycle Time (avg/p50/p95 ms): queue=%d/%d/%d agent=%d/%d/%d eval=%d/%d/%d human=%d/%d/%d (total_avg=%d ms)\n",
		r.CycleTime.Queue.AvgMS, r.CycleTime.Queue.P50MS, r.CycleTime.Queue.P95MS,
		r.CycleTime.Agent.AvgMS, r.CycleTime.Agent.P50MS, r.CycleTime.Agent.P95MS,
		r.CycleTime.Eval.AvgMS, r.CycleTime.Eval.P50MS, r.CycleTime.Eval.P95MS,
		r.CycleTime.Human.AvgMS, r.CycleTime.Human.P50MS, r.CycleTime.Human.P95MS,
		r.CycleTime.TotalAvgMS)

	if len(r.RunnerEconomics) > 0 {
		b.WriteString("\nRunner Profile Economics:\n")
		for _, row := range r.RunnerEconomics {
			fmt.Fprintf(&b, "  - %-12s runs=%d ok=%d fail=%d in=%d out=%d cached=%d (%.1f%%) cost=$%.4f avg=%dms\n",
				row.RunnerProfile, row.Runs, row.Completed, row.Failed, row.TokensIn, row.TokensOut,
				row.CachedTokens, row.CacheHitRatioPct, row.CostUSD, row.AvgDurationMS)
		}
	}
	if len(r.TopFriction) > 0 {
		fmt.Fprintf(&b, "\nTop-5 CLI/Hook Friction (total=%d, first_errors=%d, bytes=%d):\n",
			r.FrictionSummary.TotalEvents, r.FrictionSummary.FirstErrorEvents, r.FrictionSummary.ContextBytesTotal)
		for _, row := range r.TopFriction {
			fmt.Fprintf(&b, "  - %s code=%s target=%s events=%d first_errors=%d\n",
				row.Kind, row.Code, row.Target, row.Events, row.FirstErrorEvents)
		}
	}
	if len(r.TopPathContention) > 0 {
		b.WriteString("\nTop-5 Path Contention:\n")
		for _, row := range r.TopPathContention {
			fmt.Fprintf(&b, "  - %s dispatches=%d tasks=%d failed=%d\n",
				row.Path, row.Dispatches, row.Tasks, row.FailedDispatches)
		}
	}
	if len(r.SkillVersions) > 0 {
		b.WriteString("\nSkill Versions (skill_sha):\n")
		for _, row := range r.SkillVersions {
			cur := ""
			if row.IsCurrent {
				cur = " [current]"
			}
			fmt.Fprintf(&b, "  - %s%s dispatches=%d ok=%.1f%% tokens=%d/%d cached=%d cost=$%.4f friction=%d (first_err=%d)\n",
				row.SkillSHAShort, cur, row.Dispatches, row.SuccessRatePct, row.TokensIn, row.TokensOut,
				row.CachedTokens, row.CostUSD, row.FrictionEvents, row.FirstErrorEvents)
		}
	}
	return b.String()
}
