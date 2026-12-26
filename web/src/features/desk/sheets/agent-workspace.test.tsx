import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { WorkspaceResponse, WorkspaceRow } from "@/api/generated/model";
import { getLocale, setLocale } from "@/lib/i18n";
import {
  AgentWorkspace,
  previewLink,
  WorkspacePanelView,
} from "./agent-workspace";
import { workspaceLabels } from "./workspace-labels";
import { WorkspaceMacActions } from "./workspace-mac";

function makeRow(overrides: Partial<WorkspaceRow> = {}): WorkspaceRow {
  return {
    run: 1042,
    part: "R1",
    branch: "feat/vrn-766-r1",
    head: "ae7cc061234567890",
    target: "main",
    targetHead: "0f4a7651234567890",
    blocked: false,
    state: { status: "stopped" },
    comparison: { status: "stopped" },
    ...overrides,
  };
}

function makeData(
  overrides: Partial<WorkspaceResponse> = {},
): WorkspaceResponse {
  return {
    preview: false,
    configError: false,
    editors: [
      { id: "zed", name: "Zed" },
      { id: "cursor", name: "Cursor" },
    ],
    macTools: [
      { id: "finder", name: "Finder" },
      { id: "ghostty", name: "Ghostty" },
      { id: "copy-path", name: "Copy path" },
    ],
    rows: [makeRow()],
    ...overrides,
  };
}

const noopPerform = async () => {};
const noopSelect = () => {};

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
  const render = (
    tools: { id: string; name: string }[],
    openedToolId?: string,
  ) =>
    renderToStaticMarkup(
      <WorkspaceMacActions
        tools={tools}
        run={2}
        busy={true}
        openedToolId={openedToolId}
        onChoose={() => {
          throw new Error("unexpected launch");
        }}
      />,
    );
  expect(render([])).toBe("");
  expect(render([{ id: "copy-path", name: "Copy path" }])).toBe("");

  const single = render([
    { id: "ghostty", name: "Ghostty" },
    { id: "copy-path", name: "Copy path" },
  ]);
  expect(single).toContain("Ghostty");
  expect(single).toContain('data-mac-actions="2"');
  expect(single).toContain("grid-cols-1");
  expect(single).toContain("disabled");
  expect(single).not.toContain("Copy path");
  expect(single).not.toContain("iTerm");
  expect(single).not.toContain("/Applications/");

  const multi = render(
    [
      { id: "finder", name: "Finder" },
      { id: "ghostty", name: "Ghostty" },
      { id: "copy-path", name: "Copy path" },
    ],
    "ghostty",
  );
  expect(multi).toContain("grid-cols-2");
  expect(multi).toContain('data-opened="true"');
  expect(multi).not.toContain("Copy path");
});

test("WorkspacePanelView renders editor split-button, inline copy-path, and removes native select and refresh", () => {
  const prev = getLocale();
  setLocale("ru");
  try {
    const data = makeData();
    const html = renderToStaticMarkup(
      <WorkspacePanelView
        data={data}
        editor={data.editors[0]}
        editors={data.editors}
        busy={false}
        error=""
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(html).not.toContain("<select");
    expect(html).not.toContain(workspaceLabels.ru.refresh);
    expect(html).toContain("data-editor-split");
    expect(html).toContain('data-editor-launch="zed"');
    expect(html).toContain("Открыть в Zed");
    expect(html).toContain("data-editor-menu-trigger");
    expect(html).toContain("R1");
    expect(html).toContain("feat/vrn-766-r1");
    expect(html).toContain("ae7cc06");
    expect(html).toContain('data-copy-path="1042"');
    expect(html).not.toContain('role="status"');
    expect(html).not.toContain("workspace.yaml");
  } finally {
    setLocale(prev);
  }
});

test("Editor split-button hides dropdown chevron for single editor and shows in-place opened feedback", () => {
  const prev = getLocale();
  setLocale("en");
  try {
    const singleEditor = [{ id: "zed", name: "Zed" }];
    const data = makeData({ editors: singleEditor });
    const idleHtml = renderToStaticMarkup(
      <WorkspacePanelView
        data={data}
        editor={singleEditor[0]}
        editors={singleEditor}
        busy={false}
        error=""
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(idleHtml).toContain("Open in Zed");
    expect(idleHtml).not.toContain("data-editor-menu-trigger");

    const openedHtml = renderToStaticMarkup(
      <WorkspacePanelView
        data={data}
        editor={singleEditor[0]}
        editors={singleEditor}
        busy={false}
        error=""
        opened={{ run: 1042, kind: "editor", id: "zed" }}
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(openedHtml).toContain('data-opened="true"');
    expect(openedHtml).toContain(workspaceLabels.en.opened);
    expect(openedHtml).not.toContain('role="status"');

    const copiedHtml = renderToStaticMarkup(
      <WorkspacePanelView
        data={data}
        editor={singleEditor[0]}
        editors={singleEditor}
        busy={false}
        error=""
        opened={{ run: 1042, kind: "mac", id: "copy-path" }}
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(copiedHtml).toContain('data-copied="true"');
    expect(copiedHtml).not.toContain('role="status"');
  } finally {
    setLocale(prev);
  }
});

test("workspace.yaml warning appears only on configError and header shows count for multiple branches", () => {
  const prev = getLocale();
  setLocale("ru");
  try {
    const quietData = makeData({ preview: false, configError: false });
    const quietHtml = renderToStaticMarkup(
      <WorkspacePanelView
        data={quietData}
        editor={quietData.editors[0]}
        editors={quietData.editors}
        busy={false}
        error=""
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(quietHtml).not.toContain("~/.vernier/workspace.yaml");
    expect(quietHtml).toContain("Рабочие ветки");
    expect(quietHtml).not.toContain("Рабочие ветки ·");

    const multiErrorData = makeData({
      preview: false,
      configError: true,
      rows: [
        makeRow({ run: 1042, part: "R1" }),
        makeRow({ run: 1043, part: "R2", branch: "feat/vrn-766-r2" }),
      ],
    });
    const errorHtml = renderToStaticMarkup(
      <WorkspacePanelView
        data={multiErrorData}
        editor={multiErrorData.editors[0]}
        editors={multiErrorData.editors}
        busy={false}
        error=""
        perform={noopPerform}
        select={noopSelect}
      />,
    );
    expect(errorHtml).toContain("~/.vernier/workspace.yaml");
    expect(errorHtml).toContain(workspaceLabels.ru.invalid);
    expect(errorHtml).toContain("Рабочие ветки · 2");
  } finally {
    setLocale(prev);
  }
});

test("WorkspacePanelView displays hold badge and release hold button when a worktree run is held", () => {
  const prev = getLocale();
  setLocale("ru");
  try {
    const data = makeData({
      rows: [makeRow({ run: 2196, part: "R3", holdActive: true })],
    });
    const html = renderToStaticMarkup(
      <WorkspacePanelView
        data={data}
        editor={data.editors[0]}
        editors={data.editors}
        busy={false}
        error=""
        perform={noopPerform}
        onReleaseHold={async () => {}}
        select={noopSelect}
      />,
    );
    expect(html).toContain('data-workspace-hold-active="2196"');
    expect(html).toContain('data-workspace-hold-release="2196"');
    expect(html).toContain(workspaceLabels.ru.holdActive);
    expect(html).toContain(workspaceLabels.ru.releaseHold);
  } finally {
    setLocale(prev);
  }
});
