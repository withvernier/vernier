import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetOptimizationMetricsQueryKey } from "@/api/generated/desk";
import type { ExternalFrictionRow, RunnerEconomicsRow } from "@/api/generated/model";
import type { ActivityWindowKey } from "@/lib/activity-timeline";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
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

function frictionSummary(
  externalBySource: ExternalFrictionRow[] | null,
): NonNullable<AgentHealthMetricsInput["friction_summary"]> {
  return {
    context_bytes_total: 0,
    total_events: 0,
    first_error_events: 0,
    external_by_source: externalBySource,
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
    for (const externalBySource of [[], null]) {
      const metrics: AgentHealthMetricsInput = {
        telemetry_coverage: "no_runs",
        telemetry_coverage_pct: 0,
        runner_economics: [],
        friction_summary: frictionSummary(externalBySource),
      };
      const html = renderToStaticMarkup(
        <TodayShiftAgentHealth isLive windowKey="1h" metrics={metrics} />,
      );
      expect(html).toContain('data-agent-health-coverage="no_runs"');
      expect(html).toContain('data-agent-health-empty="true"');
      expect(html).not.toContain("data-agent-health-external");
    }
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
      friction_summary: { context_bytes_total: 0, total_events: 0, first_error_events: 0 },
    });

    const liveHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TodayShiftAgentHealth isLive windowKey="12h" />
      </QueryClientProvider>,
    );
    expect(liveHtml).toContain('data-agent-health-profile="agy"');
    expect(liveHtml).toContain('data-agent-health-blind-edits="1"');
    expect(liveHtml).not.toContain("data-agent-health-external");

    qc.setQueryData(getGetOptimizationMetricsQueryKey({ window: "12h" }), {
      friction_summary: frictionSummary([
        { source: "agy", episodes: 3, test_failures: 1, explicit_reverts: 0 },
      ]),
    });
    const overlayHtml = renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <TodayShiftOverlay isLive={false} onClose={() => {}} onOpenEntity={() => {}} />
      </QueryClientProvider>,
    );
    expect(overlayHtml).toContain('data-today-agent-health="true"');
    expect(overlayHtml).toContain('data-agent-health-dispatches="3"');
    expect(overlayHtml).not.toContain("data-agent-health-external");
    expect(overlayHtml.toLowerCase()).not.toContain("rubber_stamp");
    expect(overlayHtml.toLowerCase()).not.toContain("median_review_sec");
    expect(overlayHtml.toLowerCase()).not.toContain("cooldown_recommended");
    expect(overlayHtml.toLowerCase()).not.toContain("fatigue");
    qc.clear();
  });

  it("shows imported episodes and observed friction for the selected window alongside native health", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const mixed: AgentHealthMetricsInput = {
      telemetry_coverage: "partial",
      telemetry_coverage_pct: 75,
      runner_economics: [makeRunnerRow({ telemetry_runs: 3, telemetry_coverage_pct: 75 })],
      friction_summary: frictionSummary([
        { source: "codex", episodes: 8, test_failures: 4, explicit_reverts: 2 },
        { source: "agy", episodes: 5, test_failures: 0, explicit_reverts: 1 },
      ]),
    };
    const externalOnly: AgentHealthMetricsInput = {
      telemetry_coverage: "no_runs",
      telemetry_coverage_pct: 0,
      runner_economics: null,
      friction_summary: frictionSummary([
        { source: "codex", episodes: 3, test_failures: 1, explicit_reverts: 0 },
      ]),
    };
    const fixtures = new Map([
      ["12h", mixed],
      ["1h", externalOnly],
    ]);
    const requests: string[] = [];

    const qc = new QueryClient();
    const dom = new JSDOM("<!doctype html><div id='root'></div>", { url: "http://localhost" });
    const restore = overrideGlobals({
      window: dom.window,
      document: dom.window.document,
      IS_REACT_ACT_ENVIRONMENT: true,
      fetch: async (url: string) => {
        requests.push(url);
        const window = new URL(url, "http://localhost").searchParams.get("window");
        return Response.json(fixtures.get(window ?? "") ?? null);
      },
    });
    const container = dom.window.document.getElementById("root")!;
    const root = createRoot(container);

    async function renderWindow(windowKey: ActivityWindowKey) {
      await act(async () => {
        root.render(
          <QueryClientProvider client={qc}>
            <TodayShiftAgentHealth isLive windowKey={windowKey} />
          </QueryClientProvider>,
        );
      });
      await act(async () => {
        const query = qc.getQueryCache().find({
          queryKey: getGetOptimizationMetricsQueryKey({ window: windowKey }),
        });
        await query?.promise;
        // React Query schedules observer notifications after the request settles.
        await new Promise((resolve) => setTimeout(resolve, 0));
      });
    }

    function sourceCounts(source: string) {
      const row = container.querySelector(`[data-external-episode-source="${source}"]`);
      if (!row) return [];
      return Array.from(
        row.querySelectorAll("th, td:first-of-type, [data-slot='badge']"),
        (value) => value.textContent,
      );
    }

    try {
      await renderWindow("12h");
      expect(container.innerHTML).toContain('data-agent-health-coverage="partial"');
      expect(container.textContent).toContain("Telemetry: 75%");
      expect(container.innerHTML).toContain('data-agent-health-dispatches="4"');
      expect(container.innerHTML).toContain('data-agent-health-telemetry="3/4"');
      expect(container.innerHTML).toContain('data-agent-health-clean="true"');
      expect(container.querySelector("[data-agent-health-external] h4")?.textContent).toBe(
        "External signals",
      );
      expect(sourceCounts("codex")).toEqual([
        "Codex", "8", "Test failures · 4", "Explicit reverts · 2",
      ]);
      expect(sourceCounts("agy")).toEqual([
        "Antigravity", "5", "Test failures · 0", "Explicit reverts · 1",
      ]);

      await renderWindow("1h");
      expect(container.innerHTML).toContain('data-agent-health-coverage="no_runs"');
      expect(container.innerHTML).toContain('data-agent-health-empty="true"');
      expect(container.innerHTML).not.toContain("data-agent-health-dispatches");
      expect(container.innerHTML).not.toContain("data-agent-health-profile");
      expect(sourceCounts("codex")).toEqual(["Codex", "3", "Test failures · 1", "Explicit reverts · 0"]);
      expect(sourceCounts("agy")).toEqual([]);
      expect(requests).toEqual([
        "/api/metrics/optimization?window=12h",
        "/api/metrics/optimization?window=1h",
      ]);
    } finally {
      await act(async () => root.unmount());
      qc.clear();
      restore();
      dom.window.close();
    }
  });
});
