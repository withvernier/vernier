import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { fromMarkdown } from "mdast-util-from-markdown";
import { resolveLatestResultMeta } from "@/features/desk/sheets/result-summary-helpers";
import { ThreadMessageCard } from "@/features/inbox/thread-message-card";
import { ProposalBody } from "@/features/task-timeline/task-timeline";
import { splitProposal } from "@/features/task-timeline/timeline";
import { parsePlanRows, summarizePlanOrText } from "@/lib/plan-rows";
import {
  INVALID_PLAN_DRAFT_ERROR,
  extractProposalPlanDraft,
  hasServerProposalPlanFence,
} from "@/lib/proposal-plan-draft";

const fence = (payload: string, indent = "") =>
  `\`\`\`vrn-plan\n${payload}\n\`\`\``
    .split("\n")
    .map((line) => `${indent}${line}`)
    .join("\n");

describe("R4 challenge · B1 strict int64 Source parsing and precision", () => {
  it("rejects float/scientific/overflow Source tokens and preserves exact int64 digits", () => {
    for (const bad of ["1.0", "101.0", "1e2", "1.5", "9223372036854775808", "-9223372036854775809"]) {
      const payload = `[{"Text":"Документ","Source":${bad}}]`;
      const draft = extractProposalPlanDraft(fence(payload));
      expect(draft.found).toBe(true);
      expect(draft.rows).toBeNull();
      expect(draft.error).toBe(INVALID_PLAN_DRAFT_ERROR);
      expect(parsePlanRows(payload)).toBeNull();
    }

    const safePayload = '[{"Text":"Документ","Source":101}]';
    expect(extractProposalPlanDraft(fence(safePayload)).rows?.[0].Source).toBe(101);
    expect(parsePlanRows(safePayload)?.[0].Source).toBe(101);

    const bigPayload = '[{"Text":"Документ","Source":9007199254740993}]';
    const bigDraft = extractProposalPlanDraft(fence(bigPayload));
    expect(bigDraft.error).toBeNull();
    expect(String(bigDraft.rows?.[0].Source)).toBe("9007199254740993");
    expect(String(parsePlanRows(bigPayload)?.[0].Source)).toBe("9007199254740993");

    const maxInt64 = '[{"Text":"Документ","Source":9223372036854775807}]';
    expect(String(extractProposalPlanDraft(fence(maxInt64)).rows?.[0].Source)).toBe(
      "9223372036854775807",
    );
  });
});

describe("R4 challenge · B2 sequential duplicate JSON key semantics", () => {
  it("surfaces type errors from earlier duplicate keys and keeps value on trailing null", () => {
    const typeFirst = '[{"Text":42,"Text":"Сборка"}]';
    expect(extractProposalPlanDraft(fence(typeFirst)).error).toBe(INVALID_PLAN_DRAFT_ERROR);
    expect(parsePlanRows(typeFirst)).toBeNull();

    const mixedCaseType = '[{"Text":42,"text":"Сборка"}]';
    expect(extractProposalPlanDraft(fence(mixedCaseType)).error).toBe(INVALID_PLAN_DRAFT_ERROR);
    expect(parsePlanRows(mixedCaseType)).toBeNull();

    const trailingNull = '[{"Text":"Сборка","Text":null}]';
    expect(extractProposalPlanDraft(fence(trailingNull)).rows?.[0].Text).toBe("Сборка");
    expect(parsePlanRows(trailingNull)?.[0].Text).toBe("Сборка");

    const twoStrings = '[{"Text":"один","Text":"два"}]';
    expect(extractProposalPlanDraft(fence(twoStrings)).rows?.[0].Text).toBe("два");
    expect(parsePlanRows(twoStrings)?.[0].Text).toBe("два");

    const duplicateRowsType = '{"rows":42,"rows":[{"Text":"Сборка"}]}';
    expect(extractProposalPlanDraft(fence(duplicateRowsType)).error).toBe(
      INVALID_PLAN_DRAFT_ERROR,
    );
  });
});

describe("R4 challenge · B3 Go TrimSpace parity for BOM, U+0085, and tab", () => {
  it("rejects leading BOM, accepts leading U+0085 and tab consistently across extract and parse", () => {
    const base = '[{"Text":"Проверить сборку"}]';

    const withBom = `\uFEFF${base}`;
    expect(extractProposalPlanDraft(fence(withBom)).error).toBe(INVALID_PLAN_DRAFT_ERROR);
    expect(parsePlanRows(withBom)).toBeNull();

    const withNel = `\u0085${base}`;
    expect(extractProposalPlanDraft(fence(withNel)).rows?.[0].Text).toBe("Проверить сборку");
    expect(parsePlanRows(withNel)?.[0].Text).toBe("Проверить сборку");

    const withTab = `\t${base}`;
    expect(extractProposalPlanDraft(fence(withTab)).rows?.[0].Text).toBe("Проверить сборку");
    expect(parsePlanRows(withTab)?.[0].Text).toBe("Проверить сборку");
  });
});

