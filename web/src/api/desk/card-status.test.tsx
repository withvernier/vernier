import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { TaskActionability } from "@/api/desk/actionability";
import {
  isMergeBlocked,
  resolveCardStatus,
  resolveNextStepView,
  resolvePartStatusStyle,
  shouldDisplayPartKey,
} from "@/api/desk/card-status";
import { THEME_PRESET_BY_ID } from "@/app/theme";
import { ChatActionCardMessage } from "@/features/coordinator/chat-action-card-message";
import { CardStatusMatrix } from "@/features/design-system/card-status-matrix";
import { AgentEscalationCard } from "@/features/desk/sheets/agent-escalation-card";
import { EntitySheet } from "@/features/desk/sheets/entity-sheet";
import { EntitySheetHeader } from "@/features/desk/sheets/entity-sheet-header";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
} from "@/features/desk/stream-entity-row";
import { TaskPartsList } from "@/features/task-timeline/task-timeline-parts";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { getLocale, setLocale, t } from "@/lib/i18n";
import type { DeskNavigator } from "@/lib/nav-graph";
import { humanStateLabel } from "@/lib/stream-entity-labels";
import { entityStateMeta, type StreamEntity } from "@/lib/stream-items";

const INITIAL_LOCALE = getLocale();
const noop = () => {};
const noopNav: DeskNavigator = {
  openTask: noop,
  openTaskThread: noop,
  openReview: noop,
  openKnowledge: noop,
};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-700",
    code: "VRN-700",
    number: 700,
    title: "Status audit entity",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "5м",
    author: "Агент · desk-ui",
    summary: "",
    branch: "feat/vrn-700",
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
    hasDiff: false,
    ...overrides,
  };
}

