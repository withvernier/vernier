import { describe, expect, it } from "bun:test";
import { spawnSync } from "node:child_process";
import { fileURLToPath } from "node:url";
import * as fc from "fast-check";
import { JSDOM } from "jsdom";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  handleMarkdownLinkClick,
  type MarkdownLinkClickEvent,
  MarkdownProse,
  resolveMarkdownLink,
  stripYamlFrontmatter,
} from "@/components/ui/markdown";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { findKnowledgeDoc } from "@/features/desk/sliding/desk-sheets";
import {
  fileLanguage,
  highlightFileCode,
} from "@/features/desk/sliding/file-code";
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

function makeDoc(filePath: string, code?: string): KnowledgeDoc {
  return {
    id: filePath,
    code: code ?? filePath,
    title: filePath,
    category: filePath.includes("/adr/") ? "adr" : "spec",
    filePath,
    status: "accepted",
    updated: "",
    summary: "",
  };
}

describe("Markdown nested interactive element prevention", () => {
  it("renders inline code inside a task link without a nested task button", () => {
    const html = renderProse("[`VRN-17`](#VRN-42)");
    const frag = parseFragment(html);
    const anchors = frag.querySelectorAll("a");

    expect(anchors.length).toBe(1);
    expect(anchors[0]?.getAttribute("href")).toBe("#VRN-42");
    expect(anchors[0]?.getAttribute("data-markdown-link-kind")).toBe("task");
    expect(anchors[0]?.querySelector("code")?.textContent).toBe("VRN-17");
    expect(frag.querySelector("a button")).toBeNull();
    expect(html).not.toContain("entity:VRN-17");
    expect(html).not.toContain("[object Object]");
  });

  it("renders repository file links in FileDocument without nested entity buttons", () => {
    for (const input of [
      "[VRN-17](log.md)",
      "[`VRN-17`](log.md)",
      "[Журнал](log.md)",
    ]) {
      const html = renderFileDoc(input);
      const frag = parseFragment(html);
      const prose = frag.querySelector('[data-slot="markdown-prose"]');

      expect(prose).not.toBeNull();
      expect(prose?.querySelector("button button")).toBeNull();
      expect(prose?.querySelector("a button")).toBeNull();
      expect(prose?.querySelectorAll("button").length).toBe(1);
    }
  });

  it("preserves literal inline code and quoted fenced commands without autolinks or object coercion", () => {
    const inlineHtml = renderFileDoc(
      "Запустить `git show vrn-17` и `git show release-17`",
    );
    const inlineFrag = parseFragment(inlineHtml);
    const codes = Array.from(inlineFrag.querySelectorAll("code"));

    expect(codes.map((el) => el.textContent)).toEqual([
      "git show vrn-17",
      "git show release-17",
    ]);
    expect(inlineFrag.querySelector("code button")).toBeNull();
    expect(inlineHtml).not.toContain("[object Object]");

    const quotedBlock = ["> ```sh", "> git show vrn-17", "> ```"].join("\n");
    const quotedHtml = renderFileDoc(quotedBlock);
    const quotedFrag = parseFragment(quotedHtml);

    expect(quotedFrag.querySelector("code")?.textContent).toBe(
      "git show vrn-17\n",
    );
    expect(quotedHtml).not.toContain("[object Object]");
  });
});

