import { describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse, stripYamlFrontmatter } from "@/components/ui/markdown";
import { findInlineEntityRefs } from "@/components/ui/markdown-helpers";
import { FileDocument } from "@/features/desk/sliding/file-markdown";
import { DeskNavContext, type DeskNavigator } from "@/lib/nav-graph";

function createNav(): DeskNavigator {
  return {
    openTask() {},
    openTaskThread() {},
    openReview() {},
    openKnowledge() {},
    openFile() {},
  };
}

function renderProse(
  content: string,
  nav: DeskNavigator | null = createNav(),
): string {
  return renderToStaticMarkup(
    React.createElement(
      DeskNavContext.Provider,
      { value: nav },
      React.createElement(MarkdownProse, { content }),
    ),
  );
}

function renderFileDoc(content: string, path = "docs/index.md"): string {
  return renderToStaticMarkup(
    React.createElement(
      DeskNavContext.Provider,
      { value: createNav() },
      React.createElement(FileDocument, {
        name: path,
        source: { kind: "repository", path },
        text: content,
      }),
    ),
  );
}

function parseFragment(html: string): DocumentFragment {
  return JSDOM.fragment(html);
}

describe("Markdown image and void element rendering", () => {
  it("renders standalone and linked images in MarkdownProse without throwing", () => {
    const standaloneHtml = renderProse("![Схема](chart.png)");
    const standaloneFrag = parseFragment(standaloneHtml);
    const img = standaloneFrag.querySelector("img");

    expect(img).not.toBeNull();
    expect(img?.getAttribute("alt")).toBe("Схема");
    expect(img?.getAttribute("src")).toBe("chart.png");
    expect(standaloneHtml).not.toContain("[object Object]");

    const linkedRepoHtml = renderProse("[![Схема](chart.png)](notes.md)");
    const linkedRepoFrag = parseFragment(linkedRepoHtml);
    const linkedRepoBtn = linkedRepoFrag.querySelector(
      'button[data-markdown-link-kind="repository-file"]',
    );
    const linkedRepoImg = linkedRepoBtn?.querySelector("img");

    expect(linkedRepoBtn).not.toBeNull();
    expect(linkedRepoImg?.getAttribute("alt")).toBe("Схема");
    expect(linkedRepoImg?.getAttribute("src")).toBe("chart.png");

    const linkedExternalHtml = renderProse(
      "[![Схема](chart.png)](https://example.org/notes)",
    );
    const linkedExternalFrag = parseFragment(linkedExternalHtml);
    const linkedAnchor = linkedExternalFrag.querySelector("a");
    expect(linkedAnchor?.getAttribute("href")).toBe(
      "https://example.org/notes",
    );
    expect(linkedAnchor?.querySelector("img")?.getAttribute("alt")).toBe(
      "Схема",
    );

    const bracketedHtml = renderProse(
      "[![иконка](<art].png>)](report.md)",
      null,
    );
    const bracketedFrag = parseFragment(bracketedHtml);
    expect(bracketedFrag.querySelector("a img")?.getAttribute("alt")).toBe(
      "иконка",
    );
  });

  it("renders alt caption in file preview mode without throwing", () => {
    const html = renderFileDoc("![Схема](chart.png)");
    const frag = parseFragment(html);

    expect(frag.querySelector("img")).toBeNull();
    expect(frag.textContent).toContain("Схема");
  });

  it("renders br, hr, and task-list input void elements alongside inline entity autolinks", () => {
    const md = [
      "Первая строка VRN-17  ",
      "Вторая строка ADR-0021",
      "",
      "---",
      "",
      "- [x] Проверить VRN-42",
      "- [ ] Проверить картинку ![График](plot.png)",
    ].join("\n");

    const html = renderProse(md);
    const frag = parseFragment(html);

    expect(frag.querySelectorAll("br").length).toBe(1);
    expect(frag.querySelectorAll("hr").length).toBe(1);
    expect(frag.querySelectorAll('input[type="checkbox"]').length).toBe(2);
    expect(frag.querySelector("img")?.getAttribute("alt")).toBe("График");
    expect(html).toContain('data-flow-link="entity:VRN-17"');
    expect(html).toContain('data-flow-link="doc:adr-0021"');
    expect(html).toContain('data-flow-link="entity:VRN-42"');
  });
});

