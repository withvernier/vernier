import { expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import { TaskPathLink } from "@/features/desk/sheets/task-file-link";
import { deskFileKey, DeskNavContext, parseRepositoryFileTarget, type DeskNavigator } from "@/lib/nav-graph";

const nav: DeskNavigator = {
  openTask() {}, openTaskThread() {}, openKnowledge() {}, openReview() {}, openFile() {},
};

it("keeps a safe exact repository path and optional line", () => {
  expect(parseRepositoryFileTarget("./src/project%20files/a.go#L12"))
    .toEqual({ kind: "repository", path: "src/project files/a.go", line: 12 });
  for (const href of ["", "/", "../private/config", "src/%2e%2e/cfg", "https://example.org/a", "file:///tmp/x",
    ".git/config", "src/a%00.go", "//example.org/a", "src\\a", "foo/%252e", "src/link#L0", "src/"]) {
    expect(parseRepositoryFileTarget(href)).toBe(undefined);
  }
  expect(deskFileKey({ kind: "repository", path: "src/x.go", head: "a".repeat(40) }))
    .not.toBe(deskFileKey({ kind: "repository", path: "src/x.go", head: "b".repeat(40) }));
});

it("shows file actions in a card and retains the other link types", () => {
  const links = [
    "[Исходник](src/main.go#L2)", "[Конфиг](app/config.md)", "[ADR](./ADR-0014.md)", "[OpenSpec](openspec/specs/mail/spec.md#rules)",
    "[Внешняя](https://example.org/a)", "[Каталог](docs/guide.md#intro)", "[Вложение](#vrn-file-" + "0".repeat(64) + ")",
    "[Запрещено](../src/hidden.go)",
  ].join("\n\n");
  const html = renderToStaticMarkup(<DeskNavContext.Provider value={nav}>
    <MarkdownProse content={links} />
    <TaskPathLink path="src/main.go" />
    <TaskPathLink path="docs/" />
  </DeskNavContext.Provider>);
  expect(html.match(/data-markdown-link-kind="repository-file"/g)).toHaveLength(2);
  expect(html.match(/data-markdown-link-kind="doc"/g)).toHaveLength(3);
  expect(html).toContain('data-markdown-link-kind="external"');
  expect(html).toContain('data-markdown-link-kind="blocked"');
  expect(html).toContain('data-task-attachment="true"');
  expect(html).toContain('data-task-file-path="src/main.go"');
  expect(html).not.toContain('data-task-file-path="docs/"');
});
