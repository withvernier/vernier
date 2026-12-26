import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskTaskItem } from "@/api/use-desk-data";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import { LEVEL_COLOR } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";
import type { StreamCollision } from "@/lib/vernier-insights";
import {
  type ConnectionCardItem,
  DeskConnectionCard,
  formatQuietRole,
  stripInlineMarkdownTicks,
} from "./sliding/desk-connection-card";
import {
  DeskAdrStack,
  DeskConnectionsRail,
} from "./sliding/desk-connections-rail";
import type { SlidingDeskProps } from "./sliding/desk-props";
import type { SlidingDeskState } from "./sliding/use-sliding-desk";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
  type StreamRowVariant,
} from "./stream-entity-row";

const noop = () => {};
const makeEntity = (o: Partial<StreamEntity> = {}): StreamEntity =>
  ({
    id: "VRN-901",
    code: "VRN-901",
    number: 901,
    title: "P1: Тестовая задача",
    kind: "review",
    level: "L2",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: true,
    state: "review",
    unread: false,
    time: "5м",
    author: "Vernier",
    summary: "",
    branch: "main",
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
    ...o,
  }) as StreamEntity;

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

const makeCard = (o: Partial<ConnectionCardItem> = {}): ConnectionCardItem => ({
  id: "ghost-card-1",
  badge: "C4 · desk",
  title: "HTTP и обработка команд",
  subtitle: "internal/desk",
  group: "architecture",
  tone: "c4",
  nodeKind: "c4_component",
  onOpen: noop,
  ...o,
});

function collectElements(node: React.ReactNode): React.ReactElement[] {
  const out: React.ReactElement[] = [];
  const visit = (cur: React.ReactNode): void => {
    if (Array.isArray(cur)) {
      for (const item of cur) visit(item);
    } else if (React.isValidElement(cur)) {
      out.push(cur);
      if (typeof cur.type === "function") {
        visit((cur.type as (p: unknown) => React.ReactNode)(cur.props));
      } else {
        visit((cur.props as { children?: React.ReactNode }).children);
      }
    }
  };
  visit(node);
  return out;
}

