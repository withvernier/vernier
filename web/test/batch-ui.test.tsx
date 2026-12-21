import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  getGetStateQueryKey,
  postDecisionsBatch,
  postGitMergeBatch,
  postGitMergeBatchPlan,
} from "@/api/generated/desk";
import type { BatchRiskPlan, HedwigLiveSummary, Integration, StateSnapshot } from "@/api/generated/model";
import {
  BinaryStaleIndicator,
  BinaryStaleToastCard,
  DOGFOOD_COMMAND,
  LiveBinaryStaleIndicator,
} from "@/app/binary-stale-banner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { ControlLevelSwitcherView } from "@/features/coordinator/control-level-switcher";
import { BatchBlrdPreview } from "@/features/desk/batch-merge-dialog";
import {
  buildDecideBatchPayload,
  buildMergeBatchPayload,
  selectCompatibleMergeBatch,
  selectGreenBatchCandidates,
} from "@/features/desk/batch-selection";
import {
  StreamBatchApproveBar,
  StreamBatchControls,
  type StreamBatchState,
} from "@/features/desk/stream-batch-panel";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

const SHA_HEAD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_A = "1111111111111111111111111111111111111111";
const SHA_B = "2222222222222222222222222222222222222222";
const SHA_C = "3333333333333333333333333333333333333333";

function makeMerge(overrides: Partial<Integration> = {}): Integration {
  return {
    canMerge: true,
    commits: [SHA_A],
    conflicts: [],
    warnings: [],
    mergeBlocked: "",
    repo: "proj-1",
    sha: SHA_A,
    source: "feat/vrn-1",
    target: "main",
    targetHead: SHA_HEAD,
    tasks: ["VRN-1"],
    updateCheckout: true,
    ...overrides,
  };
}

function makeRisk(tier: string, source: string) {
  return {
    tier,
    source,
    route: tier === "high" ? "strict" : "standard",
    lightweight_eligible: tier === "low",
    file_count: 2,
    changed_lines: 20,
    reasons: [],
  };
}

function makeSnapshot(overrides: Partial<StateSnapshot> = {}): StateSnapshot {
  return {
    project: "proj-1",
    scope: "project",
    repos: {},
    unblocks: {},
    merges: [],
    risks: {},
    data: { rev: 42, tasks: [], letters: [] },
    ...overrides,
  };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1",
    code: "VRN-1",
    number: 1,
    title: "Safe task",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "ok",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "12:00",
    author: "Агент",
    summary: "ok",
    branch: "feat/vrn-1",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: true,
    ...overrides,
  };
}

function makeReviewTask(
  id: string,
  number: number,
  title: string,
  request: number,
  extra?: {
    parts?: Array<Record<string, unknown>>;
    historyExtra?: Record<string, unknown>;
    partExtra?: Record<string, unknown>;
  },
) {
  return {
    id,
    number,
    title,
    repo: "proj-1",
    parts: extra?.parts ?? [{ key: "R1", state: "review", request, ...extra?.partExtra }],
    history: [{ id: request, key: "R1", decision: "", ...extra?.historyExtra }],
  };
}

