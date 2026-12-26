import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { TaskActionability } from "@/api/desk/actionability";
import { GraphNodeCard } from "@/features/desk/graph-node-card";
import {
  buildGroupProgressMap,
  partitionAndSortStreamEntities,
} from "@/features/desk/stream-sheet-filters";
import { ThreadMessageCard } from "@/features/inbox/thread-message-card";
import {
  THREAD_CONTENT_VISIBILITY_THRESHOLD,
  ThreadStream,
} from "@/features/inbox/thread-stream";
import { t } from "@/lib/i18n";
import type { LayoutNode } from "@/lib/reality-graph";
import { computeEntityProgress, type StreamEntity } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
  type StreamRowVariant,
} from "./stream-entity-row";

const noop = () => {};

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-585",
    code: "VRN-585",
    number: 585,
    title: "Сделать индикаторы активной работы агентов в Потоке заметнее",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "2м",
    author: "Агент",
    summary: "test",
    branch: "feat/vrn-585-r1",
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

function renderRow(
  item: StreamEntity,
  variant: StreamRowVariant,
  overrides: Partial<StreamEntityRowProps> = {},
): string {
  return renderToStaticMarkup(
    React.createElement(StreamEntityRow, {
      item,
      variant,
      entities: overrides.entities ?? [item],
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
      ...overrides,
    }),
  );
}

describe("VRN-585: StreamEntityRow active agent work indicators", () => {
  it("renders prominent StreamLiveDot, spinning StreamLivePartBadge, surface tint, and left accent bar on unfocused live work rows", () => {
    const liveWork = makeEntity({
      runs: [
        {
          id: 778,
          part: "R1",
          branch: "feat/vrn-585-r1",
          base: "main",
          root: "/wt/vrn-585-r1",
        },
      ],
    });

    const html = renderRow(liveWork, "work");

    // Live worker row markers and surface tint (left accent bar removed in redesign)
    expect(html).toContain('data-live-worker="true"');
    expect(html).toContain("bg-info-bg/20");
    expect(html).toContain("hover:bg-info-bg/30");
    expect(html).toContain("dark:bg-info-bg/15");
    expect(html).not.toContain('data-live-worker-bar="true"');
    expect(html).not.toContain("border-l-2");
    expect(html).toContain("VRN-585");

    // Prominent StreamLiveDot with size-3 overflow-visible wrapper, ping halo, and size-2 core dot
    expect(html).toContain("size-3");
    expect(html).toContain("overflow-visible");
    expect(html).toContain("animate-ping");
    expect(html).toContain("size-2.5");
    expect(html).toContain("size-2");
    expect(html).toContain("ring-2 ring-info-fg/25");

    // StreamLivePartBadge with always-visible animate-spin Loader2 and part label
    expect(html).toContain('data-live-part-badge="true"');
    expect(html).toContain("animate-spin");
    expect(html).toContain("border-info-border");
    expect(html).toContain("bg-info-bg/90");
    expect(html).toContain("font-semibold");
    expect(html).toContain("text-[10px]");
    expect(html).toContain("<span>R1</span>");
    expect(html).not.toContain("×");
  });

  it("renders ×N multiplier in StreamLivePartBadge when multiple runs are active", () => {
    const multiRun = makeEntity({
      runs: [
        {
          id: 778,
          part: "R1",
          branch: "feat/vrn-585-r1",
          base: "main",
          root: "/wt/vrn-585-r1",
        },
        {
          id: 779,
          part: "R2",
          branch: "feat/vrn-585-r2",
          base: "main",
          root: "/wt/vrn-585-r2",
        },
      ],
    });

    const html = renderRow(multiRun, "work");
    expect(html).toContain("animate-spin");
    expect(html).toContain("<span>R1</span>");
    expect(html).toContain("<span>×2</span>");
  });

  it("keeps spinning StreamLivePartBadge visible across non-work active variants like waiting", () => {
    const liveWaiting = makeEntity({
      isPending: true,
      state: "review",
      runs: [
        {
          id: 780,
          part: "R2",
          branch: "feat/vrn-585-r2",
          base: "main",
          root: "/wt/vrn-585-r2",
        },
      ],
    });

    const html = renderRow(liveWaiting, "waiting");
    expect(html).toContain('data-live-worker="true"');
    expect(html).not.toContain('data-live-worker-bar="true"');
    expect(html).toContain('data-live-part-badge="true"');
    expect(html).toContain("animate-spin");
    expect(html).toContain("<span>R2</span>");
  });

  it("replaces live surface tint and left bar with focused indicator when a live row is focused", () => {
    const liveWork = makeEntity({
      runs: [
        {
          id: 778,
          part: "R1",
          branch: "feat/vrn-585-r1",
          base: "main",
          root: "/wt/vrn-585-r1",
        },
      ],
    });

    const html = renderRow(liveWork, "work", {
      sheets: [{ id: "entity:VRN-585", kind: "entity", code: "VRN-585" }],
      focusedSheet: { id: "entity:VRN-585", kind: "entity", code: "VRN-585" },
    });

    expect(html).toContain('data-live-worker="true"');
    expect(html).toContain("bg-info-bg/40");
    expect(html).not.toContain("bg-info-bg/20");
    expect(html).not.toContain("data-live-worker-bar");
    expect(html).toContain("animate-spin");
    expect(html).toContain("animate-ping");
  });

  it("renders neither animate-spin, animate-ping, nor data-live-worker-bar on idle or archived rows", () => {
    const idleWork = makeEntity({ runs: [] });
    const idleHtml = renderRow(idleWork, "work");

    expect(idleHtml).not.toContain("animate-spin");
    expect(idleHtml).not.toContain("animate-ping");
    expect(idleHtml).not.toContain("data-live-worker-bar");
    expect(idleHtml).not.toContain('data-live-worker="true"');
    expect(idleHtml).not.toContain("bg-info-bg/20");

    const archivedWithStaleRun = makeEntity({
      runs: [
        {
          id: 778,
          part: "R1",
          branch: "feat/vrn-585-r1",
          base: "main",
          root: "/wt/vrn-585-r1",
        },
      ],
    });
    const archiveHtml = renderRow(archivedWithStaleRun, "archive");
    expect(archiveHtml).not.toContain("animate-spin");
    expect(archiveHtml).not.toContain("animate-ping");
    expect(archiveHtml).not.toContain("data-live-worker-bar");
    expect(archiveHtml).not.toContain('data-live-worker="true"');
  });
});