describe("StreamEntityRow redesign (Packet A)", () => {
  it("renders blocked L4 merge in danger tone with alarm line and ready L4 in l4 tone", () => {
    const baseMerge = {
      repo: "v",
      target: "main",
      sha: "abc",
      commits: ["abc"],
      tasks: ["VRN-907"],
    };
    const blocked = makeEntity({
      code: "VRN-907",
      level: "L4",
      kind: "merge",
      liveRef: {
        merge: {
          ...baseMerge,
          mergeBlocked: "Нет команды L4 · workspace-rail.tsx",
        },
      },
    });
    const html = renderRow(blocked, "waiting");
    expect(html).toContain("Слияние · блок");
    expect(html).toContain("text-danger-fg");
    expect(html).toContain("bg-danger-fg");
    expect(html).not.toContain(LEVEL_COLOR.L4.dot);
    expect(html).toContain('data-merge-blocked-alarm="true"');
    expect(html).toContain("≠ Нет команды L4 · workspace-rail.tsx");

    const ready = makeEntity({
      code: "VRN-906",
      level: "L4",
      kind: "merge",
      liveRef: { merge: { ...baseMerge, canMerge: true } },
    });
    const readyHtml = renderRow(ready, "waiting");
    expect(readyHtml).toContain("Слияние");
    expect(readyHtml).not.toContain("Слияние · блок");
    expect(readyHtml).toContain("text-l4-fg");
    expect(readyHtml).not.toContain('data-merge-blocked-alarm="true"');
  });

  it("distinguishes L2 План from Приёмка R1 even when task parts are populated", () => {
    const byState = makeEntity({
      level: "L2",
      state: "plan_review",
      part: "R1",
    });
    const byReq = makeEntity({
      level: "L2",
      part: "R1",
      liveRef: { requestId: 42 },
    });
    const singlePart = makeEntity({
      level: "L2",
      part: "R1",
      parts: [],
      liveRef: { requestId: 43, partKey: "R1" },
    });
    const multiPart = makeEntity({
      level: "L2",
      part: "R1",
      parts: [
        { key: "R1", text: "Часть 1", state: "review", paths: [], requiredChecks: [] },
        { key: "R2", text: "Часть 2", state: "open", paths: [], requiredChecks: [] },
      ],
      liveRef: { requestId: 44, partKey: "R1" },
    });
    expect(renderRow(byState, "waiting")).toContain(">План<");
    expect(renderRow(byState, "waiting")).not.toContain("Приёмка R1");
    expect(renderRow(byReq, "waiting")).toContain(">План<");
    expect(renderRow(singlePart, "waiting")).toContain(">Приёмка<");
    expect(renderRow(singlePart, "waiting")).not.toContain("Приёмка R1");
    expect(renderRow(multiPart, "waiting")).toContain("Приёмка R1");
  });

  it("keeps leading level dot and active agent ping on collisions, reserving ≠ for discrepancy", () => {
    const col: StreamCollision = {
      id: "c1",
      aCode: "VRN-903",
      bCode: "MAIL-910",
      sharedPaths: ["internal/agentcli/client.go"],
      kind: "oob_overlap",
    };
    const waitingHtml = renderRow(
      makeEntity({ code: "VRN-903", level: "L2", state: "plan_review" }),
      "waiting",
      { activeCollisionsByCode: new Map([["VRN-903", [col]]]) },
    );
    expect(waitingHtml).toContain(LEVEL_COLOR.L2.dot);
    expect(waitingHtml).not.toContain("Активное пересечение файлов");
    expect(waitingHtml).toContain("≠ MAIL-910 · client.go");

    const workItem = makeEntity({
      code: "VRN-908",
      isPending: false,
      state: "in_progress",
      runs: [{ id: 1, part: "R1", branch: "b", base: "main", root: "r" }],
    });
    const workHtml = renderRow(workItem, "work", {
      activeCollisionsByCode: new Map([
        ["VRN-908", [{ ...col, aCode: "VRN-908" }]],
      ]),
    });
    expect(workHtml).toContain('aria-label="Активный агент"');

    const discHtml = renderRow(
      makeEntity({
        discrepancy: {
          summary: "Обновился вход R1",
          targetKind: "spec",
          targetId: "VRN-909",
          targetLabel: "План",
        },
      }),
      "waiting",
    );
    expect(discHtml).toContain('title="Обнаружено расхождение с реальностью"');
  });

  it("shows MAIL-* code for external signals and keeps channel/author in statusText", () => {
    const human = makeEntity({
      code: "MAIL-910",
      origin: "external_human",
      author: "Алексей · Git",
      channelLabel: "Git · main",
    });
    const ai = makeEntity({
      code: "MAIL-911",
      origin: "external_ai",
      author: "Claude",
      channelLabel: "Внешний AI · Claude",
    });
    const humanHtml = renderRow(human, "external");
    const aiHtml = renderRow(ai, "external");
    expect(humanHtml).toContain("MAIL-910");
    expect(humanHtml).toContain("Git · main");
    expect(aiHtml).toContain("MAIL-911");
    expect(aiHtml).toContain("Внешний AI · Claude");
  });

  it("renders P0 and P1 priority chips and omits default P2", () => {
    const p0 = renderRow(makeEntity({ title: "P0: Критический" }), "waiting");
    const p1 = renderRow(makeEntity({ title: "P1: Важная" }), "waiting");
    const p2 = renderRow(makeEntity({ title: "P2: Обычная" }), "work");
    expect(p0).toContain(">P0<");
    expect(p0).toContain("text-danger-fg");
    expect(p1).toContain(">P1<");
    expect(p2).not.toContain(">P2<");
    expect(p2).toContain("Обычная");
  });

  it("shows compact group progress counter in top metadata", () => {
    const group = makeEntity({
      id: "VRN-101",
      code: "VRN-101",
      kind: "group",
      isPending: false,
      state: "group",
      taskItem: { id: "grp-101" } as DeskTaskItem,
    });
    const done = makeEntity({
      id: "VRN-102",
      parentTaskId: "grp-101",
      state: "done",
      isPending: false,
    });
    const open = makeEntity({
      id: "VRN-103",
      parentTaskId: "grp-101",
      state: "in_progress",
      isPending: false,
    });
    const html = renderRow(group, "work", { entities: [group, done, open] });
    expect(html).toContain("Группа");
    expect(html).toContain('data-group-progress="true"');
    expect(html).toContain("1/2");
  });
});

