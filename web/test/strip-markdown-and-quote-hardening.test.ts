import { describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { stripMarkdownInline } from "@/lib/strip-markdown";
import { formatQuoteMarkdown } from "@/lib/thread-tree";

describe("stripMarkdownInline preview sanitization", () => {
  it("distinguishes fenced code blocks from inline triple-backtick code spans", () => {
    expect(stripMarkdownInline("Ошибка в ```logger``` при старте")).toBe(
      "Ошибка в logger при старте",
    );
    expect(stripMarkdownInline("Ошибка в `logger` при старте")).toBe(
      "Ошибка в logger при старте",
    );
    expect(stripMarkdownInline("```logger```")).toBe("logger");
    expect(stripMarkdownInline("До\n```sh\nls -l\n```\nПосле")).toBe(
      "До После",
    );
    expect(stripMarkdownInline("До\n~~~sh\nls -l\n~~~\nПосле")).toBe(
      "До После",
    );
    expect(
      stripMarkdownInline("До\n````md\n```ts\nconst y = 1\n```\n````\nПосле"),
    ).toBe("До После");
    expect(stripMarkdownInline("> ```sh\n> git status\n> ```\nПосле")).toBe(
      "После",
    );
  });

  it("preserves filenames, markup literals, and embedded backticks inside inline code spans", () => {
    expect(
      stripMarkdownInline("Изменён `__init__.py`, пример `**текст**`"),
    ).toBe("Изменён __init__.py, пример **текст**");
    expect(stripMarkdownInline("Изменён `init.py`, пример `текст`")).toBe(
      "Изменён init.py, пример текст",
    );
    expect(stripMarkdownInline("Изменён __init__.py, пример **текст**")).toBe(
      "Изменён init.py, пример текст",
    );
    expect(stripMarkdownInline("Символ `` ` `` используется в Markdown")).toBe(
      "Символ ` используется в Markdown",
    );
    expect(stripMarkdownInline("Символ `*` используется в Markdown")).toBe(
      "Символ * используется в Markdown",
    );
    expect(stripMarkdownInline("Путь `src/foo_bar/__main__.py` готов")).toBe(
      "Путь src/foo_bar/__main__.py готов",
    );
  });

  it("keeps plain-text operators, inequalities, and underscore identifiers intact while stripping real emphasis", () => {
    expect(stripMarkdownInline("Объём 3 * 4 * 5 = 60")).toBe(
      "Объём 3 * 4 * 5 = 60",
    );
    expect(stripMarkdownInline("Объём 3 × 4 × 5 = 60")).toBe(
      "Объём 3 × 4 × 5 = 60",
    );
    expect(stripMarkdownInline("Формула a * b * c при x < y > z")).toBe(
      "Формула a * b * c при x < y > z",
    );
    expect(stripMarkdownInline("Переменная APP__DB__HOST")).toBe(
      "Переменная APP__DB__HOST",
    );
    expect(stripMarkdownInline("Переменная foo_bar_baz и APP_DB_HOST")).toBe(
      "Переменная foo_bar_baz и APP_DB_HOST",
    );
    expect(stripMarkdownInline("Переменная __HOST__")).toBe("Переменная HOST");
    expect(stripMarkdownInline("Статус ~~устарело~~ актуально")).toBe(
      "Статус устарело актуально",
    );
    expect(stripMarkdownInline("Примерно ~10 и ~20 мс")).toBe(
      "Примерно ~10 и ~20 мс",
    );
  });

  it("removes full link destinations including balanced parentheses and reference definitions", () => {
    expect(stripMarkdownInline("См. [отчёт](docs/plan(v2).md) за май.")).toBe(
      "См. отчёт за май.",
    );
    expect(stripMarkdownInline("См. [отчёт](docs/plan-v2.md) за май.")).toBe(
      "См. отчёт за май.",
    );
    expect(
      stripMarkdownInline(
        'См. [статью](https://example.org/wiki/Func_(math)(v2)) и [файл](<docs/plan (v2).md> "План (v2)").',
      ),
    ).toBe("См. статью и файл.");
    expect(
      stripMarkdownInline("См. [отчёт][plan] за май.\n\n[plan]: docs/plan.md"),
    ).toBe("См. отчёт за май.");
    expect(
      stripMarkdownInline(
        'См. [План][] и [Сводка].\n\n[план]: docs/plan(1).md\n[сводка]: docs/summary.md "Итог"',
      ),
    ).toBe("См. План и Сводка.");
    expect(
      stripMarkdownInline("Лого: [![значок](img(1).png)](docs/home(2).md)"),
    ).toBe("Лого: значок");
    expect(stripMarkdownInline("Код: [`arr[0]`](docs/plan(v2).md) готов")).toBe(
      "Код: arr[0] готов",
    );
  });

  it("unescapes backslash-escaped ASCII punctuation without stripping escaped emphasis markers", () => {
    expect(stripMarkdownInline("Шаблон \\*счёт\\*")).toBe("Шаблон *счёт*");
    expect(stripMarkdownInline("Шаблон *счёт*")).toBe("Шаблон счёт");
    expect(stripMarkdownInline("Литерал \\*поле\\* и \\_ключ\\_")).toBe(
      "Литерал *поле* и _ключ_",
    );
    expect(
      stripMarkdownInline("Скобки \\[тест\\] и решётка \\# заголовок"),
    ).toBe("Скобки [тест] и решётка # заголовок");
    expect(stripMarkdownInline("Путь `\\*буквально\\*` в коде")).toBe(
      "Путь \\*буквально\\* в коде",
    );
  });

  it("strips nested blockquotes along with inner headings and list markers", () => {
    expect(stripMarkdownInline("> > Срок завтра\n> > - **Бюджет**")).toBe(
      "Срок завтра Бюджет",
    );
    expect(stripMarkdownInline("> Срок завтра\n> - **Бюджет**")).toBe(
      "Срок завтра Бюджет",
    );
    expect(stripMarkdownInline("> # Заголовок\n> Срок завтра")).toBe(
      "Заголовок Срок завтра",
    );
    expect(
      stripMarkdownInline("> > > ## Итоги\n> > > - Пункт 1\n> > > * Пункт 2"),
    ).toBe("Итоги Пункт 1 Пункт 2");
    expect(stripMarkdownInline("> Задача #123 в работе")).toBe(
      "Задача #123 в работе",
    );
  });
});

describe("formatQuoteMarkdown code preservation", () => {
  it("preserves leading indentation when quoting an indented code block starting with a hash comment", () => {
    const body = "    # TODO: исправить\n    echo ok";
    const quote = formatQuoteMarkdown("Ира", body);
    expect(quote).toBe(
      "> **Ира:**\n>\n>     # TODO: исправить\n>     echo ok\n\n",
    );

    const html = renderToStaticMarkup(
      React.createElement(MarkdownProse, { content: quote }),
    );
    expect(html).not.toContain("<h1");
    expect(html).toContain("<pre");
    expect(html).toContain("# TODO: исправить");
    expect(html).toContain("echo ok");
  });

  it("preserves tab-indented code, fenced code blocks, and trims only surrounding blank lines", () => {
    const withBlankLines = "\n\n    # TODO: исправить\n    echo ok\n\n";
    expect(formatQuoteMarkdown("Ира", withBlankLines)).toBe(
      "> **Ира:**\n>\n>     # TODO: исправить\n>     echo ok\n\n",
    );

    const tabCode = "\t# comment\n\techo ok";
    const tabHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, {
        content: formatQuoteMarkdown("Ира", tabCode),
      }),
    );
    expect(tabHtml).not.toContain("<h1");
    expect(tabHtml).toContain("<pre");
    expect(tabHtml).toContain("# comment");

    const fencedCode = "```sh\n# TODO: исправить\necho ok\n```";
    const fencedHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, {
        content: formatQuoteMarkdown("Ира", fencedCode),
      }),
    );
    expect(fencedHtml).not.toContain("<h1");
    expect(fencedHtml).toContain("<pre");
    expect(fencedHtml).toContain("# TODO: исправить");

    const longFencedCode =
      "```sh\n# строка 1\nстрока 2\nстрока 3\nстрока 4\nстрока 5\nстрока 6\n```";
    const truncatedHtml = renderToStaticMarkup(
      React.createElement(MarkdownProse, {
        content: `${formatQuoteMarkdown("Ира", longFencedCode)}Ответ после цитаты`,
      }),
    );
    expect(truncatedHtml).not.toContain("<h1");
    expect(truncatedHtml).toContain("# строка 1");
    expect(truncatedHtml).toContain("Ответ после цитаты");

    expect(formatQuoteMarkdown("Ира", "   \n\t\n  ")).toBe("> **Ира:**\n\n");
  });
});