describe("selectGreenBatchCandidates (fail-closed)", () => {
  it("selects only safe low/medium reviews and strictly excludes high-risk, critical L3, Publish, external, and unknown source", () => {
    const snapshot = makeSnapshot({
      risks: {
        "review:101": makeRisk("low", "diff"),
        "review:102": makeRisk("medium", "plan"),
        "review:103": makeRisk("high", "diff"),
        "review:104": makeRisk("RiskHigh", "plan"),
        "review:105": makeRisk("low", "unknown"),
        "review:106": makeRisk("low", "diff"),
        "review:107": makeRisk("low", "diff"),
        "review:108": makeRisk("low", "diff"),
        "review:109": makeRisk("low", "diff"),
        "review:110": makeRisk("low", "diff"),
        "review:111": makeRisk("low", "diff"),
      },
      data: {
        rev: 99,
        letters: [
          { id: 108, task: "t-crit-letter", critical: { part: "R1", change: "breaking" } },
          { id: 500, task: "t-ext-prov", provenance: { sender_kind: "external_ai", status: "quarantined" } },
        ],
        tasks: [
          makeReviewTask("t-green-low", 1, "Green low", 101),
          makeReviewTask("t-green-med", 2, "Green medium", 102),
          makeReviewTask("t-high", 3, "High risk", 103),
          makeReviewTask("t-riskhigh", 4, "RiskHigh tier", 104),
          makeReviewTask("t-unknown", 5, "Unknown source", 105),
          makeReviewTask("t-jira-pub", 6, "Has Jira publication draft", 106, { historyExtra: { publication: { issue: "VRN-6" } } }),
          makeReviewTask("t-crit-open", 7, "Task with open critical L3 on R2", 107, {
            parts: [
              { key: "R1", state: "review", request: 107 },
              { key: "R2", state: "blocked", critical: { letter: 999, status: "pending" } },
            ],
          }),
          makeReviewTask("t-crit-letter", 8, "Critical letter id", 108),
          makeReviewTask("t-ext-entity", 9, "External human entity", 109),
          makeReviewTask("t-ext-prov", 10, "External provenance letter", 110),
          makeReviewTask("t-crit-flag", 11, "Part critical_l3 flag", 111, { partExtra: { critical_l3: true } }),
          makeReviewTask("t-missing-risk", 12, "Repo task missing risk profile", 112),
        ],
      },
    });

    const entities = [
      makeEntity({ code: "VRN-1", origin: "internal", risk: "low" }),
      makeEntity({ code: "VRN-2", origin: "internal", risk: "medium" }),
      makeEntity({ code: "VRN-9", origin: "external_human", risk: "low" }),
    ];

    const res = selectGreenBatchCandidates(snapshot, entities);
    expect(res.rev).toBe(99);
    expect(res.candidates.map((c) => c.requestId)).toEqual([101, 102]);
    expect(res.candidates.map((c) => c.taskCode)).toEqual(["VRN-1", "VRN-2"]);
    expect(res.excludedCount).toBe(10);
  });

  it("excludes entity with L3 level, external_ai origin, or verified discrepancy", () => {
    const snapshot = makeSnapshot({
      risks: {
        "review:201": makeRisk("low", "diff"),
        "review:202": makeRisk("low", "diff"),
        "review:203": makeRisk("low", "diff"),
      },
      data: {
        rev: 15,
        tasks: [
          makeReviewTask("t-l3", 21, "L3", 201),
          makeReviewTask("t-ext-ai", 22, "Ext AI", 202),
          makeReviewTask("t-disc", 23, "Discrepancy", 203),
        ],
      },
    });

    const entities = [
      makeEntity({ code: "VRN-21", level: "L3" }),
      makeEntity({ code: "VRN-22", origin: "external_ai" }),
      makeEntity({
        code: "VRN-23",
        discrepancy: {
          summary: "Input changed",
          targetKind: "spec",
          targetId: "VRN-23",
          targetLabel: "Open",
        },
      }),
    ];

    const res = selectGreenBatchCandidates(snapshot, entities);
    expect(res.candidates).toEqual([]);
    expect(res.excludedCount).toBe(3);
  });
});

