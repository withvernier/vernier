import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  getGetStateQueryKey,
  postDecisionsBatch,
  postGitMergeBatch,
} from "@/api/generated/desk";
import type { Integration, StateSnapshot } from "@/api/generated/model";
import {
  BinaryStaleIndicator,
  BinaryStaleToastCard,
  DOGFOOD_COMMAND,
  LiveBinaryStaleIndicator,
} from "@/app/binary-stale-banner";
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
          {
            id: 500,
            task: "t-ext-prov",
            provenance: { sender_kind: "external_ai", status: "quarantined" },
          },
        ],
        tasks: [
          {
            id: "t-green-low",
            number: 1,
            title: "Green low",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 101 }],
            history: [{ id: 101, key: "R1", decision: "" }],
          },
          {
            id: "t-green-med",
            number: 2,
            title: "Green medium",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 102 }],
            history: [{ id: 102, key: "R1", decision: "" }],
          },
          {
            id: "t-high",
            number: 3,
            title: "High risk",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 103 }],
            history: [{ id: 103, key: "R1", decision: "" }],
          },
          {
            id: "t-riskhigh",
            number: 4,
            title: "RiskHigh tier",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 104 }],
            history: [{ id: 104, key: "R1", decision: "" }],
          },
          {
            id: "t-unknown",
            number: 5,
            title: "Unknown source",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 105 }],
            history: [{ id: 105, key: "R1", decision: "" }],
          },
          {
            id: "t-jira-pub",
            number: 6,
            title: "Has Jira publication draft",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 106 }],
            history: [{ id: 106, key: "R1", decision: "", publication: { issue: "VRN-6" } }],
          },
          {
            id: "t-crit-open",
            number: 7,
            title: "Task with open critical L3 on R2",
            repo: "proj-1",
            parts: [
              { key: "R1", state: "review", request: 107 },
              { key: "R2", state: "blocked", critical: { letter: 999, status: "pending" } },
            ],
            history: [{ id: 107, key: "R1", decision: "" }],
          },
          {
            id: "t-crit-letter",
            number: 8,
            title: "Critical letter id",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 108 }],
            history: [{ id: 108, key: "R1", decision: "" }],
          },
          {
            id: "t-ext-entity",
            number: 9,
            title: "External human entity",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 109 }],
            history: [{ id: 109, key: "R1", decision: "" }],
          },
          {
            id: "t-ext-prov",
            number: 10,
            title: "External provenance letter",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 110 }],
            history: [{ id: 110, key: "R1", decision: "" }],
          },
          {
            id: "t-crit-flag",
            number: 11,
            title: "Part critical_l3 flag",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 111, critical_l3: true }],
            history: [{ id: 111, key: "R1", decision: "" }],
          },
          {
            id: "t-missing-risk",
            number: 12,
            title: "Repo task missing risk profile",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 112 }],
            history: [{ id: 112, key: "R1", decision: "" }],
          },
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
          {
            id: "t-l3",
            number: 21,
            title: "L3",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 201 }],
            history: [{ id: 201, key: "R1", decision: "" }],
          },
          {
            id: "t-ext-ai",
            number: 22,
            title: "Ext AI",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 202 }],
            history: [{ id: 202, key: "R1", decision: "" }],
          },
          {
            id: "t-disc",
            number: 23,
            title: "Discrepancy",
            repo: "proj-1",
            parts: [{ key: "R1", state: "review", request: 203 }],
            history: [{ id: 203, key: "R1", decision: "" }],
          },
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
        {
          requestId: 101,
          taskId: "t-1",
          taskCode: "VRN-1",
          partKey: "R1",
          title: "One",
          riskTier: "low",
          riskSource: "diff",
        },
        {
          requestId: 102,
          taskId: "t-2",
          taskCode: "VRN-2",
          partKey: "R1",
          title: "Two",
          riskTier: "medium",
          riskSource: "plan",
        },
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
    expect(
      renderToStaticMarkup(React.createElement(BinaryStaleIndicator, { stale: false })),
    ).toBe("");
    expect(
      renderToStaticMarkup(React.createElement(BinaryStaleIndicator, {})),
    ).toBe("");
    expect(
      renderToStaticMarkup(
        React.createElement(BinaryStaleIndicator, {
          stale: true,
          reason: "Бинарник собран из более старого коммита",
        }),
      ),
    ).toBe("");

    const collapsedChipHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, {
        reason: "Бинарник собран из более старого коммита",
        onDismiss: () => {},
      }),
    );
    expect(collapsedChipHtml).toContain('data-binary-stale-toast="true"');
    expect(collapsedChipHtml).toContain('data-binary-stale-expanded="false"');
    expect(collapsedChipHtml).toContain('data-binary-stale-toggle="true"');
    expect(collapsedChipHtml).toContain("Обновите бинарник");
    expect(collapsedChipHtml).toContain('aria-label="Закрыть уведомление"');
    expect(collapsedChipHtml).not.toContain('data-binary-stale-popover="true"');

    const toastHtml = renderToStaticMarkup(
      React.createElement(BinaryStaleToastCard, {
        reason: "Бинарник собран из более старого коммита",
        defaultExpanded: true,
        onDismiss: () => {},
      }),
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
    qc.setQueryData(
      getGetStateQueryKey(),
      makeSnapshot({
        binary_stale: true,
        binary_stale_reason: "main ушёл вперёд на 2 коммита",
      }),
    );

    expect(
      renderToStaticMarkup(
        React.createElement(
          QueryClientProvider,
          { client: qc },
          React.createElement(LiveBinaryStaleIndicator, { enabled: true }),
        ),
      ),
    ).toBe("");

    expect(
      renderToStaticMarkup(
        React.createElement(
          QueryClientProvider,
          { client: qc },
          React.createElement(LiveBinaryStaleIndicator, { enabled: false }),
        ),
      ),
    ).toBe("");
  });
});