describe("VRN-1175: StreamEntityRow waiting question badge", () => {
  it("omits false Answer badge for L1 waiting task without an open question", () => {
    const noQuestion = makeEntity({
      level: "L1",
      kind: "work",
      state: "needs_plan",
      isPending: false,
    });

    const html = renderRow(noQuestion, "waiting");
    expect(html).not.toContain(t("stream.statusAnswer"));
    expect(html).not.toContain(t("stream.statusPlan"));
  });

  it("omits Answer badge when question letters are already answered or obsolete", () => {
    const resolvedQuestions = makeEntity({
      level: "L1",
      kind: "work",
      state: "in_progress",
      isPending: false,
      letters: [
        {
          id: 1,
          parent: null,
          sender: "Агент",
          title: "Уточнение",
          body: "Какой вариант выбрать?",
          createdAt: "2026-12-25T00:00:00Z",
          timeLabel: "1м",
          status: "answered",
          options: ["A", "B"],
          answer: "A",
        },
        {
          id: 2,
          parent: null,
          sender: "Агент",
          title: "Старый вопрос",
          body: "Устаревший",
          createdAt: "2026-12-25T00:01:00Z",
          timeLabel: "1м",
          status: "open",
          obsolete: true,
          options: ["C", "D"],
        },
      ],
    });

    const html = renderRow(resolvedQuestions, "waiting");
    expect(html).not.toContain(t("stream.statusAnswer"));
  });

  it("renders Answer badge when waiting task has an open question", () => {
    const questionKind = makeEntity({
      level: "L1",
      kind: "question",
      isPending: true,
    });
    expect(renderRow(questionKind, "waiting")).toContain(t("stream.statusAnswer"));

    const liveOptions = makeEntity({
      level: "L2",
      kind: "review",
      isPending: true,
      liveRef: { options: ["Да", "Нет"] },
    });
    expect(renderRow(liveOptions, "waiting")).toContain(t("stream.statusAnswer"));

    const openLetterQuestion = makeEntity({
      level: "L2",
      kind: "work",
      isPending: false,
      letters: [
        {
          id: 3,
          parent: null,
          sender: "Агент",
          title: "Уточнение",
          body: "Нужен ответ",
          createdAt: "2026-12-25T00:02:00Z",
          timeLabel: "1м",
          status: "open",
          options: ["Да", "Нет"],
          answer: null,
        },
      ],
    });
    expect(renderRow(openLetterQuestion, "waiting")).toContain(
      t("stream.statusAnswer"),
    );
  });
});