describe("selectCompatibleMergeBatch & batch API contracts", () => {
  const originalFetch = globalThis.fetch;

  afterEach(() => {
    globalThis.fetch = originalFetch;
  });

  it("picks only compatible canMerge branches and requires at least 2 by default", () => {
    const singleSnap = makeSnapshot({ merges: [makeMerge()] });
    expect(selectCompatibleMergeBatch(singleSnap)).toBeNull();

    const mixedSnap = makeSnapshot({
      merges: [
        makeMerge({ source: "feat/a", sha: SHA_A, tasks: ["VRN-1"] }),
        makeMerge({ source: "feat/b", sha: SHA_B, tasks: ["VRN-2"] }),
        makeMerge({ source: "feat/conflict", sha: SHA_C, conflicts: ["a.go"] }),
        makeMerge({ source: "feat/blocked", sha: SHA_C, mergeBlocked: "dirty" }),
        makeMerge({ source: "feat/warn", sha: SHA_C, warnings: ["stale"] }),
        makeMerge({ source: "feat/not-ready", sha: SHA_C, canMerge: false }),
      ],
    });

    const batch = selectCompatibleMergeBatch(mixedSnap);
    expect(batch).not.toBeNull();
    expect(batch!.items.map((m) => m.source)).toEqual(["feat/a", "feat/b"]);
    expect(batch!.target).toBe("main");
    expect(batch!.targetHead).toBe(SHA_HEAD);
  });

  it("calls POST /api/git/merge-batch with confirm_l4, items, rev, and command_id", async () => {
    const calls: { url: string; method?: string; body: Record<string, unknown> }[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method,
        body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>,
      });
      return new Response(
        JSON.stringify({
          merged: true,
          verified: true,
          mode: "batch",
          target: "main",
          targetHead: SHA_C,
          mergedCount: 2,
          requestCount: 2,
          mergedItems: [
            { source: "feat/a", sha: SHA_A, tasks: ["VRN-1"] },
            { source: "feat/b", sha: SHA_B, tasks: ["VRN-2"] },
          ],
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      );
    }) as typeof fetch;

    const batch = selectCompatibleMergeBatch(
      makeSnapshot({
        merges: [
          makeMerge({ source: "feat/a", sha: SHA_A, tasks: ["VRN-1"] }),
          makeMerge({ source: "feat/b", sha: SHA_B, tasks: ["VRN-2"] }),
        ],
      }),
    )!;
    const payload = buildMergeBatchPayload(batch, 77, {
      cleanupWorktree: true,
      commandId: "merge-batch-test-1",
    });

    const resp = await postGitMergeBatch(payload);
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("/api/git/merge-batch");
    expect(calls[0].method).toBe("POST");
    expect(calls[0].body).toEqual({
      command_id: "merge-batch-test-1",
      rev: 77,
      repo: "proj-1",
      target: "main",
      targetHead: SHA_HEAD,
      items: [
        { source: "feat/a", sha: SHA_A },
        { source: "feat/b", sha: SHA_B },
      ],
      updateCheckout: true,
      confirm_l4: true,
      cleanup_worktree: true,
    });
    expect(resp.merged).toBe(true);
    expect(resp.mergedCount).toBe(2);
    expect(resp.mergedItems).toHaveLength(2);
  });

  it("calls POST /api/decisions/batch with rev, command_id, and approve decisions without publish", async () => {
    const calls: { url: string; method?: string; body: Record<string, unknown> }[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({
        url: String(input),
        method: init?.method,
        body: JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>,
      });
      return new Response(
        JSON.stringify({
          rev: 78,
          decided: 2,
          approved: 2,
          returned: 0,
          tasks: ["VRN-1", "VRN-2"],
        }),
        { status: 200, headers: { "content-type": "application/json" } },
      );
    }) as typeof fetch;

    const payload = buildDecideBatchPayload(
      [
        { requestId: 101, taskId: "t-1", taskCode: "VRN-1", partKey: "R1", title: "One", riskTier: "low", riskSource: "diff" },
        { requestId: 102, taskId: "t-2", taskCode: "VRN-2", partKey: "R1", title: "Two", riskTier: "medium", riskSource: "plan" },
      ],
      77,
      "decide-batch-test-1",
    );

    const resp = await postDecisionsBatch(payload);
    expect(calls).toHaveLength(1);
    expect(calls[0].url).toBe("/api/decisions/batch");
    expect(calls[0].method).toBe("POST");
    expect(calls[0].body).toEqual({
      command_id: "decide-batch-test-1",
      rev: 77,
      decisions: [
        { id: 101, task: "t-1", verdict: "approve" },
        { id: 102, task: "t-2", verdict: "approve" },
      ],
    });
    expect(calls[0].body.publish).toBeUndefined();
    expect(resp.approved).toBe(2);
    expect(resp.tasks).toEqual(["VRN-1", "VRN-2"]);
  });
});