describe("Unicode word boundaries for inline entity autolinks", () => {
  it("does not match task or ADR keys embedded inside Cyrillic words", () => {
    expect(findInlineEntityRefs("доVRN-17лет и доADR-221лет")).toEqual([]);
    expect(findInlineEntityRefs("префиксRINT-42суффикс")).toEqual([]);
    expect(findInlineEntityRefs("VRN-17а и аADR-0021")).toEqual([]);

    const gluedHtml = renderProse("доVRN-17лет и доADR-221лет");
    expect(gluedHtml).not.toContain("data-flow-link");

    const spaced = findInlineEntityRefs("до VRN-17 лет и до ADR-221 лет");
    expect(spaced.map((m) => [m.raw, m.descriptor.flowLink])).toEqual([
      ["VRN-17", "entity:VRN-17"],
      ["ADR-221", "doc:adr-221"],
    ]);

    const punctuated = findInlineEntityRefs("«VRN-17», (ADR-221)!");
    expect(punctuated.map((m) => m.raw)).toEqual(["VRN-17", "ADR-221"]);
  });

  it("does not match OpenSpec paths when adjacent to Cyrillic word characters", () => {
    expect(findInlineEntityRefs("openspec/specs/apiверсия")).toEqual([]);
    expect(findInlineEntityRefs("доopenspec/specs/api")).toEqual([]);
    expect(findInlineEntityRefs("openspec/specs/api.копия")).toEqual([]);

    const spaced = findInlineEntityRefs("openspec/specs/api версия");
    expect(spaced.map((m) => [m.raw, m.descriptor.flowLink])).toEqual([
      ["openspec/specs/api", "doc:openspec/specs/api"],
    ]);
  });
});

describe("YAML frontmatter parsing with lists, Unicode keys, and UTF-8 BOM", () => {
  it("preserves Markdown sections where a scalar key is followed by a column-zero bullet list", () => {
    const englishKeyDoc = [
      "---",
      "# Приоритет",
      "Note: см. ниже",
      "- Публиковать",
      "---",
      "Финиш",
    ].join("\n");

    const cyrillicKeyDoc = [
      "---",
      "# Приоритет",
      "Примечание: см. ниже",
      "- Публиковать",
      "---",
      "Финиш",
    ].join("\n");

    expect(stripYamlFrontmatter(englishKeyDoc)).toBe(englishKeyDoc);
    expect(stripYamlFrontmatter(cyrillicKeyDoc)).toBe(cyrillicKeyDoc);

    const html = renderProse(englishKeyDoc);
    expect(html).toContain("Приоритет");
    expect(html).toContain("Note: см. ниже");
    expect(html).toContain("Публиковать");
    expect(html).toContain("Финиш");
  });

  it("strips valid YAML frontmatter containing block sequences after empty mapping keys", () => {
    const zeroIndentList = [
      "---",
      "tags:",
      "- alpha",
      "- beta",
      "---",
      "Основной текст",
    ].join("\n");
    expect(stripYamlFrontmatter(zeroIndentList)).toBe("Основной текст");

    const commentOnKeyLine = [
      "---",
      "tags: # список тегов",
      "- alpha",
      "  detail: nested",
      "- beta",
      "---",
      "Основной текст",
    ].join("\n");
    expect(stripYamlFrontmatter(commentOnKeyLine)).toBe("Основной текст");

    const indentedList = [
      "---",
      "tags:",
      "  - alpha",
      "  - beta",
      "---",
      "Основной текст",
    ].join("\n");
    expect(stripYamlFrontmatter(indentedList)).toBe("Основной текст");

    const strayZeroIndentAfterNestedMap = [
      "---",
      "meta:",
      "  author: alice",
      "- stray",
      "---",
      "Финиш",
    ].join("\n");
    expect(stripYamlFrontmatter(strayZeroIndentAfterNestedMap)).toBe(
      strayZeroIndentAfterNestedMap,
    );
  });

  it("strips YAML frontmatter with Cyrillic keys and quoted keys containing spaces", () => {
    const cyrillicDoc = "---\nЗаголовок: Черновик\n---\nСогласовано";
    expect(stripYamlFrontmatter(cyrillicDoc)).toBe("Согласовано");
    expect(renderProse(cyrillicDoc)).not.toContain("Заголовок");
    expect(renderProse(cyrillicDoc)).toContain("Согласовано");

    const doubleQuotedDoc = '---\n"page title": Черновик\n---\nСогласовано';
    expect(stripYamlFrontmatter(doubleQuotedDoc)).toBe("Согласовано");

    const singleQuotedDoc = "---\n'page title': Черновик\n---\nСогласовано";
    expect(stripYamlFrontmatter(singleQuotedDoc)).toBe("Согласовано");
  });

  it("strips YAML frontmatter preceded by a UTF-8 BOM while preserving invalid blocks", () => {
    const bomLf = "\uFEFF---\ntitle: Черновик\n---\nСогласовано";
    const bomCrlf = "\uFEFF---\r\nЗаголовок: Черновик\r\n---\r\nСогласовано";
    const bomNotFrontmatter =
      "\uFEFF---\nhttps://example.org/release\n---\nСверить версию";

    expect(stripYamlFrontmatter(bomLf)).toBe("Согласовано");
    expect(stripYamlFrontmatter(bomCrlf)).toBe("Согласовано");
    expect(stripYamlFrontmatter(bomNotFrontmatter)).toBe(bomNotFrontmatter);

    const html = renderProse(bomLf);
    expect(html).not.toContain("title:");
    expect(html).toContain("Согласовано");
  });
});

