import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { MergeBatchResponse } from "@/api/generated/model";
import {
  attachDeskSSE,
  getLiveFallbackPollMs,
  SSE_FALLBACK_POLL_MS,
  type DeskEventSourceLike,
} from "@/api/use-desk-data";
import { deriveLiveConnectionState, LiveConnectionBanner } from "@/app";
import { TooltipProvider } from "@/components/ui/tooltip";
import { CoordinatorHeaderPillView } from "@/features/coordinator/coordinator-header-pill";
import { ChatLiveAgentsDock } from "@/features/coordinator/chat-live-agents-dock";
import { ChatSettingsDrawer } from "@/features/coordinator/chat-settings-drawer";
import type { CoordinatorStatusResponse } from "@/features/coordinator/types";
import { BatchMergeResultList } from "@/features/desk/batch-merge-dialog";
import { EntityGitImpact } from "@/features/desk/sheets/entity-git-impact";
import { VernierCaliperBar } from "@/features/desk/sheets/vernier-caliper-bar";
import { notifyOobDriftOutcome } from "@/features/desk/sliding/desk-task-footer";
import type { StreamEntity } from "@/lib/stream-items";
import {
  computeEntityCalibration,
  computeGreenBatch,
} from "@/lib/vernier-insights/calibration";

class FakeSSE implements DeskEventSourceLike {
  onopen: ((ev: Event) => unknown) | null = null;
  onerror: ((ev: Event) => unknown) | null = null;
  onmessage: ((ev: MessageEvent) => unknown) | null = null;
  closed = false;
  addEventListener() {}
  removeEventListener() {}
  close() {
    this.closed = true;
  }
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-408",
    code: "VRN-408",
    number: 408,
    title: "Anti-illusion guard",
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
    branch: "feat/vrn-408",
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

function makeCoordinatorStatus(
  overrides: Partial<CoordinatorStatusResponse> = {},
): CoordinatorStatusResponse {
  return {
    mode: "armed",
    max_parallel: 2,
    wave_budget: 6,
    wave_used: 1,
    default_profile: "codex",
    paused_by_breaker: false,
    rev: 42,
    active_count: 1,
    ready_count: 0,
    stalled_count: 0,
    dispatches: [],
    waiting: [],
    runners: [],
    ...overrides,
  };
}

describe("Anti-illusion UI Tri-State guards (VRN-408 R1)", () => {
  describe("1. Live connection & SSE disconnect", () => {
    it("shows green Live dot ONLY when sseConnected && liveReady && !liveError", () => {
      const verified = deriveLiveConnectionState({
        dataMode: "live",
        sseConnected: true,
        liveReady: true,
        liveError: false,
      });
      expect(verified.tone).toBe("verified");
      expect(verified.dotClass).toBe("bg-success-fg");
      expect(verified.showDisconnectBanner).toBe(false);

      // SSE drop while liveReady is still true MUST NOT stay green
      const disconnected = deriveLiveConnectionState({
        dataMode: "live",
        sseConnected: false,
        liveReady: true,
        liveError: false,
      });
      expect(disconnected.tone).toBe("degraded");
      expect(disconnected.dotClass).not.toContain("bg-success-fg");
      expect(disconnected.dotClass).toContain("bg-warning-fg");
      expect(disconnected.showDisconnectBanner).toBe(true);

      const bannerHtml = renderToStaticMarkup(
        React.createElement(LiveConnectionBanner, { state: disconnected }),
      );
      expect(bannerHtml).toContain('data-live-connection-badge="disconnected"');
      expect(bannerHtml).toContain("SSE разорван");
      expect(bannerHtml).not.toContain("bg-success-");

      // liveError MUST show red error banner even if SSE claims connected
      const errored = deriveLiveConnectionState({
        dataMode: "live",
        sseConnected: true,
        liveReady: true,
        liveError: true,
      });
      expect(errored.tone).toBe("error");
      expect(errored.dotClass).toContain("bg-danger-fg");
      expect(errored.dotClass).not.toContain("bg-success-fg");
      expect(errored.showDisconnectBanner).toBe(true);

      const errorBannerHtml = renderToStaticMarkup(
        React.createElement(LiveConnectionBanner, { state: errored }),
      );
      expect(errorBannerHtml).toContain('data-live-connection-badge="error"');
      expect(errorBannerHtml).toContain("bg-danger-bg");
    });

    it("enables 5s fallback polling when SSE is disconnected and invalidates state+knowledge on reconnect", () => {
      expect(getLiveFallbackPollMs("live", false)).toBe(SSE_FALLBACK_POLL_MS);
      expect(SSE_FALLBACK_POLL_MS).toBe(5_000);
      expect(getLiveFallbackPollMs("live", true)).toBe(false);
      expect(getLiveFallbackPollMs("demo", false)).toBe(false);

      const source = new FakeSSE();
      let stateCalls = 0;
      let knowledgeCalls = 0;
      const states: boolean[] = [];

      const detach = attachDeskSSE(source, {
        invalidateState: () => {
          stateCalls += 1;
        },
        invalidateKnowledge: () => {
          knowledgeCalls += 1;
        },
        onConnectionChange: (c) => states.push(c),
      });

      // Initial open does not double-fetch
      source.onopen?.(new Event("open"));
      expect(states).toEqual([true]);
      expect(stateCalls).toBe(0);
      expect(knowledgeCalls).toBe(0);

      // Disconnect followed by reconnect MUST invalidate both state and knowledge
      source.onerror?.(new Event("error"));
      expect(states).toEqual([true, false]);

      source.onopen?.(new Event("open"));
      expect(states).toEqual([true, false, true]);
      expect(stateCalls).toBe(1);
      expect(knowledgeCalls).toBe(1);

      detach();
    });
  });

  describe("2. Coordinator header pill & overlay error / breaker / config_error", () => {
    const renderPill = (opts: {
      status: CoordinatorStatusResponse | null;
      enabled?: boolean;
      isError?: boolean;
    }) =>
      renderToStaticMarkup(
        React.createElement(
          TooltipProvider,
          null,
          React.createElement(CoordinatorHeaderPillView, {
            status: opts.status,
            enabled: opts.enabled ?? true,
            isError: opts.isError,
            busyAction: null,
            onSelectMode: () => {},
            onRefreshPlan: () => {},
            onStopAll: () => {},
            onOpenCoordinator: () => {},
          }),
        ),
      );

    const renderOverlay = (opts: { status: CoordinatorStatusResponse | null; enabled?: boolean; isError?: boolean }) => {
      const noop = () => {};
      const enabled = opts.enabled ?? true;
      return renderToStaticMarkup(
        React.createElement(
          React.Fragment, null,
          React.createElement(ChatLiveAgentsDock, { status: opts.status, runners: [], defaultProfile: "codex", enabled, isError: opts.isError, busyAction: null }),
          React.createElement(ChatSettingsDrawer, { section: "settings", onSectionChange: noop, status: opts.status, runners: [], defaultProfile: "codex", enabled, busyAction: null, onClose: noop, onSetMode: noop, onRefreshPlan: noop, onStopAll: noop, onRetryDispatch: noop, onSaveRunners: noop, onDryRun: async () => null }),
        ),
      );
    };

    it("shows explicit danger status on pill and overlay when isError=true (never calm 'Выкл' or green)", () => {
      const pillHtml = renderPill({ status: null, isError: true });
      expect(pillHtml).toContain('data-coordinator-health="error"');
      expect(pillHtml).toContain('data-coordinator-badge="error"');
      expect(pillHtml).toContain("bg-danger-fg");
      expect(pillHtml).toContain("Ошибка");
      expect(pillHtml).not.toContain("Выкл");
      expect(pillHtml).not.toContain("bg-success-fg");

      const overlayHtml = renderOverlay({ status: null, isError: true });
      expect(overlayHtml).toContain('data-chat-dock-status="error"');
      expect(overlayHtml).toContain('data-chat-live-dock="true"');
      expect(overlayHtml).toContain("Ошибка связи");
    });

    it("shows visible warning breaker status on pill and overlay when paused_by_breaker=true", () => {
      const breakerStatus = makeCoordinatorStatus({
        mode: "paused",
        paused_by_breaker: true,
        pause_reason: "3 сбоя подряд",
        active_count: 1,
      });

      const pillHtml = renderPill({ status: breakerStatus });
      expect(pillHtml).toContain('data-coordinator-health="breaker"');
      expect(pillHtml).toContain('data-coordinator-badge="breaker"');
      expect(pillHtml).toContain("bg-warning-fg");
      expect(pillHtml).toContain("border-warning-border/80 text-warning-fg");
      expect(pillHtml).toContain("Пауза · breaker");
      expect(pillHtml).not.toContain('data-coordinator-badge="active"');

      const overlayHtml = renderOverlay({ status: breakerStatus });
      expect(overlayHtml).toContain('data-chat-dock-status="breaker"');
      expect(overlayHtml).toContain('data-chat-settings-breaker="true"');
      expect(overlayHtml).toContain("3 сбоя подряд");
    });

    it("shows explicit danger config-error status on pill and overlay when config_error is set", () => {
      const cfgErrStatus = makeCoordinatorStatus({
        mode: "armed",
        config_error: "invalid runner profile",
      });

      const pillHtml = renderPill({ status: cfgErrStatus });
      expect(pillHtml).toContain('data-coordinator-health="config-error"');
      expect(pillHtml).toContain('data-coordinator-badge="error"');
      expect(pillHtml).toContain("bg-danger-fg");
      expect(pillHtml).toContain("border-danger-border/80 text-danger-fg");
      expect(pillHtml).not.toContain('data-coordinator-badge="active"');

      const overlayHtml = renderOverlay({ status: cfgErrStatus });
      expect(overlayHtml).toContain('data-chat-dock-status="config-error"');
      expect(overlayHtml).toContain("Ошибка конфигурации");
      expect(overlayHtml).toContain('data-chat-live-dock="true"');
    });
  });

  describe("3. Calibration, VernierCaliperBar, and computeGreenBatch", () => {
    it("never marks planCheck=null as calibrated or green 0.00", () => {
      const entity = makeEntity({
        code: "VRN-408",
        paths: ["web/src/app.tsx"],
      });
      const cal = computeEntityCalibration({
        entity,
        allEntities: [entity],
        planCheck: null,
      });
      expect(cal.status).toBe("pending");
      const scopeAxis = cal.axes.find((a) => a.id === "scope");
      expect(scopeAxis?.status).toBe("pending");
      expect(scopeAxis?.reality).not.toContain("✓");

      const noop = () => {};
      const barBase = { entity, blastRadius: { c4Nodes: [], boundaries: [] }, hasSpecOrPlan: true, diffOpen: false, specOpen: false, onOpenDiffSheet: noop, onOpenSpecSheet: noop, onOpenRelatedTask: noop };
      expect(renderToStaticMarkup(React.createElement(VernierCaliperBar, { ...barBase, calibration: cal }))).toBe("");

      const pendingWithOverlap = {
        ...cal,
        plannedOverlaps: [{ id: "ov-1", kind: "planned_overlap" as const, aCode: "VRN-408", bCode: "VRN-409", sharedPaths: ["web/src/app.tsx"] }],
      };
      const barHtml = renderToStaticMarkup(React.createElement(VernierCaliperBar, { ...barBase, calibration: pendingWithOverlap }));
      expect(barHtml).toContain('data-calibration-status="pending"');
      expect(barHtml).toContain("lucide-clock");
      expect(barHtml).not.toContain("lucide-circle-check");
      expect(barHtml).not.toContain("0.00");
    });

    it("never marks L4 merge with empty evidence as calibrated", () => {
      const l4Entity = makeEntity({
        code: "VRN-409",
        level: "L4",
        kind: "merge",
        liveRef: {
          merge: {
            repo: "vernier",
            target: "main",
            sha: "a".repeat(40),
            source: "feat/vrn-409",
            targetHead: "b".repeat(40),
            commits: ["a".repeat(40)],
            tasks: ["VRN-409"],
            updateCheckout: true,
            canMerge: true,
            conflicts: [],
            warnings: [],
          },
          evidence: [],
        },
      });
      const cal = computeEntityCalibration({
        entity: l4Entity,
        allEntities: [l4Entity],
        planCheck: {
          base: "main",
          pinned: 1,
          sha: "a".repeat(40),
          changed: 1,
          outside: [],
          mismatches: [],
          directories: [],
        },
      });
      expect(cal.status).toBe("pending");
      const evAxis = cal.axes.find((a) => a.id === "evidence");
      expect(evAxis?.status).toBe("pending");
    });

    it("never marks oobCommit with reflexionOk=null as calibrated", () => {
      const oobEntity = makeEntity({
        code: "OOB-1",
        oobCommit: {
          id: 1,
          repo: "vernier",
          commitSha: "c".repeat(40),
          branch: "main",
          author: "dev",
          committedAt: "2026-12-17T00:00:00Z",
          subject: "direct commit",
          status: "open",
          detectedAt: "2026-12-17T00:01:00Z",
          files: ["web/src/app.tsx"],
          affectedC4: ["ui-desk"],
          affectedSpecs: [],
          affectedAdrs: [],
          activeTaskOverlaps: [],
          reflexionOk: null,
        },
      });
      const cal = computeEntityCalibration({
        entity: oobEntity,
        allEntities: [oobEntity],
        planCheck: {
          base: "main",
          pinned: 1,
          sha: "a".repeat(40),
          changed: 1,
          outside: [],
          mismatches: [],
          directories: [],
        },
        // even with passed evidence, null reflexionOk must remain pending
      });
      expect(cal.status).toBe("pending");
      const reflexionAxis = cal.axes.find((a) => a.id === "reflexion");
      expect(reflexionAxis?.status).toBe("pending");
    });

    it("excludes pending (unverified) entities from computeGreenBatch and only accepts calibrated", () => {
      const unverifiedPending = makeEntity({
        code: "VRN-501",
        paths: ["web/src/app.tsx"], // planCheck is null -> pending
      });
      const emptyNoChecks = makeEntity({
        code: "VRN-502",
        paths: [],
        parts: [],
      });
      const genuinelyCalibrated = makeEntity({
        code: "VRN-503",
        paths: [],
        parts: [
          {
            key: "R1",
            text: "Verified part",
            body: "",
            state: "submitted",
            paths: [],
            requiredChecks: ["bun test"],
            testGuardPassed: true,
          },
        ],
        liveRef: {
          evidence: [
            {
              scenario: "bun test",
              status: "passed",
              required: true,
            },
          ],
        },
      });

      const batch = computeGreenBatch([
        unverifiedPending,
        emptyNoChecks,
        genuinelyCalibrated,
      ]);

      expect(batch.compatible.map((e) => e.code)).toEqual(["VRN-503"]);
      expect(batch.heldBack.map((h) => h.entity.code)).toEqual(["VRN-501", "VRN-502"]);
      expect(batch.heldBack[0]?.reason).toContain("Не проверено");
      expect(batch.heldBack[1]?.reason).toContain("Не проверено");
    });
  });

  describe("4. OOB reflexion_ok=null in EntityGitImpact and DeskTaskFooter", () => {
    it("renders warning unverified state (not green or CheckCircle2) when reflexion_ok is null", () => {
      const oobEntity = makeEntity({
        code: "OOB-2",
        oobCommit: {
          id: 2,
          repo: "vernier",
          commitSha: "d".repeat(40),
          branch: "main",
          author: "dev",
          committedAt: "2026-12-17T00:00:00Z",
          subject: "direct commit",
          status: "open",
          detectedAt: "2026-12-17T00:01:00Z",
          files: ["web/src/app.tsx"],
          affectedC4: ["ui-desk"],
          affectedSpecs: ["old-spec"],
          affectedAdrs: ["ADR-9876"],
          activeTaskOverlaps: [],
          reflexionOk: null,
        },
      });

      const renderImpact = (affected: {
        affected_c4?: string[];
        affected_specs?: string[];
        affected_adrs?: string[];
      }) =>
        renderToStaticMarkup(
          React.createElement(EntityGitImpact, {
            entity: oobEntity,
            onOpenRelatedTask: () => {},
            oobFilesExpanded: false,
            setOobFilesExpanded: () => {},
            driftChecking: false,
            driftResult: {
              id: 2,
              commit_sha: "d".repeat(40),
              reflexion_ok: null,
              divergences: [],
              absences: [],
              stale_claims: [],
              ...affected,
            },
            driftError: null,
            handleCheckOobDrift: async () => {},
            openDocLink: () => {},
            openC4Link: () => {},
          }),
        );

      const html = renderImpact({});
      expect(html).toContain("ui-desk");
      expect(html).toContain("old-spec");
      expect(html).toContain("ADR-9876");

      const refreshed = renderImpact({
        affected_c4: [],
        affected_specs: [],
        affected_adrs: [],
      });
      expect(refreshed).not.toContain("ui-desk");
      expect(refreshed).not.toContain("old-spec");
      expect(refreshed).not.toContain("ADR-9876");

      expect(html).toContain('data-oob-reflexion-state="unverified"');
      expect(html).toContain('data-oob-drift-status="unverified"');
      expect(html).not.toContain("✓ C4 OK");
      expect(html).not.toContain("lucide-circle-check");
      const driftSection = html.slice(
        html.indexOf('data-oob-drift-result="true"'),
      );
      expect(driftSection).toContain("text-warning-fg");
      expect(driftSection).toContain("lucide-triangle-alert");
      expect(driftSection).not.toContain("text-success-fg");
    });

    it("never fires toast.success when reflexion_ok is null or false", () => {
      const calls: Array<{ kind: "success" | "warning"; msg: string }> = [];
      const mockNotifier = {
        success: (msg: unknown) => {
          calls.push({ kind: "success", msg: String(msg) });
          return "";
        },
        warning: (msg: unknown) => {
          calls.push({ kind: "warning", msg: String(msg) });
          return "";
        },
      } as unknown as Parameters<typeof notifyOobDriftOutcome>[1];

      expect(notifyOobDriftOutcome(null, mockNotifier)).toBe("unverified");
      expect(notifyOobDriftOutcome(undefined, mockNotifier)).toBe("unverified");
      expect(notifyOobDriftOutcome(false, mockNotifier)).toBe("drift");
      expect(calls.every((c) => c.kind === "warning")).toBe(true);

      expect(notifyOobDriftOutcome(true, mockNotifier)).toBe("verified");
      expect(calls[calls.length - 1]?.kind).toBe("success");
    });
  });

  describe("5. BatchMergeDialog verified=false", () => {
    const baseResult: MergeBatchResponse = {
      merged: true,
      mode: "fast_forward",
      requestCount: 1,
      mergedCount: 2,
      target: "main",
      targetHead: "e".repeat(40),
      verified: false,
      mergedItems: [
        {
          source: "feat/vrn-1",
          sha: "1".repeat(40),
          tasks: ["VRN-1"],
        },
      ],
    };

    it("renders warning status instead of green success when verified=false", () => {
      const html = renderToStaticMarkup(
        React.createElement(BatchMergeResultList, { result: baseResult }),
      );
      expect(html).toContain('data-batch-merge-verified="false"');
      expect(html).toContain('data-batch-merge-item-status="unverified"');
      expect(html).toContain("border-warning-border/80");
      expect(html).toContain("bg-warning-bg/60");
      expect(html).toContain("text-warning-fg");
      expect(html).toContain("Не подтверждено в Git");
      expect(html).not.toContain("border-success-border");
      expect(html).not.toContain("bg-success-bg");
      expect(html).not.toContain("text-success-fg");
    });

    it("renders green success only when verified=true", () => {
      const html = renderToStaticMarkup(
        React.createElement(BatchMergeResultList, {
          result: { ...baseResult, verified: true },
        }),
      );
      expect(html).toContain('data-batch-merge-verified="true"');
      expect(html).toContain('data-batch-merge-item-status="merged"');
      expect(html).toContain("border-success-border/80");
      expect(html).toContain("text-success-fg");
      expect(html).toContain("Подтверждено в Git");
    });
  });
});
