import { withWindow } from "./with-window";
import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { DaySummaryResponse, StateSnapshot } from "@/api/generated/model";
import { MacosRebuildButton } from "@/app/binary-stale-banner";
import { CausalWavesCanvas } from "@/features/desk/causal-waves-canvas";
import { GraphOverlayLegendFooter } from "@/features/desk/graph-overlay-controls";
import { EntityConversation } from "@/features/desk/sheets/entity-conversation";
import { CaliperArtifactDock } from "@/features/desk/sheets/vernier-caliper-sections";
import { canUseStandardDecisionFooter } from "@/features/desk/sliding/desk-task-footer";
import { submitReturnWithRemarks } from "@/features/desk/sliding/use-desk-controls";
import type { StreamBatchState } from "@/features/desk/stream-batch-panel";
import { StreamEntityRow } from "@/features/desk/stream-entity-row";
import { StreamSheet } from "@/features/desk/stream-sheet";
import { resolvePendingPlanCheckParams } from "@/features/stream/stream-diff-pane";
import type { StreamEntity } from "@/lib/stream-items";
import { computeGreenBatch, computeShiftInsights } from "@/lib/vernier-insights";

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-10",
    code: "VRN-10",
    number: 10,
    title: "Задача потока",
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
    branch: "feat/vrn-10",
    parentTaskId: null,
    paths: ["web/src/a.tsx"],
    unblocks: [],
    openspecFiles: [],
    parts: [
      { key: "R1", text: "Часть 1", state: "review", paths: ["web/src/a.tsx"], requiredChecks: [] },
    ],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: true,
    hasDiff: true,
    inboxItem: {
      id: "live-req-101",
      task: "VRN-10",
      title: "Задача потока",
      kind: "review",
      level: "L2",
      risk: "low",
      riskReason: "ok",
      branch: "feat/vrn-10",
      unread: true,
      status: "pending",
      author: "Сдача R1",
      time: "12:00",
      summary: "ok",
      body: [],
      messages: [],
      unblocks: [],
      paths: ["web/src/a.tsx"],
      timeline: [],
    },
    ...overrides,
  };
}

