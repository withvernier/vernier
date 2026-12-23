import { describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import {
  avatarInitial,
  type DeskThreadLetter,
  defaultReplyTarget,
  formatQuoteMarkdown,
  isSystemThreadMessage,
  threadParticipants,
} from "@/lib/thread-tree";

function renderProse(content: string): string {
  return renderToStaticMarkup(React.createElement(MarkdownProse, { content }));
}

function extractCodeBlocks(html: string): string[] {
  return [...html.matchAll(/<code[^>]*>([\s\S]*?)<\/code>/g)].map((m) => m[1]);
}

function extractAnchorLinks(html: string): Array<[string, string]> {
  return [...html.matchAll(/<a[^>]*href="([^"]*)"[^>]*>([\s\S]*?)<\/a>/g)].map(
    (m) => [m[2], m[1]],
  );
}

function makeThreadLetter(
  id: number,
  sender: string,
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter {
  return {
    id,
    parent: null,
    sender,
    senderKind: "human",
    title: `Сообщение #${id}`,
    body: "Итог",
    createdAt: "2026-12-23T10:00:00Z",
    timeLabel: "10:00",
    status: "open",
    ...overrides,
  };
}

describe("stripMarkdownInline CommonMark + GFM AST parsing", () => {
  it("strips fenced code blocks inside list items and nested blockquotes without hiding following text", () => {
    expect(
      stripMarkdownInline("До\n- ```ts\n  const x = 1\n  ```\n\nПроверено"),
    ).toBe("До Проверено");
    expect(stripMarkdownInline("Список\n- ```\n  x\n- Публиковать")).toBe(
      "Список Публиковать",
    );
    expect(
      stripMarkdownInline(
        "> > В работе\n> >\n> > - ~~~ts\n> >   qqq\n> >   ~~~\n> > Принято",
      ),
    ).toBe("В работе Принято");
  });

  it("ignores blockquote prefixes inside fenced code blocks so closing fences do not split early", () => {
    expect(stripMarkdownInline("До\n```md\n> ```\nВнутри\n```\nСнаружи")).toBe(
      "До Снаружи",
    );
    expect(
      stripMarkdownInline("До\n> ```md\n> > ```\n> Внутри\n> ```\n> Проверено"),
    ).toBe("До Проверено");
  });

  it("drops indented code blocks instead of parsing them as prose or inline code", () => {
    expect(
      stripMarkdownInline(
        "До\n\n    - DRAFT\n    __init__.py\n    [alpha](beta)\n\nПосле",
      ),
    ).toBe("До После");
    expect(
      stripMarkdownInline("До\n\n    ```log\n    x\n    ```\n\nПосле"),
    ).toBe("До После");
    expect(
      stripMarkdownInline(
        "До\n\n   -     -2 * 3 * 4\n         **важно**\n\nПосле",
      ),
    ).toBe("До После");
  });

  it("keeps multiline formatting, links, code spans, and continuations intact inside list items", () => {
    expect(stripMarkdownInline("- **Первая\n  строка**")).toBe("Первая строка");
    expect(stripMarkdownInline("- [Пример\n  beta](guide(v2).md)")).toBe(
      "Пример beta",
    );
    expect(stripMarkdownInline("> До\n> - `__init__.\n>   py` после")).toBe(
      "До __init__. py после",
    );
    expect(
      stripMarkdownInline('> - [код](\n>   docs/guide.md "Заголовок"\n>   )'),
    ).toBe("код");
    expect(
      stripMarkdownInline("- **Старт**\n  [x]: договор\n\nСумма [x]"),
    ).toBe("Старт [x]: договор Сумма [x]");
  });

  it("respects blockquote, ordered list, thematic break, and heading block boundaries", () => {
    expect(stripMarkdownInline("Вычислить *2\n> 3* в другом блоке")).toBe(
      "Вычислить *2 3* в другом блоке",
    );
    expect(stripMarkdownInline("Вычислить `2\n> 3` в другом блоке")).toBe(
      "Вычислить `2 3` в другом блоке",
    );
    expect(stripMarkdownInline("*До\n> [a](docs/real.md)\n> После*")).toBe(
      "*До a После*",
    );
    expect(stripMarkdownInline("*коэффициент\n1. значение*")).toBe(
      "*коэффициент значение*",
    );
    expect(stripMarkdownInline("> 1. # Старт\n> 2. ## Финиш")).toBe(
      "Старт Финиш",
    );
    expect(stripMarkdownInline("До\n\n* * *\n\nПосле")).toBe("До После");
    expect(stripMarkdownInline("Цена *100\n---\n200*")).toBe("Цена *100 200*");
    expect(stripMarkdownInline("# ###\nГотово")).toBe("Готово");
    expect(stripMarkdownInline("Раздел\n===\nФакт")).toBe("Раздел Факт");
  });

  it("resolves multiline, blockquote, list-item, and Unicode case-folded reference definitions", () => {
    expect(
      stripMarkdownInline(
        '[Сводка][расходы]\n\n[расходы]: docs/q1.md "Отчёт\nза квартал"',
      ),
    ).toBe("Сводка");
    expect(
      stripMarkdownInline("[Сводка][за месяц]\n\n[за\nмесяц]: docs/q1.md"),
    ).toBe("Сводка");
    expect(
      stripMarkdownInline(
        '> [Счёт][x]\n>\n> [x]: docs/pay.md\n>   "Сумма\n>    счёта"',
      ),
    ).toBe("Счёт");
    expect(stripMarkdownInline("[Сводка][x]\n> [x]: docs/q1.md")).toBe(
      "Сводка",
    );
    expect(stripMarkdownInline("> [x]\n> > [x]: docs/nested.md")).toBe("x");
    expect(stripMarkdownInline("[Сводка][x]\n\n- [x]: docs/q1.md")).toBe(
      "Сводка",
    );
    expect(
      stripMarkdownInline("[Сводка][STRASSE]\n\n[Straße]: docs/q1.md"),
    ).toBe("Сводка");
    expect(stripMarkdownInline("[Итог][x\u00a0y]\n\n[x y]: docs/q1.md")).toBe(
      "[Итог][x y]",
    );
  });

  it("strips GFM footnotes, nested link syntax, single-tilde strikethrough, autolinks, entities, and hard breaks", () => {
    expect(stripMarkdownInline("Версия[^r]\n\n[^r]: Предварительная")).toBe(
      "Версия Предварительная",
    );
    expect(
      stripMarkdownInline("Версия[^r]\n\n[^r]: Предварительная версия"),
    ).toBe("Версия Предварительная версия");
    expect(
      stripMarkdownInline("[наружный [внутренний](inner.md)](outer.md)"),
    ).toBe("[наружный внутренний](outer.md)");
    expect(
      stripMarkdownInline("[отчёт <https://example.test/a]b>](outer.md)"),
    ).toBe("отчёт https://example.test/a]b");
    expect(stripMarkdownInline("До ~было~ стало")).toBe("До было стало");
    expect(
      stripMarkdownInline("См. https://example.test/x/~~архив~~/a_b"),
    ).toBe("См. https://example.test/x/~~архив~~/a_b");
    expect(stripMarkdownInline("Файл https://example.test/a/**draft**/b")).toBe(
      "Файл https://example.test/a/**draft**/b",
    );
    expect(stripMarkdownInline("См. <qa+test@example.test>")).toBe(
      "См. qa+test@example.test",
    );
    expect(stripMarkdownInline("Имя [A &amp; B &#35;1](guide.md)")).toBe(
      "Имя A & B #1",
    );
    expect(stripMarkdownInline("[R&D &#x26; Co][d]\n\n[d]: docs/plan.md")).toBe(
      "R&D & Co",
    );
    expect(stripMarkdownInline("A\\\nB")).toBe("A B");
  });

  it("truncates extra GFM table cells, unescapes table pipes, closes unclosed list fences, and follows Unicode emphasis rules", () => {
    expect(
      stripMarkdownInline("| Имя | Дата |\n| --- | --- |\n| A | B | ОТМЕНА |"),
    ).toBe("Имя Дата A B");
    expect(stripMarkdownInline("| `A\\|B` |\n| --- |\n| код |")).toBe(
      "A|B код",
    );
    expect(stripMarkdownInline("`A\\|B`")).toBe("A\\|B");
    expect(
      stripMarkdownInline("1. Пример\n   ```js\n   x\n2. Важный ответ"),
    ).toBe("Пример Важный ответ");
    expect(stripMarkdownInline("- Пример\n  ```js\n  x\n\nВажный ответ")).toBe(
      "Пример Важный ответ",
    );
    expect(
      stripMarkdownInline("До\n\n> - **A**\n>   ```js\n>   x\n> - B\n\nПосле"),
    ).toBe("До A B После");
    expect(stripMarkdownInline("QA: x*📗*y и x*€*y")).toBe("QA: x📗y и x*€*y");
  });
});

describe("thread-tree quoting, reference isolation, metadata, and participant helpers", () => {
  it("preserves literal tabs in fenced and indented code blocks and whitespace-only code lines", () => {
    const fencedQuote = formatQuoteMarkdown(
      "Ира",
      "```make\nall:\n\tbuild\n```",
    );
    expect(extractCodeBlocks(renderProse(fencedQuote))).toEqual([
      "all:\n\tbuild\n",
    ]);

    const indentedQuote = formatQuoteMarkdown("Ира", "    all:\n    \tbuild");
    expect(extractCodeBlocks(renderProse(indentedQuote))).toEqual([
      "all:\n\tbuild\n",
    ]);

    const blankSpaceCode = formatQuoteMarkdown(
      "Ира",
      "```\nДо\n   \nПосле\n```",
    );
    expect(extractCodeBlocks(renderProse(blankSpaceCode))).toEqual([
      "До\n   \nПосле\n",
    ]);
  });

  it("isolates reference link definitions and footnote labels between quote and reply", () => {
    const quoteSameLabel = formatQuoteMarkdown(
      "Ира",
      "Обзор [данных][d]\n\n[d]: docs/old.md",
    );
    const replySameLabel = "См. [итог][d]\n\n[d]: docs/new.md";
    expect(
      extractAnchorLinks(renderProse(quoteSameLabel + replySameLabel)),
    ).toEqual([
      ["данных", "#doc:docs/old.md"],
      ["итог", "#doc:docs/new.md"],
    ]);

    const longBodyWithDef =
      "Обзор [данных][d]\n2\n3\n4\n5\n6\n\n[d]: docs/old.md";
    const truncatedQuote = formatQuoteMarkdown("Ира", longBodyWithDef);
    const replyWithSameLabel = "Итог\n\n[d]: docs/new.md";
    expect(
      extractAnchorLinks(renderProse(truncatedQuote + replyWithSameLabel)),
    ).toEqual([["данных", "#doc:docs/old.md"]]);

    const footnoteQuote = formatQuoteMarkdown(
      "Ира",
      "Примечание[^d]\n\n[^d]: Вторник",
    );
    const footnoteReply = "Ответ[^d]\n\n[^d]: Среда";
    const footnoteHtml = renderProse(footnoteQuote + footnoteReply);
    expect(footnoteHtml).toContain("Вторник");
    expect(footnoteHtml).toContain("Среда");
  });

  it("strips hidden YAML frontmatter when quoting while keeping ordinary thematic breaks", () => {
    const quotedWithFrontmatter = formatQuoteMarkdown(
      "Ира",
      "---\ntitle: черновик\n---\nИтог",
    );
    expect(quotedWithFrontmatter).toBe("> **Ира:**\n>\n> Итог\n\n");
    const html = renderProse(quotedWithFrontmatter);
    expect(html).toContain("Итог");
    expect(html).not.toContain("черновик");

    const bomFrontmatter = formatQuoteMarkdown(
      "Ира",
      "\uFEFF---\nЗаголовок: Черновик\n---\nСогласовано",
    );
    expect(bomFrontmatter).toBe("> **Ира:**\n>\n> Согласовано\n\n");
  });

  it("trims whitespace before agent role prefix, normalizes Unicode sender names, and respects explicit human senderKind", () => {
    expect(avatarInitial(" Агент · Дмитрий")).toBe("Д");
    expect(avatarInitial("Агент · Дмитрий")).toBe("Д");

    const decomposedSelf = [
      makeThreadLetter(1, "Ли"),
      makeThreadLetter(2, "И\u0306ван"),
    ];
    expect(defaultReplyTarget(decomposedSelf, "Йван")?.sender).toBe("Ли");
    expect(
      threadParticipants([
        makeThreadLetter(1, "Йван"),
        makeThreadLetter(2, "И\u0306ван"),
      ]),
    ).toHaveLength(1);

    expect(
      isSystemThreadMessage({
        sender: "Система",
        senderKind: "human",
        body: "Итог",
      }),
    ).toBe(false);
    expect(
      isSystemThreadMessage({
        sender: " СИСТЕМА ",
        senderKind: "human",
        body: "Итог",
      }),
    ).toBe(false);
    expect(
      isSystemThreadMessage({
        sender: "System",
        senderKind: "human",
        body: "Итог",
      }),
    ).toBe(false);
  });
});

describe("property-based invariants for AST preview stripping, quote isolation, and participant rules", () => {
  const wordArb = fc
    .array(
      fc.constantFrom(
        ..."abcdefghijklmnopqrstuvwxyzабвгдежзиклмнопрстуф".split(""),
      ),
      { minLength: 2, maxLength: 10 },
    )
    .map((chars) => chars.join(""));

  const slugArb = fc
    .array(
      fc.constantFrom(..."abcdefghijklmnopqrstuvwxyz0123456789".split("")),
      {
        minLength: 2,
        maxLength: 8,
      },
    )
    .map((chars) => chars.join(""));

  it("strips fenced/indented code blocks and drops extra GFM table columns consistently", () => {
    fc.assert(
      fc.property(wordArb, wordArb, wordArb, wordArb, (h1, h2, v1, extra) => {
        const extraToken = `EXTRA_${extra}`;
        const codeToken = `CODE_${v1}`;
        const md = [
          `| ${h1} | ${h2} |`,
          "| --- | --- |",
          `| ${v1} | ok | ${extraToken} |`,
          "",
          `- \`\`\`ts`,
          `  const hidden = "${codeToken}";`,
          "  ```",
          "",
          "Готово",
        ].join("\n");
        const out = stripMarkdownInline(md);
        expect(out).toBe(`${h1} ${h2} ${v1} ok Готово`);
        expect(out).not.toContain(extraToken);
        expect(out).not.toContain(codeToken);
        expect(out).not.toMatch(/[\r\n]|\s{2,}/);
      }),
      { seed: 103001, numRuns: 60 },
    );
  });

  it("preserves tabs in quoted code and isolates shared link/footnote labels from replies", () => {
    fc.assert(
      fc.property(
        slugArb,
        slugArb,
        slugArb,
        wordArb,
        (label, oldSlug, newSlug, fnWord) => {
          fc.pre(oldSlug !== newSlug);
          const quoteLink = formatQuoteMarkdown(
            "Ира",
            `Цитата [раз][${label}]\n\n[${label}]: docs/${oldSlug}.md`,
          );
          const replyLink = `Ответ [два][${label}]\n\n[${label}]: docs/${newSlug}.md`;
          expect(
            extractAnchorLinks(renderProse(quoteLink + replyLink)),
          ).toEqual([
            ["раз", `#doc:docs/${oldSlug}.md`],
            ["два", `#doc:docs/${newSlug}.md`],
          ]);

          const quoteCode = formatQuoteMarkdown(
            "Ира",
            `\`\`\`make\n${oldSlug}:\n\t${newSlug}\n\`\`\``,
          );
          expect(extractCodeBlocks(renderProse(quoteCode))).toEqual([
            `${oldSlug}:\n\t${newSlug}\n`,
          ]);

          const quoteFn = formatQuoteMarkdown(
            "Ира",
            `Текст[^${label}]\n\n[^${label}]: Q_${fnWord}`,
          );
          const replyFn = `Ответ[^${label}]\n\n[^${label}]: R_${fnWord}`;
          const fnHtml = renderProse(quoteFn + replyFn);
          expect(fnHtml).toContain(`Q_${fnWord}`);
          expect(fnHtml).toContain(`R_${fnWord}`);
        },
      ),
      { seed: 103002, numRuns: 60 },
    );
  });

  it("handles Unicode NFC/NFD sender equality, trimmed agent prefixes, and explicit human senderKind", () => {
    const spacesArb = fc.integer({ min: 0, max: 4 }).map((n) => " ".repeat(n));
    const nfcNameArb = fc.constantFrom("Йван", "Ёлка", "Élodie", "Café");
    const systemNameArb = fc.constantFrom("Система", "СИСТЕМА", " система ");

    fc.assert(
      fc.property(
        spacesArb,
        nfcNameArb,
        systemNameArb,
        wordArb,
        (spaces, nfcName, sysName, bodyWord) => {
          const nfdName = nfcName.normalize("NFD");
          const letters = [
            makeThreadLetter(1, "Ли"),
            makeThreadLetter(2, nfdName),
          ];
          expect(defaultReplyTarget(letters, nfcName)?.sender).toBe("Ли");

          const trimmedInitial = avatarInitial(`Агент · ${nfcName}`);
          expect(avatarInitial(`${spaces}Агент · ${nfcName}`)).toBe(
            trimmedInitial,
          );

          expect(
            isSystemThreadMessage({
              sender: sysName,
              senderKind: "human",
              body: bodyWord,
            }),
          ).toBe(false);
        },
      ),
      { seed: 103003, numRuns: 60 },
    );
  });
});