describe("R4 challenge · B4 LF/CRLF-only line splitting for vrn-plan fences", () => {
  it("ignores vrn-plan opened after lone CR or U+2028, accepts LF and CRLF", () => {
    const planBlock = fence('[{"Text":"Сравнить"}]');

    for (const sep of ["\r", "\u2028"]) {
      const body = `Задача${sep}${planBlock}`;
      expect(hasServerProposalPlanFence(body)).toBe(false);
      expect(extractProposalPlanDraft(body).found).toBe(false);
    }

    for (const sep of ["\n", "\r\n"]) {
      const body = `Задача${sep}${planBlock}`;
      expect(hasServerProposalPlanFence(body)).toBe(true);
      expect(extractProposalPlanDraft(body).rows?.[0].Text).toBe("Сравнить");
    }
  });
});

describe("R4 challenge · B5 & B6 preview formatting in summarizePlanOrText", () => {
  it("summarizes standalone vrn-plan block by first criterion while keeping existing intro", () => {
    const single = fence('[{"Text":"Проверить сборку"}]');
    expect(summarizePlanOrText(single, "Тема")).toBe("Проверить сборку");

    const multi = fence('[{"Text":"Первый шаг"},{"Text":"Второй шаг"}]');
    expect(summarizePlanOrText(multi, "Тема")).toBe("Первый шаг (+ ещё 1 ч.)");

    const withIntro = `Описание\n${single}`;
    expect(summarizePlanOrText(withIntro, "Тема")).toBe("Описание");
  });

  it("preserves # for issue refs/hashtags and strips ATX heading markers including leading spaces", () => {
    expect(summarizePlanOrText("#123 исправлен", "Тема")).toBe("#123 исправлен");
    expect(summarizePlanOrText("#отчёт", "Тема")).toBe("#отчёт");
    expect(summarizePlanOrText("## Заголовок", "Тема")).toBe("Заголовок");
    expect(summarizePlanOrText("  ## Заголовок", "Тема")).toBe("Заголовок");
    expect(summarizePlanOrText("# Заголовок", "Тема")).toBe("Заголовок");
  });
});

describe("R4 challenge · B8 plain JSON tables with rows/text are not hijacked as plans", () => {
  it("keeps ordinary JSON tables visible in ThreadMessageCard and R1 result summaries", () => {
    const wrappedTable = JSON.stringify({
      rows: [{ text: "Оплачено", total: 345 }],
      currency: "RUB",
    });
    expect(parsePlanRows(wrappedTable)).toBeNull();

    const arrayTable = JSON.stringify([{ text: "Количество", value: 34527, unit: "шт." }]);
    expect(parsePlanRows(arrayTable)).toBeNull();

    const threadHtml = renderToStaticMarkup(
      React.createElement(ThreadMessageCard, {
        letter: {
          id: 110,
          parent: null,
          title: "Отчёт",
          body: wrappedTable,
          status: "linked",
          sender: "Анна",
          createdAt: "2026-12-23T00:00:00Z",
          timeLabel: "Вчера",
        },
        depth: 0,
        replies: 0,
        rowIdx: 0,
        taskCode: "VRN-111",
        taskTitle: "Тест",
        flatOrder: false,
        isTarget: false,
        isFolded: false,
        isObsoleteExpanded: false,
        setRowRef: () => {},
        onToggleFold: () => {},
        onToggleObsolete: () => {},
        onReply: () => {},
        onQuote: () => {},
      }),
    );
    expect(threadHtml).not.toContain('data-slot="plan-rows"');
    expect(threadHtml).toContain("345");
    expect(threadHtml).toContain("RUB");

    const meta = resolveLatestResultMeta({
      parts: [{ key: "R1", body: wrappedTable, requestId: 55, state: "review" }],
      history: [{ key: "R1", id: 55 }],
      runs: [],
      paths: [],
      openspecFiles: [],
    } as never);
    expect(meta.rawSummary).toContain("345");
    expect(meta.rawSummary).toContain("RUB");

    const realWrappedPlan = JSON.stringify({ rows: [{ text: "Проверить сборку" }] });
    expect(parsePlanRows(realWrappedPlan)?.[0].Text).toBe("Проверить сборку");
    expect(extractProposalPlanDraft(fence(realWrappedPlan)).rows?.[0].Text).toBe(
      "Проверить сборку",
    );
  });
});