describe("DeskConnectionCard & DeskConnectionsRail redesign (Packet A)", () => {
  it("strips raw markdown backticks and compresses OOB relation labels", () => {
    expect(stripInlineMarkdownTicks("Antigravity `agy` protojson")).toBe(
      "Antigravity agy protojson",
    );
    expect(formatQuietRole("прямой коммит затрагивает спеку", "SPEC")).toBe(
      "OOB",
    );
    expect(formatQuietRole("коммит мимо harness затрагивает", "C4")).toBe(
      "OOB",
    );
    expect(formatQuietRole("план затрагивает компонент", "C4")).toBe(
      "затрагивает",
    );

    const card = makeCard({
      title: "Настоящий догфудинг (Antigravity `agy` protojson)",
      subtitle: "Сравнение `client.go` и `server.go`",
      relationLabel: "прямой коммит затрагивает спеку",
    });
    const html = renderToStaticMarkup(
      React.createElement(DeskConnectionCard, { card, onHoverLinkSheet: noop }),
    );
    expect(html).toContain("Настоящий догфудинг (Antigravity agy protojson)");
    expect(html).toContain("Сравнение client.go и server.go");
    expect(html).not.toContain("`");
    expect(html).toContain(">OOB<");
    expect(html).not.toContain("прямой коммит затрагивает");
  });

  it("separates architecture ADRs into a 4-row compact stack while preserving conflict cards", () => {
    const adrs = Array.from({ length: 6 }, (_, i) =>
      makeCard({
        id: `ghost-doc-ADR-000${i + 1}`,
        badge: `ADR-000${i + 1}`,
        title: `Решение \`tick-${i + 1}\` номер ${i + 1}`,
        group: "architecture",
        tone: "l2",
        nodeKind: "adr",
      }),
    );
    const conflict = makeCard({
      id: "ghost-ev-MAIL-910",
      badge: "MAIL-910",
      title: "fix(cli): Bearer token",
      relationLabel: "параллельная правка: internal/agentcli/client.go",
      group: "conflict",
      tone: "danger",
      nodeKind: "task",
    });
    const c4 = makeCard({ id: "ghost-c4-desk", badge: "C4 · desk" });
    const allItems = [conflict, c4, ...adrs];
    const props = {
      sheets: [{ id: "entity:VRN-903", kind: "entity", code: "VRN-903" }],
      onHoverLinkSheet: noop,
      onOpenZones: noop,
    } as unknown as SlidingDeskProps;
    const state = {
      showArchivedConnections: false,
      setShowArchivedConnections: noop,
      ghostColRef: { current: null },
      flowSyncRef: { current: null },
      overlayOpen: false,
      showGhostColumn: true,
      trackWidth: 1200,
      ghostContext: {
        key: "task:VRN-903:all",
        anchorSheetId: "entity:VRN-903",
        heading: "Связано с VRN-903",
        allItems,
        items: allItems,
        archived: { count: 0, items: [] },
      },
    } as unknown as SlidingDeskState;

    const railHtml = renderToStaticMarkup(
      React.createElement(DeskConnectionsRail, { props, state }),
    );
    expect(railHtml).toContain('data-flow-ghost-id="ghost-ev-MAIL-910"');
    expect(railHtml).toContain('data-flow-ghost-tone="danger"');
    expect(railHtml).toContain('data-flow-ghost-id="ghost-c4-desk"');
    expect(railHtml).toContain('data-adr-stack="true"');
    expect(railHtml).toContain("ADR-0001");
    expect(railHtml).toContain("ADR-0004");
    expect(railHtml).toContain("Решение tick-1 номер 1");
    expect(railHtml).not.toContain("`");
    expect(railHtml).not.toContain("ADR-0005");
    expect(railHtml).toContain("Показать ещё 2 ADR ▾");

    let openedId = "";
    let toggled = 0;
    const expandedTree = DeskAdrStack({
      cards: adrs.map((c) => ({ ...c, onOpen: () => void (openedId = c.id) })),
      expanded: true,
      onToggleExpanded: () => void (toggled += 1),
      onHoverLinkSheet: noop,
    });
    const expandedHtml = renderToStaticMarkup(expandedTree);
    expect(expandedHtml).toContain("ADR-0006");
    expect(expandedHtml).toContain("Свернуть ADR ▴");
    const els = collectElements(expandedTree);
    const click = (k: string, v: string) =>
      (
        els.find((e) => (e.props as Record<string, unknown>)[k] === v)!
          .props as { onClick: () => void }
      ).onClick();
    click("data-adr-row", "ADR-0006");
    click("data-adr-toggle", "true");
    expect(openedId).toBe("ghost-doc-ADR-0006");
    expect(toggled).toBe(1);
  });

  it("styles P0/P1 pills, green готово badge in StreamEntityRow, and amber preflight banner in PlanMergeWarnings", () => {
    const p0Html = renderRow(makeEntity({ title: "P0: Срочно" }), "waiting");
    const p1Html = renderRow(makeEntity({ title: "P1: Важно" }), "waiting");
    expect(p0Html).toContain("border-danger-border/80 bg-danger-bg/80");
    expect(p1Html).toContain("border-border-subtle bg-surface-subtle");

    const readyHtml = renderRow(
      makeEntity({ time: "готово", level: "L4" }),
      "waiting",
    );
    expect(readyHtml).toContain("font-semibold text-success-fg");
    expect(readyHtml).toContain(">готово<");

    const warnHtml = renderToStaticMarkup(
      React.createElement(PlanMergeWarnings, {
        warnings: [
          {
            code: "merge_check_unavailable",
            part: "R1",
            path: "~/.vernier/merge-checks/local.json",
            message:
              "Сценарий «go test ./internal/desk» не найден в merge-checks.",
            candidates: ["go test ./internal/desk ./internal/agentcli"],
          },
        ],
      }),
    );
    expect(warnHtml).toContain("Предупреждение перед слиянием");
    expect(warnHtml).not.toContain("A4 preflight");
    expect(warnHtml).toContain("bg-warning-bg/65");
    expect(warnHtml).toContain(
      "rounded border border-warning-border/60 bg-surface/85 px-1.5 py-0.5 font-mono text-[11px] text-foreground",
    );
    expect(warnHtml).toContain(">go test ./internal/desk<");
    expect(warnHtml).toContain(">go test ./internal/desk ./internal/agentcli<");
  });
});
