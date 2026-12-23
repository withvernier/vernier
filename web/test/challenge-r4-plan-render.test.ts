import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowItems } from "@/components/ui/plan-row-items";
import { PlanRowsView } from "@/components/ui/plan-rows-view";
import {
  hasWorkResultContent,
  resolveLatestResultMeta,
} from "@/features/desk/sheets/result-summary-helpers";
import { ProposalBody } from "@/features/task-timeline/task-timeline";
import { DeskNavContext, type DeskNavigator } from "@/lib/nav-graph";
import { parsePlanRows } from "@/lib/plan-rows";
import { INVALID_PLAN_DRAFT_ERROR } from "@/lib/proposal-plan-draft";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const noopNav: DeskNavigator = {
  openTask: () => {},
  openTaskThread: () => {},
  openReview: () => {},
  openKnowledge: () => {},
};

function makeResultEntity(body: string): StreamEntity {
  return {
    id: "task:VRN-500",
    code: "VRN-500",
    kind: "work",
    title: "Result summary test",
    state: "review",
    isPending: true,
    origin: "internal",
    branch: "main",
    parts: [{ key: "R1", body, requestId: 55, state: "review" }],
    history: [{ id: 55, key: "R1" }],
    runs: [],
    letters: [],
    paths: [],
    openspecFiles: [],
    unblocks: [],
  } as unknown as StreamEntity;
}

describe("B13 · result summary keeps reports mentioning Paths when parsePlanRows is null", () => {
  it("preserves rawSummary for non-plan reports containing Paths regardless of key casing", () => {
    const withTrailingTotal = '[{"Paths":["dist"],"count":12}]\nИтого 12 файлов.';
    const uppercaseOnly = '[{"Paths":["dist"],"count":12}]';
    const lowercaseControl = '[{"paths":["dist"],"count":12}]\nИтого 12 файлов.';

    for (const raw of [withTrailingTotal, uppercaseOnly, lowercaseControl]) {
      expect(parsePlanRows(raw)).toBeNull();
      const entity = makeResultEntity(raw);
      expect(hasWorkResultContent(entity)).toBe(true);
      const meta = resolveLatestResultMeta(entity);
      expect(meta.rawSummary).toBe(raw);
      expect(meta.summary).toContain("12");
    }
  });

  it("still excludes valid plan JSON bodies from result rawSummary", () => {
    const validPlan = '[{"Text":"Проверить сборку","Paths":["web/src/"]}]';
    expect(parsePlanRows(validPlan)).not.toBeNull();
    const meta = resolveLatestResultMeta(makeResultEntity(validPlan));
    expect(meta.rawSummary).toBe("");
  });
});

describe("B14 · Markdown dividers inside plan criteria do not erase criterion text", () => {
  it("renders criterion text surrounded by --- dividers in PlanRowsView", () => {
    const cases: Array<[string, string[]]> = [
      ["---\nСверить два отчёта\n---", ["Сверить два отчёта"]],
      [
        "---\nСверить два отчёта\n---\nСрок завтра",
        ["Сверить два отчёта", "Срок завтра"],
      ],
      [
        "---\n\nПроверить отчёт.\n\n---\nГотово.",
        ["Проверить отчёт.", "Готово."],
      ],
      [
        "---\nstatus: draft\n---\nОсновной текст",
        ["status: draft", "Основной текст"],
      ],
    ];

    for (const [text, expectedSnippets] of cases) {
      const html = renderToStaticMarkup(
        React.createElement(PlanRowsView, { rows: [{ Text: text }] }),
      );
      for (const snippet of expectedSnippets) {
        expect(html).toContain(snippet);
      }
    }
  });

  it("preserves prose between horizontal rules in MarkdownProse while still stripping YAML frontmatter", () => {
    const proseWithDividers = "---\nСверить два отчёта\n---\nСрок завтра";
    const proseHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: proseWithDividers }),
    );
    expect(proseHtml).toContain("Сверить два отчёта");
    expect(proseHtml).toContain("Срок завтра");

    const docWithFrontmatter =
      "---\nstatus: accepted\ncapabilities: [work-review]\n---\n# Заголовок ADR";
    const docHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: docWithFrontmatter }),
    );
    expect(docHtml).not.toContain("status: accepted");
    expect(docHtml).toContain("Заголовок ADR");
  });
});