function withDom(run: (ctx: { container: HTMLDivElement; root: Root }) => Promise<void>) {
  return async () => {
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
    const saved = new Map<string, PropertyDescriptor | undefined>();
    const globals: Record<string, unknown> = {
      window: dom.window, document: dom.window.document, HTMLElement: dom.window.HTMLElement,
      SVGElement: dom.window.SVGElement, Element: dom.window.Element, Node: dom.window.Node,
      navigator: dom.window.navigator, IS_REACT_ACT_ENVIRONMENT: true,
    };
    for (const [k, v] of Object.entries(globals)) {
      saved.set(k, Object.getOwnPropertyDescriptor(globalThis, k));
      Object.defineProperty(globalThis, k, { configurable: true, writable: true, value: v });
    }
    const container = dom.window.document.getElementById("root") as HTMLDivElement;
    const root = createRoot(container);
    try {
      await run({ container, root });
    } finally {
      await React.act(async () => { root.unmount(); });
      for (const [k, d] of saved.entries()) {
        if (d) Object.defineProperty(globalThis, k, d);
        else Reflect.deleteProperty(globalThis, k);
      }
      dom.window.close();
    }
  };
}

function trackGetter<T extends object, K extends keyof T>(obj: T, key: K, value: T[K]): () => number {
  let reads = 0;
  Object.defineProperty(obj, key, {
    enumerable: true, configurable: true,
    get() { reads += 1; return value; },
  });
  return () => reads;
}

function makeLetter(id: number, overrides: Partial<DeskThreadLetter> = {}): DeskThreadLetter {
  return {
    id, parent: null, sender: "Агент", title: `Msg ${id}`, body: `Тело сообщения #${id}`,
    createdAt: `2026-12-25T00:${String(id % 60).padStart(2, "0")}:00Z`,
    timeLabel: `${id}м`, status: "linked", ...overrides,
  };
}

