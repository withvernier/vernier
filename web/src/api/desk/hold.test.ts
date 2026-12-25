import { afterEach, describe, expect, it } from "bun:test";
import type { Command, WorkspaceAction, WorkspaceResponse } from "@/api/generated/model";
import { DeskApiError } from "@/api/mutator";
import {
  applyHoldLeaseSSEEvent,
  buildHoldEnterCommand,
  buildHoldReleaseCommand,
  clearRunHoldState,
  getRunHoldState,
  HoldEditorLaunchError,
  isRunHeld,
  openInEditorWithHold,
  releaseRunHold,
} from "./hold";

afterEach(() => {
  clearRunHoldState();
});

function makeWorkspaceResponse(overrides: Partial<WorkspaceResponse> = {}): WorkspaceResponse {
  return {
    preview: false,
    configError: false,
    editors: [
      { id: "zed", name: "Zed" },
      { id: "cursor", name: "Cursor" },
      { id: "folder", name: "Finder" },
    ],
    rows: [
      {
        run: 2196,
        part: "R3",
        branch: "coord/vrn-1223-r3",
        head: "1b5338de5980cfb197a4405fab6214efc21949a4",
        target: "main",
        targetHead: "fb484e6f",
        blocked: false,
        holdActive: false,
        state: { status: "stopped" },
        comparison: { status: "stopped" },
      },
    ],
    ...overrides,
  };
}