describe("Property-based image, void element, autolink, and frontmatter invariants", () => {
  const safeAsciiArb = fc.stringMatching(/^[a-zA-Z0-9_-]{1,10}$/);
  const cyrillicWordArb = fc.stringMatching(/^[а-яА-ЯёЁ]{1,8}$/);
  const taskKeyArb = fc
    .tuple(
      fc.constantFrom("VRN", "RINT", "PROJ2"),
      fc.integer({ min: 1, max: 999 }),
    )
    .map(([prefix, num]) => `${prefix}-${num}`);

  it("renders arbitrary images, br, hr, and task checkboxes without React exceptions", () => {
    const blockArb = fc.oneof(
      fc
        .tuple(safeAsciiArb, safeAsciiArb)
        .map(([alt, img]) => `![${alt}](${img}.png)`),
      fc
        .tuple(safeAsciiArb, safeAsciiArb, safeAsciiArb)
        .map(([alt, img, doc]) => `[![${alt}](${img}.png)](${doc}.md)`),
      fc
        .tuple(safeAsciiArb, taskKeyArb)
        .map(([line, key]) => `${line} ${key}  \nnext line`),
      fc.constant("---"),
      fc
        .tuple(fc.boolean(), taskKeyArb)
        .map(([done, key]) => `- [${done ? "x" : " "}] Check ${key}`),
    );

    fc.assert(
      fc.property(
        fc.array(blockArb, { minLength: 1, maxLength: 6 }),
        fc.boolean(),
        (blocks, asFileDoc) => {
          const md = blocks.join("\n\n");
          const html = asFileDoc ? renderFileDoc(md) : renderProse(md);
          expect(html).not.toContain("[object Object]");
          const frag = parseFragment(html);
          for (const voidEl of frag.querySelectorAll("img, br, hr, input")) {
            expect(voidEl.childNodes.length).toBe(0);
          }
        },
      ),
      { seed: 103001, numRuns: 60 },
    );
  });

  it("never extracts inline entity refs glued directly to Cyrillic letters", () => {
    const entityArb = fc.oneof(
      taskKeyArb,
      fc.integer({ min: 100, max: 9999 }).map((n) => `ADR-${n}`),
      fc
        .stringMatching(/^[a-z][a-z0-9-]{1,8}$/)
        .map((slug) => `openspec/specs/${slug}`),
    );

    fc.assert(
      fc.property(
        cyrillicWordArb,
        entityArb,
        cyrillicWordArb,
        (left, token, right) => {
          expect(findInlineEntityRefs(`${left}${token}`)).toEqual([]);
          expect(findInlineEntityRefs(`${token}${right}`)).toEqual([]);
          expect(findInlineEntityRefs(`${left}${token}${right}`)).toEqual([]);

          const separated = findInlineEntityRefs(`${left} ${token} ${right}`);
          expect(separated.length).toBe(1);
          expect(separated[0]?.raw).toBe(token);
        },
      ),
      { seed: 103002, numRuns: 80 },
    );
  });

  it("strips valid Unicode/BOM frontmatter and preserves scalar-key Markdown bullet sections", () => {
    const keyArb = fc.oneof(
      fc.stringMatching(/^[a-zA-Z_][a-zA-Z0-9_-]{1,8}$/),
      cyrillicWordArb,
      fc.tuple(cyrillicWordArb, safeAsciiArb).map(([a, b]) => `"${a} ${b}"`),
    );
    const scalarValArb = fc.oneof(safeAsciiArb, cyrillicWordArb);

    fc.assert(
      fc.property(
        fc.boolean(),
        fc.boolean(),
        keyArb,
        scalarValArb,
        scalarValArb,
        (withBom, withCrlf, key, val, body) => {
          const nl = withCrlf ? "\r\n" : "\n";
          const bom = withBom ? "\uFEFF" : "";

          const validFrontmatter = `${bom}---${nl}${key}: ${val}${nl}---${nl}${body}`;
          expect(stripYamlFrontmatter(validFrontmatter)).toBe(body);

          const markdownListSection = `${bom}---${nl}${key}: ${val}${nl}- ${body}${nl}---${nl}tail`;
          expect(stripYamlFrontmatter(markdownListSection)).toBe(
            markdownListSection,
          );
        },
      ),
      { seed: 103003, numRuns: 80 },
    );
  });
});