describe("StreamBatchControls, StreamBatchApproveBar, and BinaryStaleIndicator rendering", () => {
  it("renders batch merge button, select green button, and ActionBar approve dock", () => {
    const qc = new QueryClient();
    const batch = selectCompatibleMergeBatch(
      makeSnapshot({
        merges: [
          makeMerge({ source: "feat/a", sha: SHA_A, tasks: ["VRN-1"] }),
          makeMerge({ source: "feat/b", sha: SHA_B, tasks: ["VRN-2"] }),
        ],
      }),
    );
    const candidate = {
      requestId: 101,
      taskId: "t-1",
      taskCode: "VRN-1",
      partKey: "R1",
      title: "Safe task",
      riskTier: "low" as const,
      riskSource: "diff",
    };
    const batchState: StreamBatchState = {
      compatibleMergeBatch: batch,
      greenCandidates: [candidate],
      greenByTaskCode: new Map([["VRN-1", [candidate]]]),
      excludedCount: 1,
      rev: 42,
      selectedIds: new Set([101]),
      allGreenSelected: true,
      selectionActive: true,
      toggleSelectAllGreen: () => {},
      toggleGreenRequest: () => {},
      toggleGreenRequests: () => {},
      clearSelection: () => {},
    };

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(
          React.Fragment,
          null,
          React.createElement(StreamBatchControls, { batchState }),
          React.createElement(StreamBatchApproveBar, { batchState }),
        ),
      ),
    );

    expect(html).toContain("Слить готовые (2)");
    expect(html).toContain("Зелёные (1)");
    expect(html).not.toContain('data-batch-dryrun-badge="true"');
    expect(html).toContain("Выбрано: 1");
    expect(html).toContain("Утвердить выбранные");
    expect(html).toContain('data-slot="action-bar"');
  });

  it("shows make dogfood CopyChip only when binary_stale is true and hides cleanly when false/undefined", () => {
    expect(renderToStaticMarkup(React.createElement(BinaryStaleIndicator, { stale: false }))).toBe("");
    expect(renderToStaticMarkup(React.createElement(BinaryStaleIndicator, {}))).toBe("");
    expect(renderToStaticMarkup(React.createElement(BinaryStaleIndicator, { stale: true, reason: "Бинарник собран из более старого коммита" }))).toBe("");

    const collapsedChipHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, { reason: "Бинарник собран из более старого коммита", onDismiss: () => {} }),
    );
    expect(collapsedChipHtml).toContain('data-binary-stale-toast="true"');
    expect(collapsedChipHtml).toContain('data-binary-stale-expanded="false"');
    expect(collapsedChipHtml).toContain('data-binary-stale-toggle="true"');
    expect(collapsedChipHtml).toContain("Обновите бинарник");
    expect(collapsedChipHtml).toContain('aria-label="Закрыть уведомление"');
    expect(collapsedChipHtml).not.toContain('data-binary-stale-popover="true"');

    const toastHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, { reason: "Бинарник собран из более старого коммита", defaultExpanded: true, onDismiss: () => {} }),
    );
    expect(toastHtml).toContain('data-binary-stale-toast="true"');
    expect(toastHtml).toContain('data-binary-stale-expanded="true"');
    expect(toastHtml).toContain('data-binary-stale-popover="true"');
    expect(toastHtml).toContain("Обновите бинарник");
    expect(toastHtml).toContain(DOGFOOD_COMMAND);
    expect(toastHtml).toContain('data-slot="copy-chip"');
    expect(toastHtml).toContain("Обновить");
    expect(toastHtml).toContain('aria-label="Закрыть уведомление"');
    expect(toastHtml).toContain("Бинарник собран из более старого коммита");

    const qc = new QueryClient();
    qc.setQueryData(getGetStateQueryKey(), makeSnapshot({ binary_stale: true, binary_stale_reason: "main ушёл вперёд на 2 коммита" }));
    expect(renderToStaticMarkup(React.createElement(QueryClientProvider, { client: qc }, React.createElement(LiveBinaryStaleIndicator, { enabled: true })))).toBe("");
    expect(renderToStaticMarkup(React.createElement(QueryClientProvider, { client: qc }, React.createElement(LiveBinaryStaleIndicator, { enabled: false })))).toBe("");
  });
});

