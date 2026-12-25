import { afterEach, beforeEach, expect, test } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import type { WaveEconomicsReport } from "@/api/desk/types";
import {
  getGetActivityTimelineQueryKey,
  getGetOptimizationMetricsQueryKey,
} from "@/api/generated/desk";
import { getLocale, setLocale } from "@/lib/i18n";
import { TodayShiftOverlay } from "./today-shift-overlay";
import { TodayShiftWaveEconomics } from "./today-shift-wave-economics";

const initialLocale = getLocale();
beforeEach(() => {
  setLocale("en", { persist: false, notifyBridge: false });
});
afterEach(() => {
  setLocale(initialLocale, { persist: false, notifyBridge: false });
});

const report = {
  cutoff: "2026-12-24T12:00:00Z",
  agent_compute_time: 120,
  active_wall_time: 90,
  accepted_agent_time: 60,
  useful_parallelism_gain: 2 / 3,
  rework_time: 30,
  waste_ratio: 0.5,
  pending_agent_time: 10,
  unknown_outcome_agent_time: 5,
  verification_time: {
    recorded_seconds: 24,
    elapsed_seconds: 16,
    passed: 2,
    failed: 1,
  },
  pipeline_waiting_time: {
    union_seconds: 20,
    by_reason: { dispatch: 15, decision_gate: 12 },
  },
  human_touchpoints: { A2: { approve: 2, return: 1 }, A4: { unresolved: 1 } },
  autonomy_leverage: [
    {
      gate_kind: "A2",
      risk_class: "low",
      policy: "review",
      automated: 1,
      eligible_resolved: 2,
      mandatory_human: 1,
      unresolved: 0,
      unknown_eligibility: 0,
      share: 0.5,
    },
    {
      gate_kind: "A4",
      risk_class: "high",
      policy: "merge",
      automated: 0,
      eligible_resolved: 0,
      mandatory_human: 0,
      unresolved: 1,
      unknown_eligibility: 0,
      share: null,
    },
  ],
  coverage: {
    state: "partial",
    attempts: 5,
    attempts_with_runner_bounds: 4,
    attempts_without_wave: 1,
    attempts_with_outcome: 3,
    checks_without_artifact: 0,
    checks_without_bounds: 1,
    gates_without_policy: 0,
    source_gaps: ["runner_wait_transitions"],
  },
} satisfies WaveEconomicsReport;

test("shows observed time, outcome attribution, workflow gates and coverage", () => {
  const html = renderToStaticMarkup(
    <TodayShiftWaveEconomics report={report} />,
  );
  for (const [label, value] of [
    ["Agent compute time", "120 agent-s"],
    ["Active wall time", "90 s"],
    ["Useful parallelism gain", "0.67 ×"],
    ["Rework time", "30 agent-s"],
    ["Waste ratio", "50%"],
    ["Verification time", "Elapsed · 16 s"],
    ["Pipeline waiting time", "20 s"],
    ["Human decision gates", "4"],
  ]) {
    expect(html).toMatch(new RegExp(`>${label}</dt><dd[^>]*>${value}</dd>`));
  }
  expect(html).toContain("Recorded consumption · 24 s");
  expect(html).toContain(
    "Pending outcomes · 10 agent-s / Unknown outcomes · 5 agent-s",
  );
  expect(html).toContain("Coverage · Partial");
  expect(html).toContain("Timed attempts · 4/5");
  expect(html).toContain("Known outcomes · 3/5");
  expect(html).toContain("Source gaps · 1");
  expect(html).toContain("Runner wait transitions");
  expect(html).toContain("A2 · Low risk · Policy cohort 1 · 1/2 · 50%");
  expect(html).toContain(
    "A4 · High risk · Policy cohort 2 · 0/0 · Unavailable",
  );
});

test("keeps undefined ratios and intervals distinct from measured zero", () => {
  const html = renderToStaticMarkup(
    <TodayShiftWaveEconomics
      report={{
        ...report,
        useful_parallelism_gain: null,
        waste_ratio: 0,
        verification_time: {
          ...report.verification_time,
          elapsed_seconds: null,
          recorded_seconds: 0,
        },
        pipeline_waiting_time: { union_seconds: null, by_reason: {} },
        autonomy_leverage: null,
        coverage: { ...report.coverage, source_gaps: null },
      }}
    />,
  );
  expect(html).toMatch(
    />Useful parallelism gain<\/dt><dd[^>]*>Unavailable<\/dd>/,
  );
  expect(html).toMatch(/>Waste ratio<\/dt><dd[^>]*>0%<\/dd>/);
  expect(html).toMatch(
    />Pipeline waiting time<\/dt><dd[^>]*>Unavailable<\/dd>/,
  );
  expect(html).toContain("Elapsed · Unavailable");
  expect(html).toContain("Recorded consumption · 0 s");
  expect(html).toContain("Source gaps · 0");
  expect(renderToStaticMarkup(<TodayShiftWaveEconomics />)).toBe("");
  expect(renderToStaticMarkup(<TodayShiftWaveEconomics report={null} />)).toBe(
    "",
  );
});

test("renders only approved aggregates when the payload carries operator fields", () => {
  const contaminated = {
    ...report,
    operator_id: "private-operator-id",
    review_duration: "private-review-duration",
    by_wave: [
      { ...report, project: "private-project", wave_id: "private-wave-id" },
    ],
    human_touchpoints: { "private-gate-key": { "private-outcome-key": 1 } },
    autonomy_leverage: [
      {
        ...report.autonomy_leverage[0],
        policy: "private-policy-string",
        gate_kind: "private-gate-kind",
        risk_class: "private-risk-class",
        operator_name: "private-operator-name",
      },
    ],
    coverage: {
      ...report.coverage,
      state: "private-coverage-state",
      source_gaps: ["private-gap"],
    },
  };
  const html = renderToStaticMarkup(
    <TodayShiftWaveEconomics report={contaminated} />,
  );
  expect(html).toContain("Policy cohort 1");
  expect(html).not.toContain("private-");
  expect(html).not.toContain("operator_id");
  expect(html).not.toContain("review_duration");
});

test("Today reads wave economics from the live optimization query for its window", () => {
  const client = new QueryClient();
  client.setQueryData(getGetActivityTimelineQueryKey({ window: "12h" }), {
    window: "12h",
    from: 1_744_956_800,
    now: 1_745_000_000,
    to: 1_745_000_000,
    runs: [],
    commits: [],
    friction: {
      items: [],
      returns: 0,
      waivers: 0,
      failed_runs: 0,
      test_guard_fails: 0,
    },
  });
  const activeKey = getGetOptimizationMetricsQueryKey({ window: "12h" });
  client.setQueryData(getGetOptimizationMetricsQueryKey({ window: "1h" }), {
    wave_economics: { ...report, agent_compute_time: 777 },
  });
  const render = (isLive: boolean) =>
    renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <TodayShiftOverlay
          isLive={isLive}
          onClose={() => {}}
          onOpenEntity={() => {}}
        />
      </QueryClientProvider>,
    );
  try {
    client.setQueryData(activeKey, { wave_economics: report });
    expect(render(true)).toContain("120 agent-s");
    expect(render(true)).not.toContain("777 agent-s");
    expect(render(false)).not.toContain("data-today-wave-economics");
    client.setQueryData(activeKey, {});
    expect(render(true)).not.toContain("data-today-wave-economics");
  } finally {
    client.clear();
  }
});
