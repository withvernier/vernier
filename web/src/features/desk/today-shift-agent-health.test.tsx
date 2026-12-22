import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetOptimizationMetricsQueryKey } from "@/api/generated/desk";
import type { RunnerEconomicsRow } from "@/api/generated/model";
import { getLocale, setLocale } from "@/lib/i18n";
import {
  type AgentHealthMetricsInput,
  aggregateAgentHealth,
  TodayShiftAgentHealth,
} from "./today-shift-agent-health";
import { TodayShiftOverlay } from "./today-shift-overlay";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeRunnerRow(overrides: Partial<RunnerEconomicsRow> = {}): RunnerEconomicsRow {
  return {
    runner_profile: "codex",
    runs: 4,
    dispatches_total: 4,
    dispatches_started: 4,
    active: 1,
    completed: 3,
    failed: 0,
    stopped: 0,
    interrupted: 0,
    telemetry_runs: 4,
    telemetry_with_tokens: 4,
    telemetry_coverage_pct: 100,
    blind_edits: 0,
    edit_fail_loops: 0,
    rot_aborts: 0,
    auto_compactions: 0,
    denied_actions: 0,
    test_runs: 4,
    untested_runs: 0,
    tokens_in: 50000,
    tokens_out: 9000,
    cached_tokens: 20000,
    thinking_tokens: 0,
    cache_hit_ratio_pct: 40,
    cost_usd: 0.6,
    cost_per_completed_usd: 0.2,
    avg_duration_ms: 85000,
    ...overrides,
  };
}

describe("TodayShiftAgentHealth (ADR-0048 agent-first observability)", () => {
  it("renders clean runner health and hides zero anomaly badges", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const metrics: AgentHealthMetricsInput = {
      telemetry_coverage: "complete",
      telemetry_coverage_pct: 100,
      runner_economics: [makeRunnerRow()],
    };
    const agg = aggregateAgentHealth(metrics);
    expect(agg.dispatchesTotal).toBe(4);
    expect(agg.activeTotal).toBe(1);
    expect(agg.blindEditsTotal).toBe(0);
    expect(agg.editFailLoopsTotal).toBe(0);
    expect(agg.contextRotTotal).toBe(0);

    const html = renderToStaticMarkup(
      <TodayShiftAgentHealth isLive windowKey="12h" metrics={metrics} />,
    );
    expect(html).toContain('data-today-agent-health="true"');
    expect(html).toContain('data-agent-health-coverage="complete"');
    expect(html).toContain("100%");
    expect(html).toContain('data-agent-health-profile="codex"');
    expect(html).toContain('data-agent-health-clean="true"');
    expect(html).not.toContain("data-agent-health-blind-edits");
    expect(html).not.toContain("data-agent-health-edit-loops");
    expect(html).not.toContain("data-agent-health-context-rot");
    expect(html).not.toContain("data-agent-health-untested");
  });

  it("highlights only non-zero runner anomalies (blind_edits, edit_fail_loops, context_rot, untested)", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const metrics: AgentHealthMetricsInput = {
      telemetry_coverage: "partial",
      telemetry_coverage_pct: 60,
      runner_economics: [
        makeRunnerRow({
          runner_profile: "codex",
          dispatches_total: 3,
          completed: 2,
          failed: 1,
          telemetry_runs: 2,
          telemetry_coverage_pct: 67,
          blind_edits: 2,
          edit_fail_loops: 1,
          rot_aborts: 1,
          auto_compactions: 1,
          untested_runs: 1,
        }),
        makeRunnerRow({
          runner_profile: "claude",
          dispatches_total: 2,
          completed: 2,
          active: 0,
          telemetry_runs: 1,
          telemetry_coverage_pct: 50,
        }),
      ],
    };

    const html = renderToStaticMarkup(
      <TodayShiftAgentHealth isLive windowKey="6h" metrics={metrics} />,
    );
    expect(html).toContain('data-agent-health-coverage="partial"');
    expect(html).toContain("60%");
    expect(html).toContain('data-agent-health-blind-edits="2"');
    expect(html).toContain('data-agent-health-edit-loops="1"');
    expect(html).toContain('data-agent-health-context-rot="2"');
    expect(html).toContain('data-agent-health-untested="1"');
    expect(html).not.toContain('data-agent-health-clean="true"');
    expect(html).toContain('data-agent-health-profile="codex"');
    expect(html).toContain('data-agent-health-profile="claude"');
  });

  it("renders calm empty state when no runner dispatches occurred", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const metrics: AgentHealthMetricsInput = {
      telemetry_coverage: "no_runs",
      telemetry_coverage_pct: 0,
      runner_economics: [],
    };
    const html = renderToStaticMarkup(
      <TodayShiftAgentHealth isLive windowKey="1h" metrics={metrics} />,
    );
    expect(html).toContain('data-agent-health-coverage="no_runs"');
    expect(html).toContain('data-agent-health-empty="true"');
  });

  it("reads /api/metrics/optimization from QueryClient cache in live mode and excludes human surveillance telemetry", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const qc = new QueryClient({
      defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
    });
    qc.setQueryData(getGetOptimizationMetricsQueryKey({ window: "12h" }), {
      telemetry_coverage: "partial",
      telemetry_coverage_pct: 75,
      runner_economics: [makeRunnerRow({ runner_profile: "agy", blind_edits: 1 })],
    });

    const liveHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TodayShiftAgentHealth isLive windowKey="12h" />
      </QueryClientProvider>,
    );
    expect(liveHtml).toContain('data-agent-health-profile="agy"');
    expect(liveHtml).toContain('data-agent-health-blind-edits="1"');

    const overlayHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TodayShiftOverlay isLive={false} onClose={() => {}} onOpenEntity={() => {}} />
      </QueryClientProvider>,
    );
    expect(overlayHtml).toContain('data-today-agent-health="true"');
    expect(overlayHtml.toLowerCase()).not.toContain("rubber_stamp");
    expect(overlayHtml.toLowerCase()).not.toContain("median_review_sec");
    expect(overlayHtml.toLowerCase()).not.toContain("cooldown_recommended");
    expect(overlayHtml.toLowerCase()).not.toContain("fatigue");
    qc.clear();
  });
});
