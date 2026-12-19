import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { AgentWorkspace, previewLink } from "./agent-workspace";
import { workspaceLabels } from "./workspace-labels";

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
