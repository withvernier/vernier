import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { AgentWorkspace, previewLink } from "./agent-workspace";
import { workspaceLabels } from "./workspace-labels";
import { WorkspaceMacActions } from "./workspace-mac";

test("workspace launcher is accessible without prefetching local paths", () => {
  const html = renderToStaticMarkup(<AgentWorkspace task={123} />);
  expect(html).toContain("data-agent-workspace");
  expect(html).toContain("aria-label=");
  expect(html).not.toContain("file://");
  for (const labels of Object.values(workspaceLabels)) {
    expect(Object.keys(labels)).toEqual(Object.keys(workspaceLabels.en));
  }
});
test("preview links stay on loopback and separate the Desk cookie host", () => {
  expect(previewLink(3030, "127.0.0.1")).toBe("http://localhost:3030/");
  expect(previewLink(6099, "localhost")).toBe("http://127.0.0.1:6099/");
  for (const port of [0, undefined, NaN, 65536, 1.1, -1])
    expect(previewLink(port, "localhost")).toBeUndefined();
});


test("Mac shortcuts show only advertised tools and never expose a local directory", () => {
  const render = (tools: { id: string; name: string }[]) =>
    renderToStaticMarkup(
      <WorkspaceMacActions
        tools={tools}
        run={2}
        busy={true}
        onChoose={() => {
          throw new Error("unexpected launch");
        }}
      />,
    );
  expect(render([])).toBe("");
  const html = render([
    { id: "ghostty", name: "Ghostty" },
    { id: "copy-path", name: "Copy path" },
  ]);
  expect(html).toContain("Ghostty");
  expect(html).toContain('data-mac-actions="2"');
  expect(html).toContain("disabled");
  expect(html).not.toContain("iTerm");
  expect(html).not.toContain("/Applications/");
});