describe("Markdown task key unification and OpenSpec boundaries", () => {
  it("recognizes valid non-default and alphanumeric task prefixes while rejecting leading-zero keys", () => {
    expect(resolveMarkdownLink("#RINT-42")).toEqual({
      kind: "task",
      code: "RINT-42",
    });
    expect(resolveMarkdownLink("PROJ2-7")).toEqual({
      kind: "task",
      code: "PROJ2-7",
    });
    expect(resolveMarkdownLink("#VRN-42")).toEqual({
      kind: "task",
      code: "VRN-42",
    });
    expect(resolveMarkdownLink("vrn-42")).toEqual({
      kind: "task",
      code: "VRN-42",
    });
    expect(resolveMarkdownLink("#VRN-01").kind).toBe("blocked");
    expect(resolveMarkdownLink("VRN-0").kind).toBe("blocked");
    expect(resolveMarkdownLink("#section-1").kind).toBe("blocked");

    const validHtml = renderProse("RINT-42 и PROJ2-7 [Задача](#RINT-42)");
    expect(validHtml).toContain('data-flow-link="entity:RINT-42"');
    expect(validHtml).toContain('data-flow-link="entity:PROJ2-7"');
    expect(validHtml).toContain('data-markdown-link-kind="task"');

    const invalidHtml = renderProse("VRN-01 [Задача](#VRN-01)");
    expect(invalidHtml).not.toContain('data-flow-link="entity:VRN-01"');
    expect(invalidHtml).toContain('data-markdown-link-kind="blocked"');
  });

  it("does not split OpenSpec autolinks before trailing file extensions", () => {
    const extHtml = renderProse(
      "См. openspec/specs/mail.yaml и openspec/specs/mail/spec.md.bak и openspec/specs/mail/notes.md",
    );
    const extFrag = parseFragment(extHtml);

    expect(extFrag.querySelectorAll("button").length).toBe(0);
    expect(extHtml).not.toContain("data-flow-link");

    const validHtml = renderProse("См. openspec/specs/mail/spec.md.");
    const validFrag = parseFragment(validHtml);
    const buttons = validFrag.querySelectorAll("button");

    expect(buttons.length).toBe(1);
    expect(buttons[0]?.textContent).toBe("openspec/specs/mail/spec.md");
    expect(buttons[0]?.getAttribute("data-flow-link")).toBe(
      "doc:openspec/specs/mail",
    );
  });
});

describe("Markdown knowledge document, ADR, and repository file routing", () => {
  const catalog: KnowledgeDoc[] = [
    makeDoc("docs/guide.md"),
    makeDoc("docs/team guide.md"),
    makeDoc("docs/План.md"),
    makeDoc("docs/notes/ADR-0100-followup.md"),
    makeDoc("docs/adr/ADR-0100-choice.md", "ADR-0100"),
    makeDoc("docs/notes/followup.md"),
  ];

  it("decodes percent-encoded Cyrillic, spaces, and dot segments so catalog lookups succeed", () => {
    const cases: Array<[string, string]> = [
      ["docs/team%20guide.md", "docs/team guide.md"],
      ["docs/%D0%9F%D0%BB%D0%B0%D0%BD.md", "docs/План.md"],
      ["docs/./guide.md", "docs/guide.md"],
    ];

    for (const [href, expectedPath] of cases) {
      const target = resolveMarkdownLink(href);
      expect(target).toEqual({ kind: "doc", docQuery: expectedPath });
      expect(
        findKnowledgeDoc(catalog, target.kind === "doc" ? target.docQuery : "")
          ?.filePath,
      ).toBe(expectedPath);
    }

    const rendered = renderProse(
      "[Документ](docs/План.md) и [Гайд](docs/team%20guide.md)",
    );
    expect(rendered).toContain('data-flow-link="doc:docs/план.md"');
    expect(rendered).toContain('data-flow-link="doc:docs/team guide.md"');
  });

  it("keeps note paths mentioning an ADR code distinct from the ADR decision document", () => {
    const noteTarget = resolveMarkdownLink("docs/notes/ADR-0100-followup.md");
    expect(noteTarget).toEqual({
      kind: "doc",
      docQuery: "docs/notes/ADR-0100-followup.md",
    });
    expect(
      findKnowledgeDoc(
        catalog,
        noteTarget.kind === "doc" ? noteTarget.docQuery : "",
      )?.filePath,
    ).toBe("docs/notes/ADR-0100-followup.md");

    const adrTarget = resolveMarkdownLink("docs/adr/ADR-0100-choice.md");
    expect(adrTarget).toEqual({ kind: "doc", docQuery: "ADR-0100" });
    expect(
      findKnowledgeDoc(
        catalog,
        adrTarget.kind === "doc" ? adrTarget.docQuery : "",
      )?.filePath,
    ).toBe("docs/adr/ADR-0100-choice.md");
  });

  it("allows explicit relative links to root Makefile while keeping bare non-file labels blocked", () => {
    const html = renderProse(
      "[Сборка](./Makefile#L2) · [Модуль](./go.mod#L2) · [Слово](overview)",
    );
    const frag = parseFragment(html);
    const repoButtons = Array.from(
      frag.querySelectorAll(
        'button[data-markdown-link-kind="repository-file"]',
      ),
    );
    const blockedLinks = Array.from(
      frag.querySelectorAll('a[data-markdown-link-kind="blocked"]'),
    );

    expect(repoButtons.map((b) => b.textContent)).toEqual(["Сборка", "Модуль"]);
    expect(blockedLinks.map((a) => a.textContent)).toEqual(["Слово"]);
  });
});

