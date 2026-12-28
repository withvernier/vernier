import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { resetCapabilitiesAndUserForTests } from "@/api/desk/capabilities";
import { clearRunHoldState } from "@/api/desk/hold";
import type {
  Command,
  WorkspaceAction,
  WorkspaceResponse,
  WorkspaceRow,
} from "@/api/generated/model";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../../test/with-window";
import { WorkspacePanel } from "./agent-workspace";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  clearRunHoldState();
  resetCapabilitiesAndUserForTests();
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeRow(overrides: Partial<WorkspaceRow> = {}): WorkspaceRow {
  return {
    run: 2785,
    part: "R1",
    branch: "feat/vrn-1370-r1",
    head: "1f4c60c2b9930c410",
    target: "main",
    targetHead: "1f4c60c2b9930c410",
    blocked: false,
    holdActive: false,
    state: { status: "stopped" },
    comparison: { status: "stopped" },
    ...overrides,
  };
}

function makeWorkspaceResponse(
  rowOverrides: Partial<WorkspaceRow> = {},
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
      { id: "terminal", name: "Terminal" },
      { id: "iterm", name: "iTerm" },
      { id: "copy-path", name: "Copy path" },
    ],
    rows: [makeRow(rowOverrides)],
  };
}

function jsonResponse(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), {
    status,
    headers: { "Content-Type": "application/json" },
  });
}

async function flushTicks(count = 5, delayMs = 15): Promise<void> {
  for (let i = 0; i < count; i += 1) {
    await React.act(async () => {
      await new Promise((resolve) => setTimeout(resolve, delayMs));
    });
  }
}

interface MountedWorkspace {
  dom: JSDOM;
  container: HTMLDivElement;
  unmount: () => Promise<void>;
}

async function mountWorkspacePanel(
  task: number,
  fetchImpl: typeof fetch,
): Promise<MountedWorkspace> {
  const dom = new JSDOM(
    "<!doctype html><html><body><div id='root'></div></body></html>",
    { url: "http://127.0.0.1:8791/" },
  );
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    localStorage: dom.window.localStorage,
    HTMLElement: dom.window.HTMLElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    fetch: fetchImpl,
  });

  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const container = dom.window.document.getElementById("root") as HTMLDivElement;
  const root: Root = createRoot(container);

  await React.act(async () => {
    root.render(
      <QueryClientProvider client={queryClient}>
        <WorkspacePanel task={task} />
      </QueryClientProvider>,
    );
  });

  return {
    dom,
    container,
    unmount: async () => {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      restore();
      dom.window.close();
    },
  };
}

