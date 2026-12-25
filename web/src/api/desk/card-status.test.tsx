import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  isMergeBlocked,
  resolveCardStatus,
  resolvePartStatusStyle,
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
});