describe("VRN-1218 R2: O(N) group progress and StreamEntityRow memoization", () => {
  it("precomputes group progress in O(N) matching computeEntityProgress and caches by array ref", () => {
    const mkGroup = (id: string, code: string, number: number) =>
      makeEntity({ id, code, number, kind: "group", state: "in_progress", taskItem: { id } as StreamEntity["taskItem"] });
    const g1 = mkGroup("task-g1", "VRN-900", 900);
    const gDone = mkGroup("task-g2", "VRN-901", 901);
    const gEmpty = mkGroup("task-g3", "VRN-902", 902);
    const entities = [
      g1, gDone, gEmpty,
      makeEntity({ id: "c1", code: "VRN-903", parentTaskId: "task-g1", state: "done" }),
      makeEntity({ id: "c2", code: "VRN-904", parentTaskId: "task-g1", state: "in_progress" }),
      makeEntity({ id: "c3", code: "VRN-905", parentTaskId: "task-g1", closedStatus: "cancelled" }),
      makeEntity({ id: "c4", code: "VRN-906", parentTaskId: "task-g2", closedStatus: "merged" }),
    ];

    const map = buildGroupProgressMap(entities);
    expect(buildGroupProgressMap(entities)).toBe(map);
    expect(map.get("task-g1")).toEqual(computeEntityProgress(g1, entities) ?? undefined);
    expect(map.get("task-g1")).toEqual({ done: 1, total: 2, percent: 50 });
    expect(map.get("task-g2")).toEqual({ done: 1, total: 1, percent: 100 });
    expect(map.has("task-g3")).toBe(false);

    const partitioned = partitionAndSortStreamEntities(entities, entities, false);
    expect(partitioned.inWork.some((e) => e.code === "VRN-900")).toBe(true);
    expect(partitioned.restArchive.some((e) => e.code === "VRN-901")).toBe(true);
  });

  it(
    "memoizes StreamEntityRow across unchanged re-renders and value-equal groupProgress without entities prop",
    withDom(async ({ container, root }) => {
      expect((StreamEntityRow as unknown as { $$typeof?: symbol }).$$typeof).toBe(Symbol.for("react.memo"));
      const item = makeEntity({ code: "VRN-910", kind: "group" });
      const getTitleReads = trackGetter(item, "title", "Группа задач");
      const baseProps: StreamEntityRowProps = {
        item, variant: "work", groupProgress: { done: 1, total: 3, percent: 33 },
        openSheetIdx: -1, isFocused: false, savedTrailCount: 0, draftRemarks: 0,
        query: "", hoveredCodeRef: { current: null }, onOpenEntity: noop, onStackEntity: noop,
      };

      await React.act(async () => { root.render(React.createElement(StreamEntityRow, baseProps)); });
      expect(container.querySelector('[data-group-progress="true"]')?.textContent).toBe("1/3");
      const readsAfterMount = getTitleReads();

      // Fresh value-equal groupProgress object must bail out via custom comparator.
      await React.act(async () => {
        root.render(React.createElement(StreamEntityRow, { ...baseProps, groupProgress: { done: 1, total: 3, percent: 33 } }));
      });
      expect(getTitleReads()).toBe(readsAfterMount);

      await React.act(async () => {
        root.render(React.createElement(StreamEntityRow, { ...baseProps, groupProgress: { done: 2, total: 3, percent: 67 } }));
      });
      expect(getTitleReads()).toBeGreaterThan(readsAfterMount);
      expect(container.querySelector('[data-group-progress="true"]')?.textContent).toBe("2/3");
    }),
  );
});

describe("VRN-1218 R2: ThreadMessageCard memoization and content-visibility: auto", () => {
  it(
    "skips re-rendering unaffected ThreadMessageCard siblings when replyTargetId changes",
    withDom(async ({ root }) => {
      expect((ThreadMessageCard as unknown as { $$typeof?: symbol }).$$typeof).toBe(Symbol.for("react.memo"));
      const letter1 = makeLetter(1);
      const letter2 = makeLetter(2);
      const getBody1Reads = trackGetter(letter1, "body", "Первое сообщение");
      const getBody2Reads = trackGetter(letter2, "body", "Второе сообщение");
      const letters = [letter1, letter2];
      const base = { taskCode: "VRN-1218", letters, onSelectReplyTarget: noop, onQuoteLetter: noop };

      await React.act(async () => { root.render(React.createElement(ThreadStream, { ...base, replyTargetId: null })); });
      const reads1AfterMount = getBody1Reads();
      const reads2AfterMount = getBody2Reads();

      await React.act(async () => { root.render(React.createElement(ThreadStream, { ...base, replyTargetId: 2 })); });
      expect(getBody1Reads()).toBe(reads1AfterMount);
      expect(getBody2Reads()).toBeGreaterThan(reads2AfterMount);
    }),
  );

  it("applies content-visibility: auto only for long threads (>= threshold) including obsolete rows", () => {
    const shortLetters = Array.from({ length: 3 }, (_, i) => makeLetter(i + 1));
    const shortHtml = renderToStaticMarkup(
      React.createElement(ThreadStream, {
        taskCode: "VRN-1218", letters: shortLetters, replyTargetId: null,
        onSelectReplyTarget: noop, onQuoteLetter: noop,
      }),
    );
    expect(shortHtml).not.toContain("[content-visibility:auto]");

    const longLetters = Array.from(
      { length: THREAD_CONTENT_VISIBILITY_THRESHOLD + 2 },
      (_, i) => makeLetter(i + 1, i === 0 ? { obsolete: true } : {}),
    );
    const longHtml = renderToStaticMarkup(
      React.createElement(ThreadStream, {
        taskCode: "VRN-1218", letters: longLetters, replyTargetId: null,
        onSelectReplyTarget: noop, onQuoteLetter: noop,
      }),
    );
    expect(longHtml).toContain("[content-visibility:auto]");
    expect(longHtml).toContain("[contain-intrinsic-size:auto_120px]");
    expect(longHtml).toContain("[contain-intrinsic-size:auto_40px]");
  });
});

