import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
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