describe("R4 challenge · B10 raw vrn-plan draft ignores Impact while review plan preserves it", () => {
  it("drops Impact in vrn-plan draft extraction and preserves Impact in parsePlanRows", () => {
    const raw = '[{"Text":"Сборка","Impact":true}]';
    const draft = extractProposalPlanDraft(fence(raw));
    expect(draft.error).toBeNull();
    expect(draft.rows?.[0].Text).toBe("Сборка");
    expect(draft.rows?.[0].Impact).toBeUndefined();

    const review = parsePlanRows(raw);
    expect(review?.[0].Text).toBe("Сборка");
    expect(review?.[0].Impact).toBe(true);

    const draftExtra = extractProposalPlanDraft(fence('[{"Text":"Сборка","Extra":true}]'));
    expect(draftExtra.error).toBeNull();
    expect(draftExtra.rows?.[0].Text).toBe("Сборка");
  });
});

describe("R4 challenge · B11 splitProposal preserves significant code indentation", () => {
  it("keeps 4-space indented code blocks as code nodes rather than headings", () => {
    const planBlock = fence('[{"Text":"Пример"}]');
    const afterPlan = `${planBlock}\n\n    # Запустить сборку`;
    const splitAfter = splitProposal(afterPlan);
    expect(splitAfter.rows?.[0].Text).toBe("Пример");
    expect(splitAfter.text).toBe("    # Запустить сборку");
    expect(fromMarkdown(splitAfter.text).children.map((n) => n.type)).toEqual(["code"]);

    const beforePlan = `    #include <string>\n\n${planBlock}`;
    const splitBefore = splitProposal(beforePlan);
    expect(splitBefore.text).toBe("    #include <string>");
    expect(fromMarkdown(splitBefore.text).children.map((n) => n.type)).toEqual(["code"]);
  });
});

describe("R4 challenge · B12 splitProposal preserves full checksum in malformed draft", () => {
  it("does not truncate sha256 payload inside malformed vrn-plan block during extraction", () => {
    const checksum = `sha256=${"0123456789abcdef".repeat(4)}`;
    const body = fence(`[{"Text":"${checksum}",}]`);
    const split = splitProposal(body);
    expect(split.rows).toBeNull();
    expect(split.error).toBe(INVALID_PLAN_DRAFT_ERROR);
    expect(split.text).toBe(body);
    expect(split.text).toContain(checksum);
  });
});

describe("R4 challenge · B16 outer documentation fences do not shadow real vrn-plan", () => {
  it("skips vrn-plan inside 4-backtick and tilde doc fences and picks the real plan below", () => {
    const demo = fence('[{"Text":"Пример"}]');
    const real = fence('[{"Text":"Проверить сборку"}]');

    const quadBacktick = `\`\`\`\`markdown\n${demo}\n\`\`\`\`\n\n${real}`;
    const extBacktick = extractProposalPlanDraft(quadBacktick);
    expect(extBacktick.blocks).toHaveLength(1);
    expect(extBacktick.rows?.[0].Text).toBe("Проверить сборку");
    const splitBacktick = splitProposal(quadBacktick);
    expect(splitBacktick.rows?.[0].Text).toBe("Проверить сборку");
    expect(splitBacktick.text).toContain("Пример");
    expect(splitBacktick.text).toContain("````markdown");

    const tildeDoc = `~~~~markdown\n${demo}\n~~~~\n\n${real}`;
    const extTilde = extractProposalPlanDraft(tildeDoc);
    expect(extTilde.blocks).toHaveLength(1);
    expect(extTilde.rows?.[0].Text).toBe("Проверить сборку");
  });
});

describe("R4 challenge · B18 malformed 4-space indented vrn-plan renders explicit diagnostic", () => {
  it("shows vrn-plan-draft-error with preserved payload for 0, 2, and 4 space indents", () => {
    for (const indentSize of [0, 2, 4]) {
      const indent = " ".repeat(indentSize);
      for (const body of [
        `Письмо\n\n${fence('{"rows":!}', indent)}`,
        fence('[{"Text":"Запуск",}]', indent),
      ]) {
        const ext = extractProposalPlanDraft(body);
        expect(ext.found).toBe(true);
        expect(ext.error).toBe(INVALID_PLAN_DRAFT_ERROR);

        const html = renderToStaticMarkup(React.createElement(ProposalBody, { body }));
        expect(html).toContain('data-slot="vrn-plan-draft-error"');
        expect(html).toContain('data-plan-block-role="server-selected"');
      }
    }
  });
});