describe("VRN-1218 R2: GraphNodeCard memoization and fresh callback delivery", () => {
  it(
    "skips inner re-render when only inline callbacks change while delivering latest handler on click",
    withDom(async ({ container, root }) => {
      expect((GraphNodeCard as unknown as { $$typeof?: symbol }).$$typeof).toBe(Symbol.for("react.memo"));
      const ln: LayoutNode = {
        x: 120, y: 80, column: 0, zone: "focus", isFocused: false,
        node: {
          id: "task:VRN-1218", kind: "task", layer: "work", badge: "VRN-1218", title: "Оптимизация рендера UI",
          subtitle: "", tone: "l2", sheetId: "entity:VRN-1218", integrity: "trusted", confidentiality: "public",
        },
      };
      const getTitleReads = trackGetter(ln.node, "title", "Оптимизация рендера UI");
      const clicks: string[] = [];
      const base = { ln, idx: 0, sceneWidth: 800, sceneHeight: 600, active: false, onHoverNode: noop, onSelectNode: noop, onClose: noop };

      await React.act(async () => {
        root.render(React.createElement(GraphNodeCard, { ...base, dimmed: false, onLeaveNode: () => {}, onInspectNode: () => { clicks.push("v1"); } }));
      });
      const readsAfterMount = getTitleReads();
      const btnBefore = container.querySelector('[data-graph-node="task:VRN-1218"]') as HTMLButtonElement;
      expect(btnBefore).not.toBeNull();

      await React.act(async () => {
        root.render(React.createElement(GraphNodeCard, { ...base, dimmed: false, onLeaveNode: () => {}, onInspectNode: () => { clicks.push("v2"); } }));
      });
      expect(getTitleReads()).toBe(readsAfterMount);
      expect(container.querySelector('[data-graph-node="task:VRN-1218"]')).toBe(btnBefore);

      await React.act(async () => { btnBefore.click(); });
      expect(clicks).toEqual(["v2"]);

      await React.act(async () => {
        root.render(React.createElement(GraphNodeCard, { ...base, dimmed: true, onLeaveNode: () => {}, onInspectNode: () => { clicks.push("v3"); } }));
      });
      expect(getTitleReads()).toBeGreaterThan(readsAfterMount);
    }),
  );
});