describe("VRN-359: unsafe green batch removal & multi-part row checkbox a11y", () => {
  it("never renders legacy data-green-batch-bar in StreamSheet even with >=2 pending items", () => {
    const qc = new QueryClient();
    const entities = [
      makeEntity({ id: "VRN-1", code: "VRN-1", number: 1, paths: ["web/src/a.tsx"] }),
      makeEntity({ id: "VRN-2", code: "VRN-2", number: 2, paths: ["web/src/b.tsx"] }),
    ];

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(StreamSheet, {
          entities,
          sheets: [{ id: "stream:root", kind: "stream" }],
          focusedSheetId: "stream:root",
          scope: "active",
          query: "",
          levels: [],
          risks: [],
          canClose: false,
          isLive: false,
          onScopeChange: () => {},
          onQueryChange: () => {},
          onLevelsChange: () => {},
          onRisksChange: () => {},
          onOpenEntity: () => {},
          onStackEntity: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );

    expect(html).not.toContain("data-green-batch-bar");
    expect(html).not.toContain("Зелёная пачка");
  });

  it("renders batch checkbox outside the clickable row button and tracks multi-part candidates", () => {
    const entity = makeEntity({ code: "VRN-10" });
    const batchState: StreamBatchState = {
      compatibleMergeBatch: null,
      greenCandidates: [
        {
          requestId: 101,
          taskId: "t-10",
          taskCode: "VRN-10",
          partKey: "R1",
          title: "Task 10",
          riskTier: "low",
          riskSource: "diff",
        },
        {
          requestId: 102,
          taskId: "t-10",
          taskCode: "VRN-10",
          partKey: "R2",
          title: "Task 10",
          riskTier: "medium",
          riskSource: "diff",
        },
      ],
      greenByTaskCode: new Map([
        [
          "VRN-10",
          [
            {
              requestId: 101,
              taskId: "t-10",
              taskCode: "VRN-10",
              partKey: "R1",
              title: "Task 10",
              riskTier: "low",
              riskSource: "diff",
            },
            {
              requestId: 102,
              taskId: "t-10",
              taskCode: "VRN-10",
              partKey: "R2",
              title: "Task 10",
              riskTier: "medium",
              riskSource: "diff",
            },
          ],
        ],
      ]),
      excludedCount: 0,
      rev: 12,
      selectedIds: new Set([101, 102]),
      allGreenSelected: true,
      selectionActive: true,
      toggleSelectAllGreen: () => {},
      toggleGreenRequest: () => {},
      toggleGreenRequests: () => {},
      clearSelection: () => {},
    };

    const html = renderToStaticMarkup(
      React.createElement(StreamEntityRow, {
        item: entity,
        variant: "waiting",
        entities: [entity],
        sheets: [{ id: "stream:root", kind: "stream" }],
        activeCollisionsByCode: new Map(),
        batchState,
        query: "",
        hoveredCodeRef: { current: null },
        onOpenEntity: () => {},
        onStackEntity: () => {},
      }),
    );

    expect(html).toContain('data-batch-green-checkbox="VRN-10"');
    expect(html).toContain('data-batch-green-parts="R1,R2"');
    // Checkbox must appear BEFORE <button> (never nested inside a button or role="button")
    const checkboxIdx = html.indexOf('type="checkbox"');
    const buttonIdx = html.indexOf("<button");
    expect(checkboxIdx).toBeGreaterThan(-1);
    expect(buttonIdx).toBeGreaterThan(checkboxIdx);
    expect(html).not.toContain('role="button"');
  });
});

describe("VRN-359: plan-check guard, return draft preservation, and footer/hotkey gating", () => {
  it("enables plan-check ONLY for pending plans with planRequestId, planRev, and artifactRef", () => {
    const entity = makeEntity({ code: "VRN-280", taskItem: { id: "reports" } as StreamEntity["taskItem"] });

    // Approved plan (verdict: "approve") must return null -> no 404
    const approvedSnap = {
      project: "fixture",
      scope: "local",
      repos: {},
      unblocks: {},
      merges: [],
      risks: {},
      data: {
        rev: 12,
        tasks: [
          {
            id: "reports",
            number: 280,
            plan: 1,
            request: 10,
            verdict: "approve",
            history: [{ id: 10, plan: 1, key: null, decision: "approve", ref: "sha256:abc" }],
          },
        ],
      },
    } as unknown as StateSnapshot;
    expect(resolvePendingPlanCheckParams(entity, approvedSnap)).toBeNull();

    // Pending plan missing artifactRef must return null
    const noRefSnap = {
      ...approvedSnap,
      data: {
        rev: 12,
        tasks: [
          {
            id: "reports",
            number: 280,
            plan: 2,
            request: 20,
            verdict: null,
            history: [{ id: 20, plan: 2, key: null, decision: "", ref: "" }],
          },
        ],
      },
    } as unknown as StateSnapshot;
    expect(resolvePendingPlanCheckParams(entity, noRefSnap)).toBeNull();

    // Pending plan with valid request, planRev, and artifactRef returns params
    const pendingSnap = {
      ...approvedSnap,
      data: {
        rev: 12,
        tasks: [
          {
            id: "reports",
            number: 280,
            plan: 2,
            request: 20,
            verdict: null,
            history: [{ id: 20, plan: 2, key: null, decision: "", ref: "sha256:deadbeef" }],
          },
        ],
      },
    } as unknown as StateSnapshot;
    expect(resolvePendingPlanCheckParams(entity, pendingSnap)).toEqual({
      planRequestId: 20,
      planRev: 2,
      artifactRef: "sha256:deadbeef",
    });
  });

  it("preserves remarks and return reason when onDecide rejects or returns false, and clears on success", async () => {
    const entity = makeEntity();
    let cleared = false;

    const failed = await submitReturnWithRemarks({
      entity,
      remarks: [{ id: "r1", source: "text", anchor: "quote", note: "Нужно исправить" }],
      reason: "Причина возврата",
      onDecide: async () => {
        throw new Error("HTTP 409 Conflict");
      },
      onSuccess: () => {
        cleared = true;
      },
    });
    expect(failed).toBe(false);
    expect(cleared).toBe(false);

    const returnedFalse = await submitReturnWithRemarks({
      entity,
      remarks: [{ id: "r1", source: "text", anchor: "quote", note: "Нужно исправить" }],
      reason: "Причина возврата",
      onDecide: (async () => false) as unknown as Parameters<typeof submitReturnWithRemarks>[0]["onDecide"],
      onSuccess: () => {
        cleared = true;
      },
    });
    expect(returnedFalse).toBe(false);
    expect(cleared).toBe(false);

    const succeeded = await submitReturnWithRemarks({
      entity,
      remarks: [{ id: "r1", source: "text", anchor: "quote", note: "Нужно исправить" }],
      reason: "Причина возврата",
      onDecide: async () => {},
      onSuccess: () => {
        cleared = true;
      },
    });
    expect(succeeded).toBe(true);
    expect(cleared).toBe(true);
  });

  it("gates standard decision footer & A/R hotkeys strictly via canUseStandardDecisionFooter", () => {
    expect(canUseStandardDecisionFooter(makeEntity())).toBe(true);
    expect(canUseStandardDecisionFooter(makeEntity({ origin: "external_human" }))).toBe(false);
    expect(canUseStandardDecisionFooter(makeEntity({ origin: "external_ai" }))).toBe(false);
    expect(canUseStandardDecisionFooter(makeEntity({ kind: "group" }))).toBe(false);
    expect(canUseStandardDecisionFooter(makeEntity({ closedStatus: "done" }))).toBe(false);
    expect(
      canUseStandardDecisionFooter(
        makeEntity({
          oobCommit: {
            id: 1,
            repo: "proj-1",
            commitSha: "a".repeat(40),
            branch: "main",
            author: "dev",
            committedAt: "2026-03-15T09:00:00Z",
            detectedAt: "2026-03-15T09:00:00Z",
            subject: "direct commit",
            files: [],
            affectedC4: [],
            affectedSpecs: [],
            affectedAdrs: [],
            activeTaskOverlaps: [],
            status: "open",
          },
        }),
      ),
    ).toBe(false);
  });
});

describe("VRN-359: MacosRebuildButton, GraphOverlay, a11y, and calibration", () => {
  it("renders MacosRebuildButton disabled with busy state during rebuild", () => {
    const vernierRebuildApp = { postMessage: () => {} };
    withWindow({ webkit: { messageHandlers: { vernierRebuildApp } } }, () => {
      const idleHtml = renderToStaticMarkup(React.createElement(MacosRebuildButton, { rebuilding: false }));
      expect(idleHtml).toContain('data-macos-rebuild-trigger="true"');
      expect(idleHtml).toContain("Обновить");
      expect(idleHtml).not.toMatch(/\sdisabled(?:=|\s|>)/);

      const busyHtml = renderToStaticMarkup(React.createElement(MacosRebuildButton, { rebuilding: true }));
      expect(busyHtml).toMatch(/\sdisabled(?:=|\s|>)/);
      expect(busyHtml).toContain('aria-busy="true"');
      expect(busyHtml).toContain('data-macos-rebuilding="true"');
      expect(busyHtml).toContain("Обновление…");
    });
  });

  it("renders waves legend, keyboard-accessible wave nodes, delete remark aria-label, plan aria-label, and merge branch", () => {
    const wavesLegend = renderToStaticMarkup(
      React.createElement(GraphOverlayLegendFooter, { embedded: false, viewMode: "waves" }),
    );
    expect(wavesLegend).toContain("Волны и связи");

    const entity = makeEntity({ code: "VRN-280" });
    const wavesHtml = renderToStaticMarkup(
      React.createElement(CausalWavesCanvas, {
        layout: {
          width: 900,
          height: 240,
          laneX: { drivers: 20, blocked: 320, independent: 640 },
          nodes: [
            {
              code: "VRN-280",
              entity,
              lane: "drivers",
              x: 20,
              y: 50,
              w: 240,
              h: 74,
              c4Ids: ["mail-ui"],
              inCount: 0,
              outCount: 1,
            },
          ],
          edges: [],
        },
        nodeMap: new Map(),
        visibleEdges: [],
        activeSelectedCode: "VRN-280",
        focusCode: null,
        connectedCodes: null,
        onHover: () => {},
        onSelect: () => {},
        onOpenEntity: () => {},
      }),
    );
    expect(wavesHtml).toContain('role="button"');
    expect(wavesHtml).toContain('tabindex="0"');
    expect(wavesHtml).toContain('aria-label="VRN-280: Задача потока"');
    expect(wavesHtml).toContain('aria-pressed="true"');

    const convHtml = renderToStaticMarkup(
      React.createElement(EntityConversation, {
        entity,
        isMutating: false,
        remarks: [{ id: "rm-1", source: "text", anchor: "цитата", note: "поправить" }],
        replyTargetId: null,
        onOpenRelatedTask: () => {},
        onSelectReplyTarget: () => {},
        onQuoteToReply: () => {},
        onUpdateRemark: () => {},
        onDeleteRemark: () => {},
        onOpenDiscrepancy: () => {},
        onAnswerQuestion: () => {},
        onDecideCritical: () => {},
        onOpenReturnDialog: () => {},
        progress: null,
        handleVerifyMessage: () => {},
        handleUseMessageInPlan: () => {},
        handleDisputeMessage: () => {},
        parentEntity: undefined,
        childEntities: [],
      }),
    );
    expect(convHtml).toContain('aria-label="Удалить замечание"');

    const dockHtml = renderToStaticMarkup(
      React.createElement(CaliperArtifactDock, {
        entity: { ...entity, hasDiff: true, parts: [] },
        blastRadius: {
          c4Nodes: [{ id: "mail-ui", label: "Mail UI", tech: "React", layer: "client" }],
          boundaries: [],
        },
        progress: { done: 1, total: 2, percent: 50 },
        hasSpecOrPlan: true,
        diffOpen: false,
        specOpen: false,
        onOpenDiffSheet: () => {},
        onOpenSpecSheet: () => {},
      }),
    );
    expect(dockHtml).toContain('data-passport-link="c4:mail-ui"');
    expect(dockHtml).toContain('data-flow-launcher="diff:VRN-280"');
    expect(dockHtml).toContain("Результат");

    const insights = computeShiftInsights([entity], {
      rev: 12,
      date: "2026-03-15",
      active_runs: [],
      priorities: [],
      merges: {
        completed_count: 1,
        recent: [
          {
            task: "VRN-280",
            branch: "feat/archive",
            sha: "a".repeat(40),
            recorded_at: "2026-03-15T09:00:00Z",
          },
        ],
      },
    } as unknown as DaySummaryResponse);
    expect(insights.events[0]?.detail).toContain("feat/archive");

    const greenBatch = computeGreenBatch([
      makeEntity({ code: "VRN-1", risk: "high" }),
      makeEntity({ code: "VRN-2", level: "L4", kind: "merge" }),
    ]);
    expect(greenBatch.compatible).toHaveLength(0);
  });
});
