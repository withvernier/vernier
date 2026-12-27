import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { StreamEntity } from "@/lib/stream-items";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
  type StreamRowVariant,
} from "./stream-entity-row";

const noop = () => {};

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-1350",
    code: "VRN-1350",
    number: 1350,
    title: "Вернуть компактный бейджик с номером задачи в Потоке",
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
    branch: "work/vrn-1350-r1",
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

function renderTaskCodeBadge(
  item: StreamEntity,
  variant: StreamRowVariant,
  overrides: Partial<StreamEntityRowProps> = {},
): { text: string | null; classes: string[] } {
  const html = renderToStaticMarkup(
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
  const dom = new JSDOM(html);
  try {
    const badge = dom.window.document.querySelector(
      '[data-task-code-badge="true"]',
    );
    expect(badge).not.toBeNull();
    return {
      text: badge?.textContent ?? null,
      classes: (badge?.getAttribute("class") ?? "")
        .split(/\s+/)
        .filter(Boolean),
    };
  } finally {
    dom.window.close();
  }
}

const BASE_PILL_CLASSES = [
  "inline-flex",
  "shrink-0",
  "items-center",
  "rounded-md",
  "border",
  "px-1.5",
  "py-0",
  "font-mono",
  "text-[10px]",
  "leading-[15px]",
  "tabular-nums",
];

describe("VRN-1350: StreamRowPassportMeta task code pill badge", () => {
  it("renders a compact monospace pill badge with exact item.code for work and waiting rows", () => {
    for (const [variant, code] of [
      ["work", "VRN-1350"],
      ["waiting", "VRN-1351"],
    ] as const) {
      const { text, classes } = renderTaskCodeBadge(
        makeEntity({
          id: code,
          code,
          isPending: variant === "waiting",
          state: variant === "waiting" ? "review" : "in_progress",
        }),
        variant,
      );

      expect(text).toBe(code);
      for (const cls of BASE_PILL_CLASSES) {
        expect(classes).toContain(cls);
      }
      expect(classes).toContain("border-border-subtle");
      expect(classes).toContain("bg-surface-subtle/80");
      expect(classes).toContain("font-medium");
      expect(classes).toContain("text-foreground/90");
    }
  });

  it("renders muted pill styling for unfocused archive rows", () => {
    const { text, classes } = renderTaskCodeBadge(
      makeEntity({
        id: "VRN-1352",
        code: "VRN-1352",
        state: "done",
        closedStatus: "merged",
      }),
      "archive",
    );

    expect(text).toBe("VRN-1352");
    for (const cls of BASE_PILL_CLASSES) {
      expect(classes).toContain(cls);
    }
    expect(classes).toContain("border-border-subtle/80");
    expect(classes).toContain("bg-surface-subtle/60");
    expect(classes).toContain("font-medium");
    expect(classes).toContain("text-muted-foreground/85");
  });

  it("highlights the task code pill with focused info styling when the row is focused", () => {
    for (const [variant, code] of [
      ["work", "VRN-1353"],
      ["waiting", "VRN-1354"],
      ["archive", "VRN-1355"],
    ] as const) {
      const sheet = {
        id: `entity:${code}`,
        kind: "entity" as const,
        code,
      };
      const { text, classes } = renderTaskCodeBadge(
        makeEntity({ id: code, code }),
        variant,
        {
          sheets: [sheet],
          focusedSheet: sheet,
        },
      );

      expect(text).toBe(code);
      for (const cls of BASE_PILL_CLASSES) {
        expect(classes).toContain(cls);
      }
      expect(classes).toContain("border-info-border");
      expect(classes).toContain("bg-info-bg/90");
      expect(classes).toContain("font-semibold");
      expect(classes).toContain("text-info-fg");
      expect(classes).not.toContain("text-muted-foreground/85");
    }
  });

  it("preserves non-VRN item codes such as MAIL-* inside the badge", () => {
    const { text, classes } = renderTaskCodeBadge(
      makeEntity({
        id: "MAIL-42",
        code: "MAIL-42",
        origin: "external_human",
      }),
      "external",
    );

    expect(text).toBe("MAIL-42");
    expect(classes).toContain("rounded-md");
    expect(classes).toContain("border");
  });
});
