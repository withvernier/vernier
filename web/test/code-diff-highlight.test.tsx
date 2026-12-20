import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { CodeDiffCard, type DiffLine } from "@/components/ui/code-diff";
import {
  ensureHighlightLanguage,
  fileLanguage,
  renderHighlightedCode,
} from "@/components/ui/code-diff-helpers";

describe("Code diff lowlight syntax highlighting", () => {
  it("falls back synchronously to plain text before a grammar is loaded, for unknown extensions, and for ultra-long lines", () => {
    expect(fileLanguage("src/query.sql")).toBe("sql");
    expect(fileLanguage("notes/plain.unknown")).toBeUndefined();

    // Unloaded grammar (lua) returns plain text synchronously without throwing.
    const beforeLoad = renderHighlightedCode("local x = 42 -- comment", "scripts/init.lua");
    expect(beforeLoad).toBe("local x = 42 -- comment");

    // Unknown file extension and blank/ultra-long lines stay plain.
    expect(renderHighlightedCode("plain line", "notes/file.unknown")).toBe("plain line");
    expect(renderHighlightedCode("", "src/main.go")).toBe("\u00A0");
    const longLine = `const x = "${"a".repeat(600)}";`;
    expect(renderHighlightedCode(longLine, "src/app.ts")).toBe(longLine);
  });

  it("highlights multi-language diff lines with lowlight grammars and memoizes rendered nodes", async () => {
    expect(await ensureHighlightLanguage("src/lib.rs")).toBe(true);
    expect(await ensureHighlightLanguage("scripts/build.py")).toBe(true);
    expect(await ensureHighlightLanguage("db/query.sql")).toBe(true);

    const rustLine = 'pub fn greet(name: &str) -> &' + "static str { \"hello\" }";
    const rustNode = renderHighlightedCode(rustLine, "src/lib.rs");
    const rustHtml = renderToStaticMarkup(React.createElement("code", null, rustNode));
    expect(rustHtml).toContain('data-code-token="keyword"');
    expect(rustHtml).toContain('data-code-token="string"');
    expect(rustHtml).toContain("greet");

    // Exact ReactNode reference is reused from per-line cache for 60fps virtualized scrolling.
    expect(renderHighlightedCode(rustLine, "src/lib.rs")).toBe(rustNode);

    const pyHtml = renderToStaticMarkup(
      React.createElement("code", null, renderHighlightedCode("def run(x): # check", "scripts/build.py")),
    );
    expect(pyHtml).toContain('data-code-token="keyword"');
    expect(pyHtml).toContain('data-code-token="comment"');

    const sqlHtml = renderToStaticMarkup(
      React.createElement("code", null, renderHighlightedCode("SELECT id FROM tasks WHERE id = 1;", "db/query.sql")),
    );
    expect(sqlHtml).toContain('data-code-token="keyword"');
  });

  it("renders lowlight syntax tokens inside CodeDiffCard unified and split rows", async () => {
    expect(await ensureHighlightLanguage("internal/desk/diff.go")).toBe(true);
    const lines: DiffLine[] = [
      { type: "hunk", text: "@@ -1,2 +1,2 @@ func render()" },
      { type: "del", oldLine: 1, text: 'func oldName() string { return "old" }' },
      { type: "add", newLine: 1, text: 'func newName() string { return "new" }' },
    ];

    const unifiedHtml = renderToStaticMarkup(
      <CodeDiffCard
        filePath="internal/desk/diff.go"
        additions={1}
        deletions={1}
        lines={lines}
        mode="unified"
      />,
    );
    expect(unifiedHtml).toContain('data-code-token="keyword"');
    expect(unifiedHtml).toContain('data-code-token="string"');

    const splitHtml = renderToStaticMarkup(
      <CodeDiffCard
        filePath="internal/desk/diff.go"
        additions={1}
        deletions={1}
        lines={lines}
        mode="split"
      />,
    );
    expect(splitHtml).toContain('data-code-token="keyword"');
    expect(splitHtml).toContain('data-code-token="string"');
  });
});