describe("atomic hold + open-in-editor protocol", () => {
  it("builds hold_enter and hold_release commands with explicit task, part, run, and rev", () => {
    const enter = buildHoldEnterCommand({
      task: "VRN-1223",
      part: "R3",
      run: 2196,
      rev: 100,
      reason: "open_in_editor:web/src/app.tsx:42",
      commandId: "cmd-enter",
    });
    expect(enter.Action).toBe("hold_enter");
    expect(enter.Task).toBe("VRN-1223");
    expect(enter.Part).toBe("R3");
    expect(enter.Run).toBe(2196);
    expect(enter.Rev).toBe(100);
    expect(enter.command_id).toBe("cmd-enter");

    const release = buildHoldReleaseCommand({
      task: "VRN-1223",
      part: "R3",
      run: 2196,
      rev: 101,
      commandId: "cmd-release",
    });
    expect(release.Action).toBe("hold_release");
    expect(release.Run).toBe(2196);
    expect(release.Rev).toBe(101);
  });

  it("executes hold_enter strictly BEFORE opening the editor with worktree + file + line", async () => {
    const trace: string[] = [];
    const actions: Command[] = [];
    const workspaceCalls: WorkspaceAction[] = [];

    const result = await openInEditorWithHold({
      taskNumber: 1223,
      taskCode: "VRN-1223",
      part: "R3",
      runId: 2196,
      file: "web/src/features/desk/sheets/diff-sheet.tsx",
      line: 88,
      preferredEditor: "cursor",
      currentRev: 50,
      persistPreference: false,
      requestWorkspace: async (req) => {
        trace.push(`workspace:${req.action}`);
        workspaceCalls.push(req);
        return makeWorkspaceResponse();
      },
      executeAction: async (cmd) => {
        trace.push(`action:${cmd.Action}`);
        actions.push(cmd);
        return {
          rev: 51,
          lease_fingerprint: "fp-held-123",
          checkpoint_tree_sha: "abc1234567890",
        };
      },
      fetchRevision: async () => 50,
    });

    expect(trace).toEqual(["workspace:list", "action:hold_enter", "workspace:editor"]);
    expect(actions).toHaveLength(1);
    expect(actions[0].Action).toBe("hold_enter");
    expect(actions[0].Run).toBe(2196);
    expect(workspaceCalls[1]).toEqual({
      action: "editor",
      task: 1223,
      run: 2196,
      head: "1b5338de5980cfb197a4405fab6214efc21949a4",
      editor: "cursor",
      file: "web/src/features/desk/sheets/diff-sheet.tsx",
      line: 88,
    });
    expect(result.holdActive).toBe(true);
    expect(result.holdEntered).toBe(true);
    expect(result.leaseFingerprint).toBe("fp-held-123");
    expect(result.checkpointTreeSha).toBe("abc1234567890");
    expect(isRunHeld(2196)).toBe(true);
  });

  it("fails closed and NEVER launches the editor if hold_enter is rejected", async () => {
    const workspaceActions: string[] = [];

    let caught: unknown;
    try {
      await openInEditorWithHold({
        taskNumber: 1223,
        taskCode: "VRN-1223",
        part: "R3",
        runId: 2196,
        file: "internal/desk/workspace/workspace.go",
        line: 12,
        currentRev: 50,
        persistPreference: false,
        requestWorkspace: async (req) => {
          workspaceActions.push(req.action);
          return makeWorkspaceResponse();
        },
        executeAction: async () => {
          throw new DeskApiError(403, "hold_enter forbidden");
        },
        fetchRevision: async () => 50,
      });
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(DeskApiError);
    expect((caught as Error).message).toContain("hold_enter forbidden");

    expect(workspaceActions).toEqual(["list"]);
    expect(isRunHeld(2196)).toBe(false);
  });

  it("retries hold_enter once on 409 rev conflict and preserves holdActive if editor launch fails", async () => {
    let attempts = 0;
    let revFetches = 0;

    let caught: unknown;
    try {
      await openInEditorWithHold({
        taskNumber: 1223,
        taskCode: "VRN-1223",
        part: "R3",
        runId: 2196,
        file: "web/src/api/desk/hold.ts",
        line: 10,
        currentRev: 50,
        persistPreference: false,
        requestWorkspace: async (req) => {
          if (req.action === "editor") {
            throw new Error("editor binary failed");
          }
          return makeWorkspaceResponse();
        },
        executeAction: async (cmd) => {
          attempts += 1;
          if (attempts === 1) throw new DeskApiError(409, "stale rev");
          expect(cmd.Rev).toBe(55);
          return { rev: 56, lease_fingerprint: "fp-56" };
        },
        fetchRevision: async () => {
          revFetches += 1;
          return 55;
        },
      });
    } catch (err) {
      caught = err;
    }
    expect(caught).toBeInstanceOf(HoldEditorLaunchError);

    expect(attempts).toBe(2);
    expect(revFetches).toBe(1);
    expect(isRunHeld(2196)).toBe(true);
    expect(getRunHoldState(2196)?.leaseFingerprint).toBe("fp-56");
  });

  it("releases hold via hold_release and records human_direct checkpoint and changed files", async () => {
    applyHoldLeaseSSEEvent({
      kind: "policy_lease_invalidated",
      run: 2196,
      task: "VRN-1223",
      part: "R3",
      lease_fingerprint: "fp-before",
      reason: "hold_active",
    });
    expect(isRunHeld(2196)).toBe(true);

    const out = await releaseRunHold({
      taskCode: "VRN-1223",
      part: "R3",
      runId: 2196,
      currentRev: 60,
      executeAction: async (cmd) => {
        expect(cmd.Action).toBe("hold_release");
        expect(cmd.Run).toBe(2196);
        return {
          rev: 61,
          tree_sha: "deadbeef1234567",
          changed_files: ["web/src/features/desk/sheets/diff-sheet.tsx"],
          lease_fingerprint: "fp-after",
          a0_invalidated: true,
        };
      },
      fetchRevision: async () => 60,
    });

    expect(out.holdActive).toBe(false);
    expect(out.rev).toBe(61);
    expect(out.checkpointTreeSha).toBe("deadbeef1234567");
    expect(out.changedFiles).toEqual(["web/src/features/desk/sheets/diff-sheet.tsx"]);
    expect(out.a0Invalidated).toBe(true);
    expect(isRunHeld(2196)).toBe(false);
    expect(getRunHoldState(2196)?.lastReleasedTreeSha).toBe("deadbeef1234567");
  });

  it("synchronizes run hold store on policy_lease_invalidated SSE transitions", () => {
    expect(
      applyHoldLeaseSSEEvent({
        kind: "policy_lease_invalidated",
        run: 99,
        task: "VRN-1223",
        part: "R3",
        lease_fingerprint: "fp-1",
        reason: "hold_active",
      }),
    ).toBe(true);
    expect(isRunHeld(99)).toBe(true);
    expect(getRunHoldState(99)?.leaseFingerprint).toBe("fp-1");

    expect(
      applyHoldLeaseSSEEvent({
        kind: "policy_lease_invalidated",
        run: 99,
        lease_fingerprint: "fp-2",
        reason: "hold_released",
      }),
    ).toBe(true);
    expect(isRunHeld(99)).toBe(false);
    expect(getRunHoldState(99)?.leaseFingerprint).toBe("fp-2");

    expect(
      applyHoldLeaseSSEEvent({
        kind: "policy_lease_invalidated",
        run: 99,
        reason: "run_inactive",
      }),
    ).toBe(true);
    expect(getRunHoldState(99)).toBeUndefined();
  });
});
