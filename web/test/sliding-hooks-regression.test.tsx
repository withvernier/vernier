import { describe, expect, it } from "bun:test";
import { QueryClient } from "@tanstack/react-query";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetStateQueryKey } from "@/api/generated/desk";
import type { StateSnapshot } from "@/api/generated/model";
import type { DeskSheet } from "@/features/desk/sliding/desk-sheets";
import { beginSpineDrag, type SpineDragSession } from "@/features/desk/sliding/desk-spine-drag";
import { useDeskConnections } from "@/features/desk/sliding/use-desk-connections";
import { useDeskPointer } from "@/features/desk/sliding/use-desk-pointer";
import { useDeskThread } from "@/features/desk/sliding/use-desk-thread";
import { useDeskClaims } from "@/features/desk/sliding/use-desk-claims";
import { useDeskKeyboardShortcuts } from "@/features/desk/sliding/use-desk-controls";
import { useDeskQuarantine } from "@/features/desk/sliding/use-desk-quarantine";
import { observeTuckedSheetClips } from "@/features/desk/sliding/use-desk-track";
import { buildRealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";

function record<TArgs extends unknown[], TResult>(fn: (...args: TArgs) => TResult) {
  const calls: TArgs[] = [];
  return Object.assign((...args: TArgs) => {
    calls.push(args);
    return fn(...args);
  }, { calls });
}

function setTemporaryGlobal(name: string, value: unknown) {
  const descriptor = Object.getOwnPropertyDescriptor(globalThis, name);
  Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  return () => {
    if (descriptor) Object.defineProperty(globalThis, name, descriptor);
    else Reflect.deleteProperty(globalThis, name);
  };
}

function fakeDeskBrowser() {
  const events = new EventTarget();
  const frames = new Map<number, FrameRequestCallback>();
  const timers = new Map<number, () => void>();
  let seq = 0;
  let dialogOpen = false;
  const style = { cursor: "", userSelect: "" };
  const request = (fn: FrameRequestCallback) => {
    frames.set(++seq, fn);
    return seq;
  };
  const cancel = (id: number) => { frames.delete(id); };
  const restore = [
    setTemporaryGlobal("IS_REACT_ACT_ENVIRONMENT", true),
    setTemporaryGlobal("window", Object.assign(events, {
      HTMLIFrameElement: class {},
      requestAnimationFrame: request,
      cancelAnimationFrame: cancel,
      setTimeout: (fn: () => void) => {
        timers.set(++seq, fn);
        return seq;
      },
      clearTimeout: (id: number) => { timers.delete(id); },
      getSelection: () => null,
    })),
    setTemporaryGlobal("document", Object.assign(new EventTarget(), {
      nodeType: 9, defaultView: events, body: { style }, querySelector: () => dialogOpen ? {} : null,
    })),
    setTemporaryGlobal("requestAnimationFrame", request),
    setTemporaryGlobal("cancelAnimationFrame", cancel),
  ];
  return {
    style,
    frames,
    timers,
    close: () => restore.reverse().forEach((fn) => fn()),
    openDialog: () => { dialogOpen = true; },
    closeDialog: () => { dialogOpen = false; },
    emit: (type: string, fields: Record<string, unknown> = {}) => {
      const event = Object.assign(new Event(type, { cancelable: true }), fields);
      events.dispatchEvent(event);
      return event;
    },
    flushFrames: () => {
      const batch = [...frames.values()];
      frames.clear();
      for (const fn of batch) fn(performance.now());
    },
  };
}

function entity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "task-1", code: "VRN-1", number: 1, title: "Test task", kind: "work", level: "L2",
    risk: "low", riskReason: "", origin: "internal", isPending: true, state: "needs_plan",
    unread: false, time: "", author: "", summary: "", branch: "", parentTaskId: null,
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [], inputChecks: [],
    history: [], letters: [], timeline: [], markdownBody: "", hasConversation: false, hasDiff: false,
    ...overrides,
  };
}

function captureHook<T>(run: () => T): T {
  let value: T | undefined;
  function Probe() {
    value = run();
    return null;
  }
  renderToStaticMarkup(<Probe />);
  if (value === undefined) throw new Error("Hook did not return");
  return value;
}