describe("YAML frontmatter stripping, table alignment, and footnotes", () => {
  it("preserves URL lines between horizontal rules while stripping YAML frontmatter with leading comments", () => {
    const urlBetweenRules =
      "---\nhttps://example.org/release\n---\nСверить версию";
    expect(stripYamlFrontmatter(urlBetweenRules)).toBe(urlBetweenRules);
    const urlHtml = renderProse(urlBetweenRules);
    expect(urlHtml).toContain("https://example.org/release");
    expect(urlHtml).toContain("Сверить версию");

    const commentFirst =
      "---\n# Собрано автоматически\nstatus: accepted\n---\n# Решение";
    const keyFirst =
      "---\nstatus: accepted\n# Собрано автоматически\n---\n# Решение";
    expect(stripYamlFrontmatter(commentFirst)).toBe("# Решение");
    expect(stripYamlFrontmatter(keyFirst)).toBe("# Решение");
    expect(renderProse(commentFirst)).not.toContain("status: accepted");
    expect(renderProse(commentFirst)).toContain("Решение");
  });

  it("preserves GFM table column alignment on header and body cells", () => {
    const rightCenter = "| Цена | Доля |\n| ---: | :---: |\n| 500 | 10% |";
    const centerRight = "| Цена | Доля |\n| :---: | ---: |\n| 500 | 10% |";
    const unaligned = "| Цена | Доля |\n| --- | --- |\n| 500 | 10% |";

    const rcFrag = parseFragment(renderProse(rightCenter));
    const rcThs = Array.from(rcFrag.querySelectorAll("th"));
    const rcTds = Array.from(rcFrag.querySelectorAll("td"));
    expect(rcThs.map((el) => el.style.textAlign)).toEqual(["right", "center"]);
    expect(rcTds.map((el) => el.style.textAlign)).toEqual(["right", "center"]);

    const crFrag = parseFragment(renderProse(centerRight));
    expect(
      Array.from(crFrag.querySelectorAll("th")).map((el) => el.style.textAlign),
    ).toEqual(["center", "right"]);

    const plainFrag = parseFragment(renderProse(unaligned));
    expect(
      Array.from(plainFrag.querySelectorAll("th")).map(
        (el) => el.style.textAlign,
      ),
    ).toEqual(["", ""]);
  });

  it("preserves footnote target IDs, backref anchors, and default scroll navigation", () => {
    const html = renderProse("См. отчёт[^1].\n\n[^1]: За июнь");
    const frag = parseFragment(html);

    const fnRef = frag.querySelector('a[href="#user-content-fn-1"]');
    const fnItem = frag.querySelector('li[id="user-content-fn-1"]');
    const fnBack = frag.querySelector('a[href="#user-content-fnref-1"]');

    expect(fnRef).not.toBeNull();
    expect(fnRef?.getAttribute("id")).toBe("user-content-fnref-1");
    expect(fnRef?.getAttribute("data-markdown-link-kind")).toBe("footnote");
    expect(fnItem).not.toBeNull();
    expect(fnBack).not.toBeNull();
    expect(fnBack?.getAttribute("data-markdown-link-kind")).toBe("footnote");

    let defaultPrevented = false;
    let propagationStopped = false;
    const clickEvent: MarkdownLinkClickEvent = {
      preventDefault: () => {
        defaultPrevented = true;
      },
      stopPropagation: () => {
        propagationStopped = true;
      },
    };
    handleMarkdownLinkClick(
      resolveMarkdownLink("#user-content-fn-1"),
      clickEvent,
      createNav(),
    );
    expect(defaultPrevented).toBe(false);
    expect(propagationStopped).toBe(true);
  });
});

describe("Independent tsx syntax highlighting registration", () => {
  it("highlights tsx code in a clean first-load state without prior ts grammar registration", async () => {
    expect(fileLanguage("demo.tsx")).toBe("typescript");

    const script = [
      'import { highlightFileCode } from "./src/components/ui/code-diff-helpers";',
      'const tokens = await highlightFileCode("const x = 1;\\n", "tsx");',
      "console.log(JSON.stringify(tokens));",
    ].join("\n");
    const proc = spawnSync("bun", ["-e", script], {
      cwd: fileURLToPath(new URL("..", import.meta.url)),
      encoding: "utf8",
    });
    expect(proc.status).toBe(0);
    const freshTokens = JSON.parse(proc.stdout) as Array<{
      value: string;
      token?: string;
    }>;

    expect(
      freshTokens.some((t) => t.token === "keyword" && t.value === "const"),
    ).toBe(true);
    expect(
      freshTokens.some((t) => t.token === "number" && t.value === "1"),
    ).toBe(true);

    const directTokens = await highlightFileCode("const x = 1;\n", "tsx");
    expect(directTokens.map((t) => t.value).join("")).toBe("const x = 1;\n");
    expect(
      directTokens.some((t) => t.token === "keyword" && t.value === "const"),
    ).toBe(true);
  });
});

