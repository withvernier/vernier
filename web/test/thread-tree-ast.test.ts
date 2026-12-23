import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { formatQuoteMarkdown, threadMessagePreview } from "@/lib/thread-tree";

function renderMarkdown(content: string): DocumentFragment {
  return JSDOM.fragment(
    renderToStaticMarkup(createElement(MarkdownProse, { content })),
  );
}

describe("thread Markdown quotes", () => {
  it("preserves literal tabs and blank code lines in a fence inside a quoted list", () => {
    const body = [
      "> - ~~~",
      ">   \tbuild",
      ">     ",
      ">   done",
      ">   ~~~",
    ].join("\r\n");
    const html = renderMarkdown(formatQuoteMarkdown("Avery", body));

    expect(
      html.querySelector("blockquote blockquote li pre code")?.textContent,
    ).toBe("\tbuild\n  \ndone\n");
  });

  it("preserves tab stops in container indentation and fence padding", () => {
    const listCode = formatQuoteMarkdown("Avery", "- \t~~~\n\t\tbuild\n\t~~~");
    const paddedFence = formatQuoteMarkdown("Avery", "  ```\n\tbuild\n  ```");

    expect(
      renderMarkdown(listCode).querySelector("li pre code")?.textContent,
    ).toBe("\tbuild\n");
    expect(
      renderMarkdown(paddedFence).querySelector("pre code")?.textContent,
    ).toBe("  build\n");
  });

  it("retains six body lines and keeps the reply outside a truncated fence", () => {
    const body = "\uFEFF```\nOne\nTwo\nThree\nFour\nFive\nSix\n```";
    const quote = formatQuoteMarkdown("Avery", body);
    const html = renderMarkdown(`${quote}Reply`);

    expect(quote).toBe(
      "> **Avery:**\n>\n> ```\n> One\n> Two\n> Three\n> Four\n> Five\n\n",
    );
    expect(html.querySelector("blockquote pre code")?.textContent).toBe(
      "One\nTwo\nThree\nFour\nFive\n",
    );
    expect(html.querySelector("blockquote + p")?.textContent).toBe("Reply");
  });

  it("resolves nested image and link references before clipping the quote", () => {
    const body = [
      "> - [![Diagram][image]][DOC]",
      "> - ~~~",
      ">   [doc]: literal code",
      ">   ~~~",
      "",
      "[image]: images/diagram.png",
      '[doc]: <docs/project (v2).md> "Project"',
      "[DOC]: docs/duplicate.md",
    ].join("\n");
    const quote = formatQuoteMarkdown("Avery", body);
    const html = renderMarkdown(`${quote}[Reply][doc]\n\n[doc]: docs/reply.md`);

    expect(html.querySelector("blockquote a")?.getAttribute("href")).toBe(
      "#doc:docs/project (v2).md",
    );
    expect(html.querySelector("blockquote a img")?.getAttribute("src")).toBe(
      "images/diagram.png",
    );
    expect(html.querySelector("blockquote pre code")?.textContent).toBe(
      "[doc]: literal code\n",
    );
    expect(html.querySelector("blockquote + p a")?.getAttribute("href")).toBe(
      "#doc:docs/reply.md",
    );
  });
});

describe("thread message previews", () => {
  it("extracts visible prose from metadata, nested quotes, GFM links, and code", () => {
    const body = [
      "\uFEFF---",
      "title: Hidden title",
      "---",
      "# Status &amp; notes",
      "",
      "> - [x] [Review][doc] is ~~pending~~ **complete**.",
      "> - `worker_id` updated.",
      "> - ~~~",
      ">   Hidden command",
      ">   ~~~",
      "",
      "[doc]: docs/project.md",
    ].join("\r\n");

    expect(threadMessagePreview(body)).toBe(
      "Status & notes Review is pending complete. worker_id updated.",
    );
    expect(threadMessagePreview("~~~\nOnly code\n~~~")).toBe("");
  });
});