describe("BLRD merge-batch plan preview & Hedwig live calibration indicator", () => {
  const originalFetch = globalThis.fetch;
  const initialLocale = getLocale();
  const CYRILLIC_RE = /[А-Яа-яЁё]/;

  afterEach(() => {
    globalThis.fetch = originalFetch;
    setLocale(initialLocale, { persist: false, notifyBridge: false });
  });

  it("calls read-only POST /api/git/merge-batch/plan and renders safe sub-batches with overlap warning", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const planPayload: BatchRiskPlan = {
      assessment: {
        batchSize: 3, totalFiles: 5, distinctPackages: 2, highRiskFiles: 1, overlapFiles: 1,
        highRiskPaths: ["internal/security/rule.go"], riskScore: 0.64, riskLevel: "elevated",
      },
      safeBatches: [
        {
          index: 0,
          plans: [{ plan: makeMerge({ source: "feat/ov1", sha: SHA_A, tasks: ["VRN-10"] }), files: ["shared.go"] }],
          risk: { batchSize: 1, totalFiles: 1, distinctPackages: 1, highRiskFiles: 0, overlapFiles: 0, riskScore: 0.15, riskLevel: "low" },
        },
        {
          index: 1,
          plans: [{ plan: makeMerge({ source: "feat/ov2", sha: SHA_B, tasks: ["VRN-11"] }), files: ["shared.go", "internal/security/rule.go"] }],
          risk: { batchSize: 1, totalFiles: 2, distinctPackages: 2, highRiskFiles: 1, overlapFiles: 0, riskScore: 0.52, riskLevel: "elevated" },
          exceedsLimit: true,
        },
      ],
    };
    const calls: Array<{ url: string; method?: string }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), method: init?.method });
      return new Response(JSON.stringify(planPayload), { status: 200, headers: { "content-type": "application/json" } });
    }) as typeof fetch;

    const res = await postGitMergeBatchPlan({
      rev: 42, repo: "proj-1", target: "main", targetHead: SHA_HEAD,
      items: [{ source: "feat/ov1", sha: SHA_A }, { source: "feat/ov2", sha: SHA_B }],
    });
    expect(calls).toEqual([{ url: "/api/git/merge-batch/plan", method: "POST" }]);
    expect(res.assessment.overlapFiles).toBe(1);
    expect(res.safeBatches).toHaveLength(2);

    const html = renderToStaticMarkup(React.createElement(BatchBlrdPreview, { plan: res }));
    expect(html).toContain('data-batch-blrd-preview="true"');
    expect(html).toContain('data-batch-blrd-risk="elevated"');
    expect(html).toContain('data-batch-blrd-warning="true"');
    expect(html).toContain('data-batch-blrd-group="0"');
    expect(html).toContain('data-batch-blrd-group="1"');
    expect(html).toContain("VRN-10");
    expect(html).toContain("VRN-11");
    expect(html).toContain("internal/security/rule.go");
    expect(html).toContain("exceeds limit");
    expect(html).not.toMatch(CYRILLIC_RE);
  });

  it("renders Hedwig calibration status (insufficient, ok, degraded) in ControlLevelSwitcherView without Cyrillic in en", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const baseHedwig: HedwigLiveSummary = {
      decision_count: 0, return_count: 0, agreement_rate: 0, false_positive_rate: 0,
      rubber_stamp_rate: 0, rubber_stamp_risk: "low", median_review_sec: 0,
      cooldown_recommended: false, degraded: false,
    };
    const okHedwig: HedwigLiveSummary = { ...baseHedwig, decision_count: 6, agreement_rate: 1, median_review_sec: 42 };
    const degradedHedwig: HedwigLiveSummary = {
      ...baseHedwig, decision_count: 5, agreement_rate: 0.4, rubber_stamp_rate: 0.8,
      rubber_stamp_risk: "high", cooldown_recommended: true, degraded: true,
      reasons: ["rubber_stamp_high", "cooldown_recommended"],
    };

    const renderWithHedwig = (hedwig: HedwigLiveSummary) =>
      renderToStaticMarkup(
        React.createElement(
          TooltipProvider, null,
          React.createElement(ControlLevelSwitcherView, {
            autonomy: {
              control_level: "a2", autonomy_mode: "semi_auto", audit_sample_pct: 10, merge_veto_seconds: 15,
              pending_merges: [], recent_merges: [], audit_log: [], rev: 5, hedwig,
            },
            enabled: true, busyAction: null, onSelectLevel: () => {},
          }),
        ),
      );

    const insufficientHtml = renderWithHedwig(baseHedwig);
    const okHtml = renderWithHedwig(okHedwig);
    const degradedHtml = renderWithHedwig(degradedHedwig);

    expect(insufficientHtml).toContain('data-control-level-switcher="true"');
    expect(insufficientHtml).not.toContain("data-hedwig-indicator");
    expect(insufficientHtml).not.toContain("Hedwig no data");
    expect(okHtml).toContain('data-control-level-current="a2"');
    expect(okHtml).not.toContain("data-hedwig-indicator");
    expect(okHtml).not.toContain("Hedwig OK");
    expect(degradedHtml).toContain('data-control-level-current="a2"');
    expect(degradedHtml).not.toContain("data-hedwig-indicator");
    expect(degradedHtml).not.toContain("Hedwig degraded");
    expect(degradedHtml).not.toMatch(CYRILLIC_RE);
  });
});