describe("Property-based Markdown safety invariants", () => {
  const taskKeyArb = fc
    .tuple(
      fc.constantFrom("VRN", "RINT", "PROJ2", "vrn"),
      fc.integer({ min: 1, max: 999 }),
    )
    .map(([prefix, num]) => `${prefix}-${num}`);

  const safeWordArb = fc.stringMatching(/^[a-zA-Z0-9_-]{1,12}$/);

  const markdownFragmentArb = fc.oneof(
    fc.tuple(taskKeyArb, taskKeyArb).map(([a, b]) => `[\`${a}\`](#${b})`),
    fc.tuple(taskKeyArb, safeWordArb).map(([k, f]) => `[${k}](${f}.md)`),
    fc
      .tuple(safeWordArb, taskKeyArb)
      .map(([cmd, k]) => `Run \`${cmd} ${k.toLowerCase()}\``),
    fc
      .tuple(fc.constantFrom("sh", "ts", "tsx", ""), safeWordArb, taskKeyArb)
      .map(
        ([lang, cmd, k]) =>
          `> \`\`\`${lang}\n> ${cmd} ${k.toLowerCase()}\n> \`\`\``,
      ),
    fc
      .tuple(safeWordArb, taskKeyArb)
      .map(([w, k]) => `Paragraph ${w} ${k} and ADR-0100`),
  );

  it("never renders [object Object] or nested interactive buttons inside links or code", () => {
    fc.assert(
      fc.property(
        fc.array(markdownFragmentArb, { minLength: 1, maxLength: 6 }),
        fc.boolean(),
        (fragments, asFileDoc) => {
          const md = fragments.join("\n\n");
          const html = asFileDoc ? renderFileDoc(md) : renderProse(md);
          expect(html).not.toContain("[object Object]");

          const frag = parseFragment(html);
          expect(frag.querySelector("a button")).toBeNull();
          expect(frag.querySelector("button button")).toBeNull();
          expect(frag.querySelector("code button")).toBeNull();
        },
      ),
      { seed: 102501, numRuns: 60 },
    );
  });

  it("never strips https URL lines placed between leading horizontal rules as YAML frontmatter", () => {
    const urlSegmentArb = fc.stringMatching(/^[a-z0-9][a-z0-9-]{0,9}$/);
    const bodyWordArb = fc.stringMatching(/^[a-zA-Z0-9]{1,12}$/);
    const urlArb = fc
      .tuple(fc.constantFrom("https", "http"), urlSegmentArb, urlSegmentArb)
      .map(([scheme, host, path]) => `${scheme}://${host}.example.org/${path}`);

    fc.assert(
      fc.property(urlArb, bodyWordArb, (url, body) => {
        const doc = `---\n${url}\n---\n${body}`;
        expect(stripYamlFrontmatter(doc)).toBe(doc);
        const html = renderProse(doc);
        expect(html).toContain(url);
        expect(html).toContain(body);
      }),
      { seed: 102502, numRuns: 60 },
    );
  });

  it("always strips valid YAML frontmatter with optional leading comments while preserving body", () => {
    const keyArb = fc.stringMatching(/^[a-z][a-z0-9_-]{1,10}$/);
    const valArb = fc.stringMatching(/^[a-zA-Z0-9_-]{1,14}$/);

    fc.assert(
      fc.property(
        fc.boolean(),
        fc.array(fc.tuple(keyArb, valArb), { minLength: 1, maxLength: 4 }),
        valArb,
        (leadingComment, pairs, body) => {
          const headerLines = [
            ...(leadingComment ? ["# generated metadata"] : []),
            ...pairs.map(([k, v]) => `${k}: ${v}`),
          ];
          const doc = `---\n${headerLines.join("\n")}\n---\n# ${body}`;
          expect(stripYamlFrontmatter(doc)).toBe(`# ${body}`);
        },
      ),
      { seed: 102503, numRuns: 60 },
    );
  });
});