describe("VRN-1229 R1: StreamEntityRow actionability projection and single-part R1 hiding", () => {
  it("hides machine key R1 for single-part waiting rows and preserves part key for multi-part tasks", () => {
    const singlePart = makeEntity({
      level: "L2",
      kind: "review",
      isPending: true,
      state: "review_due",
      part: "R1",
      parts: [{ key: "R1", text: "Single", state: "review", paths: [], requiredChecks: [] }],
      liveRef: { taskId: "t-1", requestId: 10, partKey: "R1" },
    });
    const singleHtml = renderRow(singlePart, "waiting");
    expect(singleHtml).toContain(t("stream.statusReviewPart", { part: "" }).trim());
    expect(singleHtml).not.toContain(t("stream.statusReviewPart", { part: "R1" }));

    const multiPart = makeEntity({
      level: "L2",
      kind: "review",
      isPending: true,
      state: "review_due",
      part: "R1",
      parts: [
        { key: "R1", text: "First", state: "review", paths: [], requiredChecks: [] },
        { key: "R2", text: "Second", state: "open", paths: [], requiredChecks: [] },
      ],
      liveRef: { taskId: "t-2", requestId: 11, partKey: "R1" },
    });
    const multiHtml = renderRow(multiPart, "waiting");
    expect(multiHtml).toContain(t("stream.statusReviewPart", { part: "R1" }));
  });

  it("renders merge_blocked alarm and clean critical override from TaskActionability", () => {
    const mergeBlocked: TaskActionability = {
      task_id: "t-merge",
      lifecycle: "open",
      group: "mine",
      phase: "merge_due",
      reason: "merge_blocked",
      explanation: "Нужен rebase на main",
    };
    const blockedHtml = renderRow(
      makeEntity({ code: "VRN-1229", level: "L4", kind: "merge", isPending: true }),
      "waiting",
      { actionability: mergeBlocked, actionabilityRev: 12 },
    );
    expect(blockedHtml).toContain(t("stream.statusMergeBlocked"));
    expect(blockedHtml).toContain('data-merge-blocked-alarm="true"');
    expect(blockedHtml).toContain("Нужен rebase на main");

    const criticalRenew: TaskActionability = {
      task_id: "t-renew",
      lifecycle: "open",
      group: "other",
      phase: "blocked",
      reason: "critical_renewal_due",
    };
    const workHtml = renderRow(
      makeEntity({ code: "VRN-1230", isPending: false, state: "results_due" }),
      "work",
      { actionability: criticalRenew, actionabilityRev: 12 },
    );
    expect(workHtml).toContain("text-warning-fg");
    expect(workHtml).not.toMatch(/\bA[1-4]\b/);
  });
});

describe("VRN-1241 R2: StreamEntityRow schedule blockers", () => {
  it("renders deadlock, pending_result, and path_conflict with honest tone, title, deadlock hint, and no idle fallback", () => {
    const idle = makeEntity({ code: "VRN-1241", state: "results_due", runs: [] });
    const mk = (reason: string, blocked_by_task?: string, blocked_hint?: string): TaskActionability => ({ task_id: "t-1", lifecycle: "open", group: "other", phase: "results_due", reason, blocked_by_task, blocked_hint });
    const cases = [["schedule_deadlock", "deadlock", "Циклическая блокировка", "danger", "VRN-1242", "Цикл с VRN-1242", true], ["schedule_pending_result", "pending_result", "Ждёт слияния VRN-1200", "warning", "VRN-1200", "Ждёт VRN-1200", false], ["schedule_path_conflict", "path_conflict", "Ждёт освобождения файлов", "info", "VRN-1205", "Общие файлы: api.go", false]] as const;
    for (const [reason, kind, label, tone, peer, hint, hasLine] of cases) {
      const html = renderRow(idle, "work", { actionability: mk(reason, peer, hint), actionabilityRev: 20 });
      expect(html).toContain(`data-schedule-blocker="${kind}"`); expect(html).toContain(label); expect(html).toContain(`text-${tone}-fg`); expect(html).toContain(`bg-${tone}-fg`); expect(html).toContain(`title="${hint}"`); expect(html).not.toContain(t("stream.statusIdle")); expect(html.includes('data-schedule-deadlock-hint="true"')).toBe(hasLine);
    }
    expect(renderRow(idle, "work", { actionability: mk("schedule_deadlock", "VRN-1242"), actionabilityRev: 20 })).toContain("Взаимная блокировка с VRN-1242");
    expect(renderRow(idle, "archive", { actionability: mk("schedule_path_conflict", "VRN-1205"), actionabilityRev: 20 })).not.toContain("data-schedule-blocker=");
  }); });