describe("B17 · PlanRowItems Inputs recognize valid dynamic task keys and reject zero numbers", () => {
  it("renders button links for valid task keys (including custom prefixes and surrounding spaces) and spans for invalid keys", () => {
    const validKeys = ["RINT-42", "VRN-42", "PROJ2-7", " rint-15 ", " VRN-99 "];
    const invalidKeys = ["VRN-0", "VRN-01", "A-1", "1ABC-2", "ABCDEFGHIJK-1", "internal-id"];

    for (const task of validKeys) {
      const html = renderToStaticMarkup(
        React.createElement(
          DeskNavContext.Provider,
          { value: noopNav },
          React.createElement(PlanRowItems, {
            rows: [{ Text: "Сверка", Inputs: [{ task, part: "R1" }] }],
          }),
        ),
      );
      expect(html).toMatch(/<button\b[^>]*data-slot="plan-row-input"/);
    }

    for (const task of invalidKeys) {
      const html = renderToStaticMarkup(
        React.createElement(
          DeskNavContext.Provider,
          { value: noopNav },
          React.createElement(PlanRowItems, {
            rows: [{ Text: "Сверка", Inputs: [{ task, part: "R1" }] }],
          }),
        ),
      );
      expect(html).toMatch(/<span\b[^>]*data-slot="plan-row-input"/);
      expect(html).not.toMatch(/<button\b[^>]*data-slot="plan-row-input"/);
    }
  });

  it("normalizes trimmed uppercase task key before calling nav.openTask", async () => {
    const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>");
    const restore = overrideGlobals({
      window: dom.window,
      document: dom.window.document,
      HTMLElement: dom.window.HTMLElement,
      MouseEvent: dom.window.MouseEvent,
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    const opened: string[] = [];
    const nav: DeskNavigator = {
      ...noopNav,
      openTask: (code) => opened.push(code),
    };

    try {
      const container = dom.window.document.getElementById("root")!;
      const root = createRoot(container);
      await React.act(async () => {
        root.render(
          React.createElement(
            DeskNavContext.Provider,
            { value: nav },
            React.createElement(PlanRowItems, {
              rows: [
                {
                  Text: "Сверка",
                  Inputs: [
                    { task: " rint-42 ", part: "R1" },
                    { task: "VRN-0", part: "R1" },
                  ],
                },
              ],
            }),
          ),
        );
      });

      const buttons = container.querySelectorAll<HTMLButtonElement>(
        'button[data-slot="plan-row-input"]',
      );
      expect(buttons).toHaveLength(1);
      await React.act(async () => {
        buttons[0].click();
      });
      expect(opened).toEqual(["RINT-42"]);

      await React.act(async () => {
        root.unmount();
      });
    } finally {
      restore();
      dom.window.close();
    }
  });
});

describe("B19 · mismatched vrn-plan fence boundaries emit one diagnostic without duplicating onto the second section", () => {
  const fourTickClose =
    "```vrn-plan\n" +
    '[{"Text":"Пример"}]\n' +
    "````\n\n" +
    "```vrn-plan\n" +
    '[{"Text":"Проверить сборку"}]\n' +
    "```";

  const threeTickControl =
    "```vrn-plan\n" +
    '[{"Text":"Пример"}]\n' +
    "```\n\n" +
    "```vrn-plan\n" +
    '[{"Text":"Проверить сборку"}]\n' +
    "```";

  it("renders exactly one server-selected error with the full merged server payload and leaves the second section non-error", () => {
    for (const element of [
      React.createElement(MarkdownProse, {
        content: fourTickClose,
        allowOneClickPlanDraft: true,
      }),
      React.createElement(ProposalBody, {
        body: fourTickClose,
        allowOneClickPlanDraft: true,
      }),
    ]) {
      const html = renderToStaticMarkup(element);
      expect(html.match(/data-slot="vrn-plan-draft-error"/g) ?? []).toHaveLength(1);
      expect(html.match(/data-plan-block-role="server-selected"/g) ?? []).toHaveLength(1);
      expect(html.match(/data-plan-block-role="non-server-fence"/g) ?? []).toHaveLength(1);
      expect(html).toContain(INVALID_PLAN_DRAFT_ERROR);

      const errorBlockMatch = html.match(
        /data-slot="vrn-plan-draft-error"[\s\S]*?<pre[^>]*><code>([\s\S]*?)<\/code><\/pre>/,
      );
      expect(errorBlockMatch).not.toBeNull();
      const diagnosticSource = errorBlockMatch?.[1] ?? "";
      expect(diagnosticSource).toContain("Пример");
      expect(diagnosticSource).toContain("````");
      expect(diagnosticSource).toContain("Проверить сборку");
    }
  });

  it("keeps standard 0/1 server-selected and server-ignored matching for 3-backtick closed blocks", () => {
    const html = renderToStaticMarkup(
      React.createElement(MarkdownProse, {
        content: threeTickControl,
        allowOneClickPlanDraft: true,
      }),
    );
    expect(html.match(/data-slot="vrn-plan-draft-error"/g) ?? []).toHaveLength(0);
    expect(html.match(/data-plan-block-role="server-selected"/g) ?? []).toHaveLength(1);
    expect(html.match(/data-plan-block-role="server-ignored"/g) ?? []).toHaveLength(1);
    expect(html).toContain("Примет сервер · блок 1 из 2");
    expect(html).toContain("Игнорируется сервером · блок 2 из 2");
  });
});