describe("WorkspacePanel re-fetch loop regression (VRN-1370)", () => {
  it("fetches workspace list exactly once on mount and keeps editor and macOS tool buttons enabled", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const workspaceCalls: WorkspaceAction[] = [];

    const fetchMock: typeof fetch = (async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.endsWith("/api/workspace")) {
        const body = JSON.parse(String(init?.body ?? "{}")) as WorkspaceAction;
        workspaceCalls.push(body);
        return jsonResponse(makeWorkspaceResponse());
      }
      return jsonResponse({}, 404);
    }) as typeof fetch;

    const mounted = await mountWorkspacePanel(1370, fetchMock);
    try {
      await flushTicks(6, 15);

      const listCalls = workspaceCalls.filter((c) => c.action === "list");
      expect(listCalls).toHaveLength(1);
      expect(listCalls[0]).toEqual({ action: "list", task: 1370 });

      const section = mounted.container.querySelector("section");
      expect(section?.getAttribute("aria-busy")).toBe("false");

      const editorBtn = mounted.container.querySelector<HTMLButtonElement>(
        'button[data-editor-launch="zed"]',
      );
      expect(editorBtn).not.toBeNull();
      expect(editorBtn?.disabled).toBe(false);
      expect(editorBtn?.textContent).toContain("Открыть в Zed");

      for (const label of ["Finder", "Terminal", "iTerm"]) {
        const toolBtn = mounted.container.querySelector<HTMLButtonElement>(
          `button[aria-label="${label}"]`,
        );
        expect(toolBtn).not.toBeNull();
        expect(toolBtn?.disabled).toBe(false);
      }
    } finally {
      await mounted.unmount();
    }
  });

  it("launches editor using the latest row via rowsRef without re-triggering list polling", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const workspaceCalls: WorkspaceAction[] = [];
    const actionCalls: Command[] = [];
    let currentRow: Partial<WorkspaceRow> = {
      run: 2785,
      part: "R1",
      branch: "feat/vrn-1370-r1",
      head: "1f4c60c2b9930c410",
    };

    const fetchMock: typeof fetch = (async (input, init) => {
      const url = typeof input === "string" ? input : input.toString();
      if (url.endsWith("/api/workspace")) {
        const body = JSON.parse(String(init?.body ?? "{}")) as WorkspaceAction;
        workspaceCalls.push(body);
        if (body.action === "mac") {
          currentRow = {
            run: 2785,
            part: "R2",
            branch: "feat/vrn-1370-r2",
            head: "abcdef1234567890",
          };
          return jsonResponse(makeWorkspaceResponse(currentRow));
        }
        if (body.action === "editor") {
          return jsonResponse(
            makeWorkspaceResponse({ ...currentRow, holdActive: true }),
          );
        }
        return jsonResponse(makeWorkspaceResponse(currentRow));
      }
      if (url.endsWith("/api/revision")) {
        return jsonResponse(14132);
      }
      if (url.endsWith("/api/action")) {
        const cmd = JSON.parse(String(init?.body ?? "{}")) as Command;
        actionCalls.push(cmd);
        return jsonResponse({ ok: true, rev: 14133 });
      }
      return jsonResponse({}, 404);
    }) as typeof fetch;

    const mounted = await mountWorkspacePanel(1370, fetchMock);
    try {
      await flushTicks(4, 15);
      expect(workspaceCalls.filter((c) => c.action === "list")).toHaveLength(1);

      const finderBtn = mounted.container.querySelector<HTMLButtonElement>(
        'button[aria-label="Finder"]',
      );
      expect(finderBtn?.disabled).toBe(false);
      await React.act(async () => {
        finderBtn?.click();
      });
      await flushTicks(4, 15);

      const macCalls = workspaceCalls.filter((c) => c.action === "mac");
      expect(macCalls).toHaveLength(1);
      expect(macCalls[0]).toEqual({
        action: "mac",
        task: 1370,
        run: 2785,
        head: "1f4c60c2b9930c410",
        editor: "finder",
      });
      expect(workspaceCalls.filter((c) => c.action === "list")).toHaveLength(1);

      const editorBtn = mounted.container.querySelector<HTMLButtonElement>(
        'button[data-editor-launch="zed"]',
      );
      expect(editorBtn?.disabled).toBe(false);
      await React.act(async () => {
        editorBtn?.click();
      });
      await flushTicks(4, 15);

      expect(actionCalls).toHaveLength(1);
      expect(actionCalls[0]?.Action).toBe("hold_enter");
      expect(actionCalls[0]?.Task).toBe("VRN-1370");
      expect(actionCalls[0]?.Part).toBe("R2");
      expect(actionCalls[0]?.Run).toBe(2785);

      const editorCalls = workspaceCalls.filter((c) => c.action === "editor");
      expect(editorCalls).toHaveLength(1);
      expect(editorCalls[0]).toEqual({
        action: "editor",
        task: 1370,
        run: 2785,
        head: "abcdef1234567890",
        editor: "zed",
      });
      // 1 on initial mount + 1 inside openInEditorWithHold; no post-setData loop.
      expect(workspaceCalls.filter((c) => c.action === "list")).toHaveLength(2);

      const section = mounted.container.querySelector("section");
      expect(section?.getAttribute("aria-busy")).toBe("false");
      expect(editorBtn?.disabled).toBe(false);
      expect(editorBtn?.getAttribute("data-opened")).toBe("true");
    } finally {
      await mounted.unmount();
    }
  });
});