function dragHarness() {
  const sheets: DeskSheet[] = [{ id: "a", kind: "stream" }, { id: "b", kind: "knowledge" }];
  const capture = {
    hasPointerCapture: record(() => true),
    setPointerCapture: record((_id: number) => {}),
    releasePointerCapture: record((_id: number) => {}),
  };
  const start = {
    button: 0, currentTarget: capture, pointerId: 7, clientX: 100,
    preventDefault: record(() => {}), stopPropagation: record(() => {}),
  } as unknown as React.PointerEvent;
  const controls = {
    sheetsLatestRef: { current: sheets },
    sheetRefs: { current: new Map([
      ["a", { getBoundingClientRect: () => ({ left: 0, right: 320, width: 320 }) } as HTMLElement],
      ["b", { getBoundingClientRect: () => ({ left: 360, right: 680, width: 320 }) } as HTMLElement],
    ]) },
    trackRef: { current: null },
    flowSyncRef: { current: record((_duration?: number) => {}) },
    activeInteractionCleanupRef: { current: null },
    didDragSpineRef: { current: false },
    settlingTimerRef: { current: null },
    setDraggingSheet: record((_drag: SpineDragSession | null) => {}),
    setSettlingSheetId: record((_id: string | null) => {}),
    clearPeek: record(() => {}),
    onReorderSheet: record((_from: number, _to: number) => {}),
  } satisfies Parameters<typeof beginSpineDrag>[2];
  return { start, controls, capture };
}