describe("card-status unified resolver & production card layouts (ADR-0025)", () => {
  it("classifies plan_return as warning, checks_due as warning, blocked/failed as danger, and closed outcomes distinctly", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const planReturn = entityStateMeta(makeEntity({ state: "plan_return" }));
    expect(planReturn.variant).toBe("warning");
    expect(planReturn.label).toBe(t("state.planReturned"));
    expect(humanStateLabel("plan_return")).toBe(t("state.planReturned"));

    expect(entityStateMeta(makeEntity({ state: "checks_due" })).variant).toBe("warning");
    expect(entityStateMeta(makeEntity({ state: "blocked" })).variant).toBe("danger");
    expect(entityStateMeta(makeEntity({ state: "failed" })).variant).toBe("danger");
    expect(entityStateMeta(makeEntity({ state: "critical_renew" })).variant).toBe("warning");
    expect(entityStateMeta(makeEntity({ state: "critical_unauthorized" })).variant).toBe("danger");

    expect(entityStateMeta(makeEntity({ closedStatus: "cancelled" })).label).toBe(t("state.cancelled"));
    expect(entityStateMeta(makeEntity({ closedStatus: "superseded" })).label).toBe(t("state.superseded"));
    expect(
      resolveCardStatus(makeEntity({ state: "results_due", runs: [] }), humanStateLabel).variant,
    ).toBe("neutral");
  });

  it("treats canMerge=false or non-empty conflicts as blocked merge in StreamEntityRow and EntitySheetHeader", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const conflictedMerge = makeEntity({
      code: "VRN-701",
      kind: "merge",
      level: "L4",
      isPending: true,
      state: "merge_due",
      liveRef: {
        taskId: "t-701",
        merge: {
          repo: "vernier",
          source: "feat/vrn-701",
          target: "main",
          sha: "a".repeat(40),
          commits: ["a".repeat(40)],
          tasks: ["VRN-701"],
          canMerge: false,
          conflicts: ["web/src/lib/stream-items.ts"],
        },
      },
    });
    expect(isMergeBlocked(conflictedMerge.liveRef?.merge)).toBe(true);

    const rowHtml = renderToStaticMarkup(
      React.createElement(StreamEntityRow, {
        item: conflictedMerge,
        variant: "waiting",
        entities: [conflictedMerge],
        sheets: [],
        activeCollisionsByCode: new Map(),
        batchState: {
          selectionActive: false,
          greenByTaskCode: new Map(),
          selectedIds: new Set(),
          toggleGreenRequests: noop,
        } as unknown as StreamEntityRowProps["batchState"],
        query: "",
        hoveredCodeRef: { current: null },
        onOpenEntity: noop,
        onStackEntity: noop,
      }),
    );
    expect(rowHtml).toContain(t("stream.statusMergeBlocked"));
    expect(rowHtml).toContain("bg-danger-fg");
    expect(rowHtml).not.toContain(LEVEL_COLOR.L4.dot);
    expect(rowHtml).toContain('data-merge-blocked-alarm="true"');

    const headerHtml = renderToStaticMarkup(
      React.createElement(EntitySheetHeader, {
        entity: conflictedMerge,
        allEntities: [conflictedMerge],
        diffOpen: false,
        specOpen: false,
        canClose: true,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
        onCloseSheet: noop,
        onOpenCloseDialog: noop,
        lc: LEVEL_COLOR.L4,
        meta: entityStateMeta(conflictedMerge),
        hasSpecOrPlan: false,
      }),
    );
    expect(headerHtml).toContain(t("sheet.levelBadge.L4Blocked"));
    expect(headerHtml).toContain("text-danger-fg");
  });

  it("keeps gate badge visible alongside channelLabel and renders quarantine_spoke session badge", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const extPending = makeEntity({
      code: "EXT-702",
      origin: "external_ai",
      channelLabel: "Jira · BILL-702",
      level: "L2",
      isPending: true,
      state: "plan_review",
      sessionMode: "quarantine_spoke",
      liveRef: { taskId: "t-702", requestId: 55 },
    });

    const headerHtml = renderToStaticMarkup(
      React.createElement(EntitySheetHeader, {
        entity: extPending,
        allEntities: [extPending],
        diffOpen: false,
        specOpen: false,
        canClose: true,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onOpenRelatedTask: noop,
        onCloseSheet: noop,
        onOpenCloseDialog: noop,
        lc: LEVEL_COLOR.L2,
        meta: entityStateMeta(extPending),
        hasSpecOrPlan: false,
      }),
    );
    expect(headerHtml).toContain('data-header-gate-badge="true"');
    expect(headerHtml).toContain(t("sheet.levelBadge.L2Plan"));
    expect(headerHtml).toContain("Jira · BILL-702");
    expect(headerHtml).toContain('data-session-mode="quarantine_spoke"');
    expect(headerHtml).toContain(t("sheet.sessionQuarantineBadge"));
  });

  it("renders agent escalation right next to the agent message above the fold and links from thread", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const escalated = makeEntity({
      code: "VRN-705",
      number: 705,
      title: "Эскалация рядом с текстом агента",
      level: "L3",
      risk: "high",
      isPending: true,
      state: "results_due",
      part: "R1",
      markdownBody: "Нужно обновить фикстуру vectors.json в том же коммите.",
      letters: [
        {
          id: 505,
          parent: null,
          sender: "Агент · desk-ui",
          title: "Эскалация A3",
          body: "Нужно обновить фикстуру vectors.json в том же коммите.",
          createdAt: "2026-12-25T19:00:00Z",
          timeLabel: "2м",
          status: "pending",
        },
        {
          id: 506,
          parent: 505,
          sender: "Оператор",
          title: "Комментарий",
          body: "Уточни объём изменений.",
          createdAt: "2026-12-25T19:01:00Z",
          timeLabel: "1м",
          status: "open",
        },
      ],
      inboxItem: {
        id: "esc-705",
        task: "VRN-705",
        title: "Эскалация",
        kind: "review",
        level: "L3",
        risk: "high",
        riskReason: "A3",
        unread: true,
        status: "pending",
        author: "Агент · desk-ui",
        time: "2м",
        summary: "",
        body: [],
        messages: [],
        unblocks: [],
        paths: [],
        timeline: [],
      },
      liveRef: {
        taskId: "t-705",
        letterId: 505,
        critical: {
          part: "R1",
          before: "Без правки фикстур",
          change: "Правка vectors.json",
          verdict: null,
        },
      },
    });

    const cardHtml = renderToStaticMarkup(
      React.createElement(AgentEscalationCard, {
        entity: escalated,
        onAnswerQuestion: noop,
        onDecideCritical: noop,
        onOpenReturnDialog: noop,
      }),
    );
    expect(cardHtml).toContain('data-agent-escalation-card="VRN-705"');
    expect(cardHtml).toContain('data-escalation-agent-text="true"');
    expect(cardHtml).toContain("vectors.json");
    expect(cardHtml.indexOf('data-escalation-agent-text="true"')).toBeLessThan(
      cardHtml.indexOf('data-slot="critical-gate"'),
    );

    const sheetHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, {
        entity: escalated,
        allEntities: [escalated],
        remarks: [],
        replyTargetId: null,
        diffOpen: false,
        specOpen: false,
        nav: noopNav,
        canClose: true,
        onOpenDiffSheet: noop,
        onOpenSpecSheet: noop,
        onCloseSheet: noop,
        onOpenRelatedTask: noop,
        onSelectReplyTarget: noop,
        onQuoteToReply: noop,
        onAddTextRemark: noop,
        onUpdateRemark: noop,
        onDeleteRemark: noop,
        onAnswerQuestion: noop,
        onDecideCritical: noop,
        onOpenReturnDialog: noop,
        onOpenCloseDialog: noop,
      }),
    );
    expect(sheetHtml).toContain('data-agent-escalation-card="VRN-705"');
    expect(sheetHtml).toContain(t("thread.jumpToEscalation"));
  });

  it("renders distinct part tones, localized coordinator edited/superseded statuses, archive outcomes, and CardStatusMatrix", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    expect(resolvePartStatusStyle("review", false, "").tone).toBe("l2");
    expect(resolvePartStatusStyle("stale", false, "").tone).toBe("warning");
    expect(resolvePartStatusStyle("resubmit", false, "").tone).toBe("warning");
    expect(resolvePartStatusStyle("blocked", false, "").tone).toBe("danger");

    const partsHtml = renderToStaticMarkup(
      React.createElement(TaskPartsList, {
        parts: [
          { key: "R1", text: "Stale", state: "stale", paths: [], requiredChecks: [] },
          { key: "R2", text: "Blocked", state: "blocked", paths: [], requiredChecks: [] },
          { key: "R3", text: "Review", state: "review", paths: [], requiredChecks: [] },
        ],
        containerClassName: "",
        itemTextClassName: "",
        pendingIconClassName: "",
      }),
    );
    expect(partsHtml).toContain('data-part-status-tone="warning"');
    expect(partsHtml).toContain('data-part-status-tone="danger"');
    expect(partsHtml).toContain('data-part-status-tone="l2"');

    const now = new Date().toISOString();
    const baseCard = {
      confidentiality: "public",
      created_at: now,
      updated_at: now,
      dedupe_key: "k",
      priority: 1,
      proposed_action: {},
      rationale: null,
      risk_level: "low",
      state_digest: "d",
      turn_id: 1,
    };
    expect(
      renderToStaticMarkup(
        React.createElement(ChatActionCardMessage, {
          card: { ...baseCard, id: 1, kind: "plan_proposal", status: "edited", title: "Edited" },
          enabled: true,
          busyAction: null,
          onDecide: noop,
        }),
      ),
    ).toContain(t("coordinator.cardStatusEdited"));
    expect(
      renderToStaticMarkup(
        React.createElement(ChatActionCardMessage, {
          card: { ...baseCard, id: 2, kind: "dispatch_batch", status: "superseded", title: "Superseded" },
          enabled: true,
          busyAction: null,
          onDecide: noop,
        }),
      ),
    ).toContain(t("coordinator.cardStatusSuperseded"));

    const matrixHtml = renderToStaticMarkup(
      React.createElement(CardStatusMatrix, { activeTheme: THEME_PRESET_BY_ID.alabaster }),
    );
    expect(matrixHtml).toContain('data-card-status-matrix="true"');
    expect(matrixHtml).toContain('data-agent-escalation-card="VRN-405"');
  });

  it("projects unified NextStepView over ADR-0060 actionability without leaking snake_case or A1..A4 codes", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const rawStates = [
      "results_due",
      "merge_due",
      "checks_due",
      "evidence_complete",
      "needs_plan",
      "plan_return",
    ] as const;
    for (const raw of rawStates) {
      const view = resolveNextStepView(makeEntity({ state: raw, runs: [] }));
      expect(view.factLabel).not.toContain("_");
      expect(view.factLabel).not.toMatch(/\bA[1-4]\b/);
    }

    const criticalPending = makeEntity({ level: "L3", isPending: true, state: "results_due" });
    const criticalView = resolveNextStepView(criticalPending);
    expect(criticalView.factLabel).not.toMatch(/\bA[1-4]\b/);
    expect(criticalView.primaryCta?.label).toBe("Разрешить");
    expect(criticalView.primaryCta?.label).not.toContain("A3");

    const actionabilityReview: TaskActionability = {
      task_id: "t-700",
      project_id: "proj-1",
      rev: 42,
      lifecycle: "open",
      group: "mine",
      phase: "review_due",
      action_scope: "desk_operator",
      primary_part: "R1",
      primary_action: { kind: "review_result", part: "R1", task_id: "t-700", rev: 42 },
      available_actions: [{ kind: "review_result", part: "R1", task_id: "t-700", rev: 42 }],
      reason: "review_pending",
      decision_origin: "delegated_auto",
      secondary_parts: [
        { group: "other", phase: "results_due", part: "R2", reason: "running" },
      ],
    };
    const multiPartView = resolveNextStepView(
      makeEntity({ isPending: true, state: "review_due", part: "R1" }),
      actionabilityReview,
      42,
    );
    expect(multiPartView.group).toBe("mine");
    expect(multiPartView.delegatedOrigin).toBe("delegated_auto");
    expect(multiPartView.primaryCta?.command?.rev).toBe(42);
    expect(multiPartView.primaryCta?.enabled).toBe(true);
    expect(multiPartView.primaryCta?.label).toBe("Принять R1");
    expect(multiPartView.secondarySummary).toContain("R2");
    expect(multiPartView.secondarySummary).not.toContain("results_due");

    const staleRevView = resolveNextStepView(
      makeEntity({ isPending: true, state: "review_due", part: "R1" }),
      actionabilityReview,
      99,
    );
    expect(staleRevView.primaryCta?.command).toBeNull();
    expect(staleRevView.primaryCta?.enabled).toBe(false);

    const mergeBlockedActionability: TaskActionability = {
      task_id: "t-701",
      lifecycle: "open",
      group: "mine",
      phase: "merge_due",
      reason: "merge_blocked",
      explanation: "Конфликт с main",
    };
    const blockedMeta = entityStateMeta(
      makeEntity({ isPending: true, level: "L4", kind: "merge" }),
      mergeBlockedActionability,
    );
    expect(blockedMeta.variant).toBe("danger");
    const blockedView = resolveNextStepView(
      makeEntity({ isPending: true, level: "L4", kind: "merge" }),
      mergeBlockedActionability,
      42,
    );
    expect(blockedView.tone).toBe("danger");
    expect(blockedView.stopReason).toBe("Конфликт с main");
    expect(blockedView.primaryCta?.enabled).toBe(false);

    const renewView = resolveNextStepView(
      makeEntity({ isPending: true, state: "results_due" }),
      {
        task_id: "t-702",
        lifecycle: "open",
        group: "other",
        phase: "blocked",
        reason: "critical_renewal_due",
      },
    );
    expect(renewView.tone).toBe("warning");
    expect(renewView.factLabel).not.toMatch(/\bA[1-4]\b/);
    expect(renewView.stopReason).not.toBeNull();

    expect(shouldDisplayPartKey(makeEntity({ parts: [] }), "R1")).toBe(false);
    expect(
      shouldDisplayPartKey(
        makeEntity({ parts: [{ key: "R1", text: "One", state: "review", paths: [], requiredChecks: [] }] }),
        "R1",
      ),
    ).toBe(false);
    expect(
      shouldDisplayPartKey(
        makeEntity({
          parts: [
            { key: "R1", text: "One", state: "review", paths: [], requiredChecks: [] },
            { key: "R2", text: "Two", state: "open", paths: [], requiredChecks: [] },
          ],
        }),
        "R1",
      ),
    ).toBe(true);
  });

  it("maps schedule_deadlock, schedule_pending_result, and schedule_path_conflict honestly in RU and EN without idle fallback", () => {
    const idleCandidate = makeEntity({ state: "results_due", runs: [] });

    setLocale("ru", { persist: false, notifyBridge: false });

    const deadlockWithHint: TaskActionability = {
      task_id: "t-dl-1",
      lifecycle: "open",
      group: "other",
      phase: "results_due",
      reason: "schedule_deadlock",
      blocked_by_task: "VRN-812",
      blocked_hint: "Взаимное ожидание слияния с VRN-812",
    };
    const dlSpec = resolveCardStatus(idleCandidate, humanStateLabel, deadlockWithHint);
    expect(dlSpec.code).toBe("schedule_deadlock");
    expect(dlSpec.variant).toBe("danger");
    expect(dlSpec.label).toBe("Циклическая блокировка");
    expect(dlSpec.isBlocked).toBe(true);
    const dlView = resolveNextStepView(idleCandidate, deadlockWithHint);
    expect(dlView.tone).toBe("danger");
    expect(dlView.factLabel).toBe("Циклическая блокировка");
    expect(dlView.stopReason).toBe("Взаимное ожидание слияния с VRN-812");
    expect(dlView.factLabel).not.toBe(t("stream.statusIdle"));

    const dlFallbackView = resolveNextStepView(idleCandidate, {
      ...deadlockWithHint,
      blocked_hint: undefined,
    });
    expect(dlFallbackView.stopReason).toBe("Взаимная блокировка с VRN-812");

    const pendingWithTask: TaskActionability = {
      task_id: "t-pr-1",
      lifecycle: "open",
      group: "other",
      phase: "results_due",
      reason: "schedule_pending_result",
      blocked_by_task: "VRN-810",
      blocked_hint: "Ждёт завершения слияния VRN-810",
    };
    const prSpec = resolveCardStatus(idleCandidate, humanStateLabel, pendingWithTask);
    expect(prSpec.code).toBe("schedule_pending_result");
    expect(prSpec.variant).toBe("warning");
    expect(prSpec.label).toBe("Ждёт слияния VRN-810");
    const prView = resolveNextStepView(idleCandidate, pendingWithTask);
    expect(prView.tone).toBe("warning");
    expect(prView.factLabel).toBe("Ждёт слияния VRN-810");
    expect(prView.stopReason).toBe("Ждёт завершения слияния VRN-810");

    const prNoTaskView = resolveNextStepView(idleCandidate, {
      ...pendingWithTask,
      blocked_by_task: undefined,
      blocked_hint: undefined,
    });
    expect(prNoTaskView.factLabel).toBe("Ждёт слияния");
    expect(prNoTaskView.stopReason).toBeNull();

    const pathConflict: TaskActionability = {
      task_id: "t-pc-1",
      lifecycle: "open",
      group: "other",
      phase: "results_due",
      reason: "schedule_path_conflict",
      blocked_by_task: "VRN-815",
    };
    const pcSpec = resolveCardStatus(idleCandidate, humanStateLabel, pathConflict);
    expect(pcSpec.code).toBe("schedule_path_conflict");
    expect(pcSpec.variant).toBe("info");
    expect(pcSpec.label).toBe("Ждёт освобождения файлов");
    const pcView = resolveNextStepView(idleCandidate, pathConflict);
    expect(pcView.tone).toBe("info");
    expect(pcView.factLabel).toBe("Ждёт освобождения файлов");
    expect(pcView.stopReason).toBe("Общие файлы с VRN-815");

    const pcHintView = resolveNextStepView(idleCandidate, {
      ...pathConflict,
      blocked_hint: "Пересечение по api.go с VRN-815",
    });
    expect(pcHintView.stopReason).toBe("Пересечение по api.go с VRN-815");

    // Closed tasks stay closed rather than showing a schedule blocker.
    const closedSpec = resolveCardStatus(idleCandidate, humanStateLabel, {
      ...deadlockWithHint,
      lifecycle: "cancelled",
    });
    expect(closedSpec.code).toBe("cancelled");

    // English locale labels
    setLocale("en", { persist: false, notifyBridge: false });
    expect(resolveNextStepView(idleCandidate, deadlockWithHint).factLabel).toBe("Deadlock");
    expect(resolveNextStepView(idleCandidate, pendingWithTask).factLabel).toBe(
      "Waiting for VRN-810",
    );
    expect(
      resolveNextStepView(idleCandidate, {
        ...pendingWithTask,
        blocked_by_task: undefined,
      }).factLabel,
    ).toBe("Waiting for merge");
    expect(resolveNextStepView(idleCandidate, pathConflict).factLabel).toBe(
      "Waiting on shared files",
    );
  });
});