describe("property-based invariants for markdown stripping and quoting", () => {
  const markdownCharArb = fc.constantFrom(
    ..."abcXYZ012 _*`~[]()<>#!\\>-.\n\t/абв".split(""),
  );
  const markdownDocArb = fc
    .array(markdownCharArb, { minLength: 0, maxLength: 80 })
    .map((chars) => chars.join(""));

  const identSegmentArb = fc
    .array(
      fc.constantFrom(..."abcdefghijklmnopqrstuvwxyz0123456789".split("")),
      {
        minLength: 1,
        maxLength: 8,
      },
    )
    .map((chars) => chars.join(""));

  const snakeIdentArb = fc
    .tuple(
      identSegmentArb,
      fc.constantFrom("_", "__"),
      identSegmentArb,
      fc.constantFrom("_", "__"),
      identSegmentArb,
    )
    .map(([a, s1, b, s2, c]) => `${a}${s1}${b}${s2}${c}`);

  const codeFilenameArb = fc
    .tuple(
      fc.constantFrom("__", "_", ""),
      identSegmentArb,
      fc.constantFrom("__", "_", ""),
      fc.constantFrom(".py", ".ts", ".go", ".md"),
    )
    .map(([p1, name, p2, ext]) => `${p1}${name}${p2}${ext}`);

  it("never throws and always returns single-line normalized whitespace on arbitrary inputs", () => {
    fc.assert(
      fc.property(markdownDocArb, (input) => {
        const out = stripMarkdownInline(input);
        expect(typeof out).toBe("string");
        expect(out).not.toMatch(/[\r\n]/);
        expect(out).not.toMatch(/^\s|\s$/);
        expect(out).not.toMatch(/\s{2,}/);
      }),
      { seed: 102521, numRuns: 100 },
    );
  });

  it("preserves snake_case identifiers in plain text and filenames inside inline code spans", () => {
    fc.assert(
      fc.property(snakeIdentArb, codeFilenameArb, (ident, filename) => {
        const input = `Модуль ${ident} из файла \`${filename}\` обновлён`;
        const out = stripMarkdownInline(input);
        expect(out).toBe(`Модуль ${ident} из файла ${filename} обновлён`);
      }),
      { seed: 102522, numRuns: 100 },
    );
  });

  it("strips arbitrarily nested blockquote prefixes along with optional list and heading markers", () => {
    const depthArb = fc.integer({ min: 1, max: 6 });
    const innerMarkerArb = fc.constantFrom(
      "",
      "- ",
      "* ",
      "+ ",
      "# ",
      "## ",
      "### ",
    );
    const wordArb = fc
      .array(
        fc.constantFrom(
          ..."abcdefghijklmnopqrstuvwxyzабвгдежзиклмнопрст".split(""),
        ),
        {
          minLength: 2,
          maxLength: 12,
        },
      )
      .map((chars) => chars.join(""));

    fc.assert(
      fc.property(depthArb, innerMarkerArb, wordArb, (depth, marker, word) => {
        const prefix = "> ".repeat(depth);
        const input = `${prefix}${marker}${word}`;
        const out = stripMarkdownInline(input);
        expect(out).toBe(word);
        expect(out.startsWith(">")).toBe(false);
        expect(out.startsWith("#")).toBe(false);
      }),
      { seed: 102523, numRuns: 100 },
    );
  });

  it("preserves balanced-paren URL removal without leaking destination suffixes", () => {
    fc.assert(
      fc.property(
        identSegmentArb,
        identSegmentArb,
        identSegmentArb,
        (label, stem, version) => {
          const input = `См. [${label}](docs/${stem}(${version}).md) далее`;
          const out = stripMarkdownInline(input);
          expect(out).toBe(`См. ${label} далее`);
          expect(out).not.toContain(".md");
          expect(out).not.toContain(")");
        },
      ),
      { seed: 102524, numRuns: 100 },
    );
  });

  it("keeps quoted indented code lines starting with hash out of heading tags", () => {
    const indentArb = fc.constantFrom("    ", "     ", "\t");
    const commentArb = fc
      .array(
        fc.constantFrom(..."abcdefghijklmnopqrstuvwxyz0123456789 ".split("")),
        {
          minLength: 3,
          maxLength: 20,
        },
      )
      .map((chars) => chars.join("").trim() || "note");

    fc.assert(
      fc.property(
        indentArb,
        commentArb,
        identSegmentArb,
        (indent, comment, cmd) => {
          const body = `${indent}# ${comment}\n${indent}${cmd}`;
          const quote = formatQuoteMarkdown("Ира", body);
          const expectedIndent = indent === "\t" ? "    " : indent;
          expect(quote).toContain(`> ${expectedIndent}# ${comment}`);
          const html = renderToStaticMarkup(
            React.createElement(MarkdownProse, { content: quote }),
          );
          expect(html).not.toContain("<h1");
          expect(html).toContain("<pre");
          expect(html).toContain(`# ${comment}`);
        },
      ),
      { seed: 102525, numRuns: 100 },
    );
  });
});