describe("Sliding Desk gestures and subscriptions", () => {
  it("uses the current flow callback throughout resize and detaches on cancellation", () => {
    const browser = fakeDeskBrowser();
    try {
      const sheet: DeskSheet = { id: "a", kind: "stream" };
      const pointer = captureHook(() => useDeskPointer({ sheets: [sheet], onReorderSheet: () => {} }));
      const first = record((_duration?: number) => {});
      const second = record((_duration?: number) => {});
      pointer.flowSyncRef.current = first;
      pointer.startResize(dragHarness().start, sheet);
      browser.emit("pointermove", { clientX: 180 });
      pointer.flowSyncRef.current = second;
      browser.emit("pointermove", { clientX: 230 });
      browser.emit("pointercancel");
      browser.emit("pointermove", { clientX: 310 });
      expect(first.calls).toEqual([[80]]);
      expect(second.calls).toEqual([[80], [180]]);
      expect(browser.style).toEqual({ cursor: "", userSelect: "" });
    } finally {
      browser.close();
    }
  });

  it("keeps a short pointer move as a click and removes drag listeners on pointerup", () => {
    const browser = fakeDeskBrowser();
    try {
      const { start, controls, capture } = dragHarness();
      beginSpineDrag(start, "a", controls);
      browser.emit("pointermove", { clientX: 104 });
      browser.emit("pointerup");
      browser.emit("pointermove", { clientX: 500 });
      expect(controls.didDragSpineRef.current).toBe(false);
      expect(capture.setPointerCapture.calls).toHaveLength(0);
      expect(controls.onReorderSheet.calls).toHaveLength(0);
      expect(controls.activeInteractionCleanupRef.current).toBeNull();
      expect(browser.frames.size).toBe(0);
    } finally {
      browser.close();
    }
  });

  it("lifts, previews and swaps a sheet, then releases capture and animation on Escape", () => {
    const browser = fakeDeskBrowser();
    try {
      const { start, controls, capture } = dragHarness();
      beginSpineDrag(start, "a", controls);
      browser.emit("pointermove", { clientX: 125 });
      expect(browser.style.cursor).toBe("grabbing");
      expect(capture.setPointerCapture.calls).toEqual([[7]]);
      expect(controls.setDraggingSheet.calls.at(-1)?.[0]).toEqual({
        id: "a", dx: 25, previewNeighborId: "b", previewNudgeX: -25 * 0.14,
      });
      browser.emit("pointermove", { clientX: 300 });
      expect(controls.onReorderSheet.calls).toEqual([[0, 1]]);
      browser.emit("keydown", { key: "Escape" });
      browser.emit("pointermove", { clientX: 600 });
      expect(capture.releasePointerCapture.calls).toEqual([[7]]);
      expect(browser.style).toEqual({ cursor: "", userSelect: "" });
      expect(controls.onReorderSheet.calls).toHaveLength(1);
      expect(controls.setSettlingSheetId.calls).toEqual([["a"]]);
      browser.flushFrames();
      expect(controls.didDragSpineRef.current).toBe(false);
      expect(browser.frames.size).toBe(0);
    } finally {
      browser.close();
    }
  });

  it("respects Exposé and dialog navigation precedence and unsubscribes", () => {
    const browser = fakeDeskBrowser();
    try {
      const task = entity();
      const sheets: DeskSheet[] = [{ id: "home", kind: "stream" }, { id: "task", kind: "entity", code: task.code }];
      const focus = record((_id: string) => {});
      const expose = record((_open: boolean) => {});
      const openEntity = record((_code: string) => {});
      const root = createRoot({
        nodeType: 1, tagName: "DIV", ownerDocument: document, addEventListener() {},
      } as unknown as Element);
      function Probe({ mode }: { mode: "expose" | "graph" | null }) {
        useDeskKeyboardShortcuts({
          entities: [task], sheets, focusedEntity: task, focusedSheet: sheets[0], overlayOpen: mode !== null,
          overlayMode: mode, onFocusSheet: focus, onExposeChange: expose, onOpenEntitySheet: openEntity,
          onCloseSheet: () => {}, onStackDiffSheet: () => {}, onStackSpecSheet: () => {},
          unfoldSheet: () => {}, openComposerFor: () => {}, requestApprove: () => {}, setReturnTargetCode: () => {},
        });
        return null;
      }
      const press = (key: string, code: string, ctrlKey = false) => {
        const event = Object.assign(new Event("keydown", { cancelable: true }), { key, code, ctrlKey });
        document.dispatchEvent(event);
        return event.defaultPrevented;
      };
      React.act(() => root.render(<Probe mode="expose" />));
      expect(press("j", "KeyJ")).toBe(false);
      expect(openEntity.calls).toHaveLength(0);
      expect(press("2", "Digit2")).toBe(true);
      expect(expose.calls).toEqual([[false]]);
      expect(focus.calls).toEqual([["task"]]);
      browser.openDialog();
      expect(press("1", "Digit1")).toBe(false);
      browser.closeDialog();
      React.act(() => root.render(<Probe mode="graph" />));
      expect(press("2", "Digit2")).toBe(false);
      React.act(() => root.render(<Probe mode={null} />));
      expect(press("л", "KeyK", true)).toBe(false);
      expect(press("о", "KeyJ")).toBe(true);
      expect(openEntity.calls).toEqual([[task.code]]);
      expect(press("ъ", "BracketRight")).toBe(true);
      expect(focus.calls).toEqual([["task"], ["task"]]);
      React.act(() => root.unmount());
      expect(press("2", "Digit2")).toBe(false);
      expect(press("j", "KeyJ")).toBe(false);
      expect(focus.calls).toHaveLength(2);
      expect(openEntity.calls).toHaveLength(1);
    } finally {
      browser.close();
    }
  });

  it("cancels the clipping frame and removes the scroll and resize subscriptions", () => {
    const browser = fakeDeskBrowser();
    try {
      const track = Object.assign(new EventTarget(), { scrollWidth: 900, clientWidth: 640, scrollLeft: 0 });
      const fadeShell = { dataset: { fadeRight: "" } };
      const close = observeTuckedSheetClips({
        sheets: [],
        trackRef: { current: track as unknown as HTMLDivElement },
        sheetRefs: { current: new Map() },
        fadeShellRef: { current: fadeShell as unknown as HTMLDivElement },
      });
      expect(browser.frames.size).toBe(1);
      browser.flushFrames();
      expect(fadeShell.dataset.fadeRight).toBe("true");
      close?.();
      track.dispatchEvent(new Event("scroll"));
      browser.emit("resize");
      expect(browser.frames.size).toBe(0);
    } finally {
      browser.close();
    }
  });
});

