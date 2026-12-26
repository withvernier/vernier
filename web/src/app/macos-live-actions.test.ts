import { afterEach, describe, expect, it } from "bun:test";
import { clearRunHoldState, isRunHeld } from "@/api/desk/hold";
import type { Command, WorkspaceAction, WorkspaceResponse } from "@/api/generated/model";
import type { StreamEntity } from "@/lib/stream-items";
import { launchLiveWorkspace } from "./macos-live-actions";
import { buildNativeMenuPayload, dispatchNativeCommand } from "./use-macos-bridge";

afterEach(() => {
  clearRunHoldState();
});

function makeEntity(holdActive = false): StreamEntity {
  return {
    id: "VRN-1223",
    code: "VRN-1223",
    number: 1223,
    title: "Structural Run Lease",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "coord/vrn-1223-r3",
    parentTaskId: null,
    parts: [],
    paths: [],
    unblocks: [],
    openspecFiles: [],
    runs: [
      {
        id: 2196,
        part: "R3",
        branch: "coord/vrn-1223-r3",
        base: "1b5338de",
        root: "/tmp/wt",
        hold_active: holdActive,
        lease_fingerprint: "abc123456789",
      },
    ],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: true,
  };
}

function makeWorkspace(): WorkspaceResponse {
  return {
    preview: false,
    configError: false,
    editors: [{ id: "zed", name: "Zed" }, { id: "cursor", name: "Cursor" }],
    macTools: [{ id: "terminal", name: "Terminal" }],
    rows: [
      {
        run: 2196,
        part: "R3",
        branch: "coord/vrn-1223-r3",
        head: "1b5338de",
        target: "main",
        targetHead: "fb484e6f",
        blocked: false,
        holdActive: false,
        state: { status: "stopped" },
        comparison: { status: "stopped" },
      },
    ],
  };
}

describe("macOS live actions with atomic hold", () => {
  it("enters hold before launching editor on live:editor command", async () => {
    const trace: string[] = [];
    const actions: Command[] = [];
    const workspaceCalls: WorkspaceAction[] = [];

    const outcome = await launchLiveWorkspace(
      "live:editor:VRN-1223:R3:2196",
      [makeEntity(false)],
      {
        requestWorkspace: async (req) => {
          trace.push(`ws:${req.action}`);
          workspaceCalls.push(req);
          return makeWorkspace();
        },
        executeAction: async (cmd) => {
          trace.push(`act:${cmd.Action}`);
          actions.push(cmd);
          return { rev: 201 };
        },
        fetchRevision: async () => 200,
      },
      "cursor",
    );

    expect(outcome).toEqual({ kind: "editor", name: "Cursor" });
    expect(trace).toEqual(["ws:list", "act:hold_enter", "ws:editor"]);
    expect(actions[0].Action).toBe("hold_enter");
    expect(workspaceCalls[1].editor).toBe("cursor");
    expect(isRunHeld(2196)).toBe(true);
  });

  it("releases hold on live:hold-release command", async () => {
    const actions: Command[] = [];
    const outcome = await launchLiveWorkspace(
      "live:hold-release:VRN-1223:R3:2196",
      [makeEntity(true)],
      {
        requestWorkspace: async () => makeWorkspace(),
        executeAction: async (cmd) => {
          actions.push(cmd);
          return { rev: 205, changed_files: ["a.ts"] };
        },
        fetchRevision: async () => 204,
      },
    );

    expect(outcome.kind).toBe("hold-release");
    expect(actions).toHaveLength(1);
    expect(actions[0].Action).toBe("hold_release");
    expect(actions[0].Run).toBe(2196);
    expect(isRunHeld(2196)).toBe(false);
  });

  it("propagates holdActive and leaseFingerprint into buildNativeMenuPayload and accepts live:hold-release in dispatchNativeCommand", () => {
    const payload = buildNativeMenuPayload("vernier", [makeEntity(true)], "main");
    expect(payload.activeRuns).toEqual([
      {
        code: "VRN-1223",
        title: "Structural Run Lease",
        part: "R3 · #2196",
        holdActive: true,
        leaseFingerprint: "abc123456789",
      },
    ]);

    const accepted = dispatchNativeCommand("live:hold-release:VRN-1223:R3:2196", {
      entities: [],
      setKitOpen: () => {},
      setActiveOverlay: () => {},
      toggleOverlay: () => {},
      openPrimaryEntity: () => {},
      openStreamSheet: () => {},
      setNewTaskOpen: () => {},
      refresh: () => {},
    });
    expect(accepted).toBe(true);
  });
});
