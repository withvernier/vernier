import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { PlanRowItems } from "@/components/ui/plan-row-items";
import { ThreadMessageCard } from "@/features/inbox/thread-message-card";
import { ProposalBody } from "@/features/task-timeline/task-timeline";
import { formatReadableProse } from "@/features/task-timeline/task-timeline-prose";
import {
  EMPTY_PLAN_DRAFT_ERROR,
  INVALID_PLAN_DRAFT_ERROR,
  extractProposalPlanDraft,
} from "@/lib/proposal-plan-draft";

const fence = (payload: string, indent = "") =>
  `\`\`\`vrn-plan\n${payload}\n\`\`\``
    .split("\n")
    .map((line) => `${indent}${line}`)
    .join("\n");

function renderPendingThreadCard(body: string): string {
  return renderToStaticMarkup(
    React.createElement(ThreadMessageCard, {
      letter: {
        id: 210,
        parent: null,
        title: "Черновик плана",
        body,
        status: "pending",
        sender: "Агент",
        createdAt: "2026-12-23T00:00:00Z",
        timeLabel: "Сейчас",
      },
      depth: 0,
      replies: 0,
      rowIdx: 0,
      taskCode: "VRN-1006",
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
}

describe("B12 · formatReadableProse preserves hashes inside fenced code blocks", () => {
  const fullSha = `sha256=${"0123456789abcdef".repeat(4)}`;
  const fullEvidenceSha = `evidence_sha256=${"fedcba9876543210".repeat(4)}`;

  it("keeps full sha256 intact in malformed vrn-plan and other fenced blocks while shortening prose", () => {
    const input = [
      `Проза до: ${fullSha}`,
      "",
      fence(`[{"Text":"${fullSha}",}]`),
      "",
      "~~~json",
      `{"digest":"${fullEvidenceSha}"}`,
      "~~~",
      "",
      `Проза после: ${fullEvidenceSha}`,
    ].join("\n");

    const formatted = formatReadableProse(input);
    expect(formatted).toContain("Проза до: `sha256=0123456789ab…`");
    expect(formatted).toContain(`[{"Text":"${fullSha}",}]`);
    expect(formatted).toContain(`{"digest":"${fullEvidenceSha}"}`);
    expect(formatted).toContain("Проза после: `evidence_sha256=fedcba987654…`");
  });

  it("keeps full 64-hex checksum in ProposalBody diagnostic so fixing the comma restores exact criterion", () => {
    const body = `Контекст ${fullSha}\n\n${fence(`[{"Text":"${fullSha}",}]`)}`;
    const html = renderToStaticMarkup(React.createElement(ProposalBody, { body }));

    expect(html).toContain('data-slot="vrn-plan-draft-error"');
    expect(html).toContain(INVALID_PLAN_DRAFT_ERROR);
    expect(html).toContain("`sha256=0123456789ab…`".replace(/`/g, ""));

    const codeMatch = html.match(
      /data-slot="vrn-plan-draft-error"[\s\S]*?<pre[^>]*><code>([\s\S]*?)<\/code><\/pre>/,
    );
    expect(codeMatch).not.toBeNull();
    const rawCode = (codeMatch?.[1] ?? "").replace(/&quot;/g, '"');
    expect(rawCode).toContain(fullSha);
    expect(rawCode).not.toContain("…");

    const fixed = extractProposalPlanDraft(fence(rawCode.replace(",}]", "}]")));
    expect(fixed.error).toBeNull();
    expect(fixed.rows?.[0].Text).toBe(fullSha);
  });

  it("preserves hashes inside 4-space indented and nested outer fenced blocks", () => {
    const indented = fence(`[{"Text":"${fullSha}",}]`, "    ");
    expect(formatReadableProse(indented)).toBe(indented);

    const nested = `\`\`\`\`markdown\n${fence(`[{"Text":"${fullSha}"}]`)}\n\`\`\`\``;
    expect(formatReadableProse(nested)).toBe(nested);
  });
});

describe("B1 UI · PlanRowItems renders large int64 string Source values without precision loss", () => {
  it("renders non-zero numeric and large string Source IDs and hides zero/empty values", () => {
    const html = renderToStaticMarkup(
      React.createElement(PlanRowItems, {
        rows: [
          { Text: "Большой положительный", Source: "9007199254740993" },
          { Text: "Максимум int64", Source: "9223372036854775807" },
          { Text: "Обычный номер", Source: 101 },
          { Text: "Числовой ноль", Source: 0 },
          { Text: "Строковый ноль", Source: "0" },
          { Text: "Пустая строка", Source: "   " },
          { Text: "Без источника" },
        ],
      }),
    );

    expect(html).toContain("Источник #9007199254740993");
    expect(html).toContain('title="Источник #9007199254740993"');
    expect(html).toContain("Источник #9223372036854775807");
    expect(html).toContain("Источник #101");
    expect(html).not.toContain("9007199254740992");
    expect(html.match(/data-slot="plan-row-source"/g) ?? []).toHaveLength(3);
  });

  it("preserves all digits end-to-end through ProposalBody and MarkdownProse", () => {
    const body = fence('[{"Text":"Документ","Source":9007199254740993}]');
    for (const el of [
      React.createElement(ProposalBody, { body }),
      React.createElement(MarkdownProse, { content: body }),
    ]) {
      const html = renderToStaticMarkup(el);
      expect(html).toContain('data-slot="plan-row-source"');
      expect(html).toContain("Источник #9007199254740993");
      expect(html).not.toContain("9007199254740992");
    }
  });
});

describe("B18 pending · MarkdownProse and pending ThreadMessageCard diagnose 4-space indented vrn-plan blocks", () => {
  it("renders vrn-plan-draft-error in MarkdownProse and pending ThreadMessageCard for 0, 2, 4 space and tab indents", () => {
    for (const indent of ["", "  ", "    ", "\t"]) {
      const bodies = [
        `Письмо\n\n${fence('{"rows":!}', indent)}`,
        fence('[{"Text":"Запуск",}]', indent),
      ];
      for (const body of bodies) {
        const mdHtml = renderToStaticMarkup(
          React.createElement(MarkdownProse, { content: body }),
        );
        expect(mdHtml).toContain('data-slot="vrn-plan-draft-error"');
        expect(mdHtml).toContain('data-plan-block-role="server-selected"');
        expect(mdHtml).toContain(INVALID_PLAN_DRAFT_ERROR);

        const pendingHtml = renderPendingThreadCard(body);
        expect(pendingHtml).toContain('data-slot="vrn-plan-draft-error"');
        expect(pendingHtml).toContain('data-plan-block-role="server-selected"');
        expect(pendingHtml).toContain(INVALID_PLAN_DRAFT_ERROR);
      }
    }
  });

  it("diagnoses empty 4-space vrn-plan and renders valid 4-space vrn-plan in pending ThreadMessageCard", () => {
    const emptyIndented = "    ```vrn-plan\n    ```";
    const emptyHtml = renderPendingThreadCard(emptyIndented);
    expect(emptyHtml).toContain('data-slot="vrn-plan-draft-error"');
    expect(emptyHtml).toContain('data-plan-block-role="server-selected"');
    expect(emptyHtml).toContain(EMPTY_PLAN_DRAFT_ERROR);

    const validIndented = fence('[{"Text":"Сборка","Source":9007199254740993}]', "    ");
    const validHtml = renderPendingThreadCard(validIndented);
    expect(validHtml).toContain('data-slot="vrn-plan-draft"');
    expect(validHtml).toContain('data-plan-block-role="server-selected"');
    expect(validHtml).toContain("Сборка");
    expect(validHtml).toContain("Источник #9007199254740993");
  });

  it("does not misclassify ordinary 4-space indented code or blockquoted vrn-plan as draft blocks", () => {
    const plainIndented = "    const x = 1;\n    const y = 2;";
    const plainHtml = renderPendingThreadCard(plainIndented);
    expect(plainHtml).not.toContain('data-slot="vrn-plan-draft"');
    expect(plainHtml).not.toContain('data-slot="vrn-plan-draft-error"');

    const quotedIndented = ">     ```vrn-plan\n>     {\"rows\":!}\n>     ```";
    const quotedHtml = renderPendingThreadCard(quotedIndented);
    expect(quotedHtml).not.toContain('data-slot="vrn-plan-draft"');
    expect(quotedHtml).not.toContain('data-slot="vrn-plan-draft-error"');
  });
});