describe("Sliding Desk claim and quarantine actions", () => {
  it("writes the draft after creating the claim and invalidates the cache after both", async () => {
    const commands: Array<{ url: string; body: Record<string, unknown> }> = [];
    const invalidate = record(async () => { expect(commands).toHaveLength(2); });
    const restore = setTemporaryGlobal("fetch", async (url: string, request: RequestInit) => {
      commands.push({ url, body: JSON.parse(String(request.body)) });
      return Response.json({ id: "claim-new" });
    });
    try {
      const task = entity();
      const addRemark = record((_code: string, _quote: string, _note: string) => {});
      const hook = captureHook(() => useDeskClaims({
        realityGraph: buildRealityGraph({ entities: [], docs: [] }), isLive: true,
        onStackDiffSheet: () => {}, onRefresh: () => {}, addTextRemark: addRemark,
        handleOpenDiscrepancy: () => {}, invalidateClaimsCache: invalidate,
      }));
      await hook.handleUseInPlan(task, "Evidence", "openspec", 27);
      expect(addRemark.calls).toEqual([["VRN-1", "Evidence", "[OpenSpec] Черновик с источником (VRN-1)"]]);
      expect(commands.map(({ url }) => url)).toEqual(["/api/claims", "/api/claims/claim-new/draft"]);
      const { statement, origin_message_id, scope } = commands[0].body;
      expect({ statement, origin_message_id, scope }).toEqual({
        statement: "Evidence", origin_message_id: 27, scope: { task_ids: ["VRN-1"] },
      });
      expect(commands[1].body.target).toBe("openspec");
      expect(invalidate.calls).toHaveLength(1);
    } finally {
      restore();
    }
  });

  it("routes quarantine linking through the selected task and current snapshot revision", async () => {
    const queryClient = new QueryClient();
    queryClient.setQueryData(getGetStateQueryKey(), { data: { rev: 18 } } as StateSnapshot);
    const task = entity();
    const refresh = record(() => {});
    const fetch = record(async (_url: string, _request: RequestInit) => Response.json({}));
    const restore = setTemporaryGlobal("fetch", fetch);
    try {
      const hook = captureHook(() => useDeskQuarantine({
        entities: [task], isLive: true, queryClient, onRefresh: refresh,
      }));
      await hook.handleQuarantineAction(entity({ liveRef: { letterId: 71 } }), "link", "vrn-1");
      expect(fetch.calls).toHaveLength(1);
      const [url, request] = fetch.calls[0];
      expect(url).toBe("/api/action");
      const { Action, ID, Rev, Task } = JSON.parse(String(request.body));
      expect({ Action, ID, Rev, Task }).toEqual({ Action: "link", ID: 71, Rev: 18, Task: "vrn-1" });
      expect(refresh.calls).toHaveLength(1);
    } finally {
      restore();
      queryClient.clear();
    }
  });
});

describe("Sliding Desk connection routing and local drafts", () => {
  it("uses the current sheet as the insertion point for a quick entry card", () => {
    const sheets: DeskSheet[] = [{ id: "stream", kind: "stream" }];
    const task = entity();
    const entities = [task];
    const stack = record((_code: string, _after?: string) => {});
    const hook = captureHook(() => useDeskConnections({
      entities, sheets, docs: [],
      realityGraph: buildRealityGraph({ entities, docs: [] }),
      onFocusSheet: () => {}, onStackEntitySheet: stack, onStackDiffSheet: () => {},
      onStackSpecSheet: () => {}, onStackDocSheet: () => {}, onStackC4Sheet: () => {},
      collapsedIds: new Set(), peekSpine: null, unfoldSheet: () => {}, focusedSheet: sheets[0],
    }));
    expect(hook.ghostContext.hasGraphAnchor).toBe(false);
    expect(hook.ghostContext.items[0].targetId).toBe("entity:VRN-1");
    hook.ghostContext.items[0].onOpen();
    expect(stack.calls).toEqual([["VRN-1", "stream"]]);
  });

  it("persists functional reply-draft updates and removes emptied drafts", () => {
    const queryClient = new QueryClient();
    const values = new Map<string, string>();
    const restore = setTemporaryGlobal("sessionStorage", {
      setItem: (key: string, value: string) => { values.set(key, value); },
      removeItem: (key: string) => { values.delete(key); },
    });
    try {
      let drafts = { "VRN-1": "original" };
      const hook = captureHook(() => useDeskThread({
        projectKey: "test-project", isMutating: false, remarksByCode: {},
        entities: [], sheets: [], focusedSheetId: "",
        onStackEntitySheet: () => {}, onStackDiffSheet: () => {}, onStackSpecSheet: () => {},
        onStackDocSheet: () => {}, onDecide: () => {}, queryClient,
        setComposerSheetId: () => {}, setRemarksSheetId: () => {}, setApproveConfirmTarget: () => {},
        setReplyTargetId: () => {}, setReplyDrafts: (update) => {
          drafts = (typeof update === "function" ? update(drafts) : update) as typeof drafts;
        },
        setRemarksByCode: () => {}, isCleanupWorktree: () => false, composerRef: { current: null },
      }));
      hook.setReplyTextFor("VRN-1", (prev) => prev + " reply");
      expect([...values.values()]).toEqual([JSON.stringify({ "VRN-1": "original reply" })]);
      hook.setReplyTextFor("VRN-1", " ");
      expect(values.size).toBe(0);
    } finally {
      restore();
      queryClient.clear();
    }
  });
});
