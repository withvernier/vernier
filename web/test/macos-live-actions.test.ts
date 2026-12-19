import { describe, expect, it } from "bun:test";
import type { WorkspaceAction, WorkspaceResponse } from "@/api/generated/model";
import { parseDeepLinkOpenParam } from "@/app/deep-links";
import { launchLiveWorkspace } from "@/app/macos-live-actions";
import {
  buildNativeMenuPayload,
  dispatchNativeCommand,
  type NativeCommandOptions,
} from "@/app/use-macos-bridge";
import { parseMacosNativeCommand } from "@/lib/runtime-schemas";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const runs = [1, 2].map((n) => ({
  id: 41 + n,
  part: `R${n}`,
  branch: `feat/vrn-17-r${n}`,
  root: "", base: "main",
}));
const task = { code: "VRN-17", title: "Test", runs } as StreamEntity;

function workspace() {
  const calls: WorkspaceAction[] = [];
  const data: WorkspaceResponse = {
    editors: [{ id: "cursor", name: "Cursor" }, { id: "zed", name: "Zed" }],
    macTools: [{ id: "terminal", name: "Terminal" }],
    preview: false,
    configError: false,
    rows: runs.map((r) => ({
      part: r.part, branch: r.branch, run: r.id, head: "abc" + r.id,
      blocked: false, target: "main", targetHead: "def",
      state: { status: "idle" }, comparison: { status: "idle" },
    })),
  };
  return {
    calls, data,
    async request(action: WorkspaceAction) {
      calls.push(action);
      return data;
    },
  };
}

describe("macOS live run actions", () => {
  it("keeps all parts separate and validates routed actions", () => {
    const menu = buildNativeMenuPayload("Project", [task]);
    expect(menu.activeRuns.map((r) => r.part)).toEqual(["R1 · #42", "R2 · #43"]);
    for (const command of [
      "live:editor:VRN-17:R2:43", "live:terminal:VRN-17:R1:42", "live:changes:VRN-17",
    ]) {
      expect(parseMacosNativeCommand(command).ok).toBe(true);
    }
    for (const command of [
      "live:editor:VRN-17:R2", "live:approve:VRN-17", "live:editor:VRN-17:R2:-2",
      "live:terminal:VRN-17:R1:42:/tmp", "live:changes:VRN-0", "live:changes:VRN-1\n",
    ]) {
      expect(parseMacosNativeCommand(command).ok).toBe(false);
    }
  });

  it("checks the selected run and head before using the preferred editor or Terminal", async () => {
    for (const mode of ["editor", "terminal"]) {
      const w = workspace();
      await launchLiveWorkspace(`live:${mode}:VRN-17:R2:43`, [task], w.request, "zed");
      expect(w.calls).toEqual([
        { task: 17, action: "list" },
        {
          task: 17, action: mode === "terminal" ? "mac" : "editor", run: 43,
          head: "abc43", editor: mode === "terminal" ? "terminal" : "zed",
        },
      ]);
    }
  });

  it("never launches a stale, missing, blocked or replaced workspace", async () => {
    const command = "live:editor:VRN-17:R2:43";
    const fresh = workspace();
    const stale = await launchLiveWorkspace(command, [{ ...task, runs: [runs[0]] }], fresh.request).catch((e) => e);
    expect(stale instanceof Error).toBe(true);
    expect(fresh.calls).toHaveLength(0);
    for (const patch of [{ blocked: true }, { head: "" }, { branch: "other" }, { run: 44 }]) {
      const w = workspace();
      Object.assign(w.data.rows[1], patch);
      const failure = await launchLiveWorkspace(command, [task], w.request).catch((e) => e);
      expect(failure instanceof Error).toBe(true);
      expect(w.calls).toEqual([{ action: "list", task: 17 }]);
    }
  });

  it("routes changes through Desk's deep link and preserves unrelated query parameters", () => {
    const location = new URL("https://example.test/?project=demo#task-9");
    const opened: string[] = [];
    const restore = overrideGlobals({
      window: {
        location,
        history: { pushState(_: unknown, __: string, url: URL) { location.href = url.href; } },
        dispatchEvent(ev: Event) { opened.push(ev.type); },
      },
      PopStateEvent: Event,
    });
    try {
      const opts: NativeCommandOptions = {
        refresh() {}, toggleOverlay() {}, setNewTaskOpen() {}, openStreamSheet() {},
        setKitOpen() {}, setActiveOverlay() {},
        openPrimaryEntity(code: string) { opened.push(code); },
      };
      expect(dispatchNativeCommand("live:changes:VRN-17", opts)).toBe(true);
      expect(opened).toEqual(["VRN-17", "popstate"]);
      expect(parseDeepLinkOpenParam()).toEqual({ kind: "diff", id: "diff:VRN-17", code: "VRN-17" });
      expect(location.searchParams.get("project")).toEqual("demo");
      expect(location.hash).toEqual("");
    } finally {
      restore();
    }
  });
});
