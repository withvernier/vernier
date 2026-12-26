import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import type { RAGReadResponse } from "@/api/desk/rag";
import { overrideGlobals } from "../../../../test/with-window";
import { DocSheet } from "./doc-sheet";

async function renderRAGDocument(
  document: Pick<RAGReadResponse, "uri" | "title" | "content"> & Partial<Pick<RAGReadResponse, "trust" | "tainted">>,
  query = document.uri,
): Promise<HTMLElement> {
  const { window } = new JSDOM("<!doctype html><div id='root'></div>");
  const restore = overrideGlobals({
    window,
    document: window.document,
    HTMLElement: window.HTMLElement,
    Element: window.Element,
    Node: window.Node,
    getComputedStyle: window.getComputedStyle,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (input: string) => {
      const request = new URL(input, "http://desk.test");
      if (request.pathname !== "/api/rag/read" || request.searchParams.get("uri") !== query) {
        return new Response(null, { status: 404 });
      }
      return Response.json({ authority: 4, trust: "untrusted", ...document });
    },
  });
  const container = window.document.querySelector("#root")!;
  const root = createRoot(container);
  try {
    await React.act(async () => {
      root.render(<DocSheet doc={undefined} missingDocQuery={query} onCloseSheet={() => {}} />);
    });
    const article = container.querySelector("article");
    if (!article) throw new Error(`RAG document did not render: ${container.textContent}`);
    return article.cloneNode(true) as HTMLElement;
  } finally {
    await React.act(async () => root.unmount());
    restore();
    window.close();
  }
}

describe("RAG document sheet", () => {
  it("renders Markdown and drops only the first matching H1", async () => {
    const article = await renderRAGDocument({
      uri: "rag://docs/Retry #1.MD",
      title: "`Retry` policy",
      content: "---\ntitle: Retry policy\n---\n\n# `Retry` policy ###\n\n" +
        "## Details\n\n- **Three attempts**\n\n# `Retry` policy\n\n<i>literal HTML</i>",
    });
    expect(article.querySelector("h2")?.textContent).toBe("Retry policy");
    const body = article.querySelector('[data-slot="markdown-prose"]');
    expect(body?.querySelector("h2")?.textContent).toBe("Details");
    expect(body?.querySelector("li strong")?.textContent).toBe("Three attempts");
    expect(body?.querySelectorAll("h1")).toHaveLength(1);
    expect(body?.querySelector("h1")?.textContent).toBe("Retry policy");
    expect(body?.querySelector("i")).toBeNull();
    expect(body?.textContent).toContain("<i>literal HTML</i>");
  });

  for (const extension of ["md", "mdx", "markdown"]) {
    it(`renders inline Markdown in .${extension} without a heading or fence`, async () => {
      const uri = `rag://docs/intro.${extension}`;
      const article = await renderRAGDocument({ uri, title: "Intro", content: "**Overview**" }, `${uri}#intro`);
      expect(article.querySelector("strong")?.textContent).toBe("Overview");
    });
  }

  it("recognizes Markdown headings in an extensionless document and preserves a distinct first H1", async () => {
    const article = await renderRAGDocument({
      uri: "rag://docs/README",
      title: "Intro",
      content: "Getting started\n===============\n\n# Intro",
    });
    expect(Array.from(article.querySelectorAll("h1"), (heading) => heading.textContent)).toEqual([
      "Getting started",
      "Intro",
    ]);
  });

  it("recognizes a fenced code block without a Markdown extension", async () => {
    const article = await renderRAGDocument({
      uri: "rag://docs/example",
      title: "Example",
      content: "~~~\n# inside the code block\n~~~",
    });
    expect(article.querySelector("pre")?.textContent).toContain("# inside the code block");
    expect(article.querySelector("h1")).toBeNull();
  });

  for (const [file, content] of [
    ["sample.json", '# sample\n\n```json\n{ "key": "<i>literal</i>" }\n```'],
    ["sample.yaml", "# sample\n\n```yaml\nkey: '**literal**'\n```"],
    ["sample.txt", "# sample\n\n  **literal**"],
    ["sample.ts", "    const tag = '<i>literal</i>';\n"],
  ]) {
    it(`shows ${file} as literal monospace text`, async () => {
      const article = await renderRAGDocument({ uri: `rag://docs/${file}`, title: "sample", content });
      expect(article.querySelector(".font-mono")?.textContent).toBe(content);
      expect(article.querySelector('[data-slot="markdown-prose"]')).toBeNull();
      expect(article.querySelector("i, strong, h1")).toBeNull();
    });
  }

  it("renders human-readable external input badge with IFC tainted diagnostic tooltip", async () => {
    const article = await renderRAGDocument({
      uri: "rag://docs/external.md",
      title: "External note",
      content: "Body",
      trust: "untrusted",
      tainted: true,
    });
    const badge = article.querySelector('[data-rag-doc-tainted="true"]');
    expect(badge).not.toBeNull();
    expect(badge?.getAttribute("title")).toBe("IFC tainted");
    expect(badge?.textContent).toMatch(/Внешний источник|External input/);
    expect(badge?.textContent).not.toBe("tainted");
  });
});
