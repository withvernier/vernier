import { expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { fileLanguage, highlightFileCode } from "@/features/desk/sliding/file-code";
import { FileDocument, resolveMarkdownFileLink } from "@/features/desk/sliding/file-markdown";

it("maps repository filenames to grammars and leaves unknown types as plain text", () => {
  expect(fileLanguage("internal/desk/main.GO")).toBe("go");
  expect(fileLanguage("src/readme.md")).toBe("markdown");
  expect(fileLanguage("Docker/Makefile")).toBe("makefile");
  expect(fileLanguage("some/file.unknown")).toBe(undefined);
  expect(fileLanguage("constructor")).toBe(undefined);
});

it("highlights Go without rewriting, dropping or executing any source", async () => {
  const text = 'package main\n\nfunc main() {\n  println("<script>alert(1)</script>")\n}\n';
  const tokens = await highlightFileCode(text, "go");
  expect(tokens.map(token => token.value).join("")).toBe(text);
  expect(tokens.some(token => token.token === "keyword" && token.value === "func")).toBe(true);
  expect(tokens.some(token => token.token === "string" && token.value.includes("<script>"))).toBe(true);
  expect(await highlightFileCode(text, "unknown")).toEqual([{ value: text }]);
  const large = " ".repeat(128 * 1024 + 1);
  expect(await highlightFileCode(large, "go")).toEqual([{ value: large }]);
});

it("normalizes relative Markdown links inside the pinned repository", () => {
  const current = { kind: "repository", repo: "fixture", head: "c".repeat(40), path: "doc/sub/readme.md" } as const;
  expect(resolveMarkdownFileLink(current, "../other%20notes.md#L7"))
    .toEqual({ ...current, path: "doc/other notes.md", line: 7 });
  expect(resolveMarkdownFileLink(current, "#L2")).toEqual({ ...current, line: 2 });
  for (const bad of ["../../../x.md", "../.git/config", "//example.com/a", "file:///tmp/x", "a%00.txt"]) {
    expect(resolveMarkdownFileLink(current, bad)).toBe(undefined);
  }
});

it("renders Markdown with fenced code, leaving external images and HTML inert", () => {
  const text = ["# Guide", "- item", '![remote](https://example.test/a.png)', "<script>bad()</script>",
    "```go\nfunc f() {}\n```"].join("\n\n");
  const html = renderToStaticMarkup(<FileDocument name="guide.md" text={text} />);
  expect(html).toContain("<h1>Guide</h1>");
  expect(html).toContain("<li>item</li>");
  expect(html).toContain("data-markdown-code-copy");
  expect(html).not.toContain("<img");
  expect(html).not.toContain("<script>");
  expect(html).not.toContain("https://example.test/a.png");
});

it("a line link opens the original Markdown with the target line marked", () => {
  const html = renderToStaticMarkup(<FileDocument name="guide.md" text={"# Heading\nParagraph"} source={{
    kind: "repository", path: "guide.md", line: 2,
  }} />);
  expect(html).toContain('data-file-markdown="source"');
  expect(html).toContain('data-file-line="2"');
  expect(html).not.toContain("<h1>");
});
