import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  consumePendingCoordinatorTab,
  getCoordinatorLiveMode,
  setCoordinatorLiveMode,
  setPendingCoordinatorWorkspaceTab,
  subscribeCoordinatorLiveMode,
} from "../src/features/coordinator/coordinator-events";
import {
  coordinatorUIStore,
  useCoordinatorUIStore,
} from "../src/features/coordinator/ui-store";
import {
  getChiefUnreadCount,
  incrementChiefUnread,
  markChiefRead,
  subscribeChiefUnread,
} from "../src/features/coordinator/use-chief-coordinator";
import {
  getHoveredLinkSheet,
  hoverLinkStore,
  setHoveredLinkSheet,
  subscribeHoveredLinkSheet,
  useHoveredLinkSheet,
  useHoverLinkStore,
} from "../src/lib/hover-link-store";

afterEach(() => {
  hoverLinkStore.getState().reset();
  coordinatorUIStore.getState().reset();
});

describe("hoverLinkStore (zustand)", () => {
  it("updates hoveredSheetId via direct and functional updaters and ignores identical values", () => {
    expect(getHoveredLinkSheet()).toBeNull();
    expect(hoverLinkStore.getState().hoveredSheetId).toBeNull();

    const received: Array<string | null> = [];
    const unsubscribe = subscribeHoveredLinkSheet((id) => received.push(id));

    setHoveredLinkSheet("task:VRN-449");
    expect(getHoveredLinkSheet()).toBe("task:VRN-449");
    expect(received).toEqual(["task:VRN-449"]);

    // No-op on identical value
    setHoveredLinkSheet("task:VRN-449");
    setHoveredLinkSheet((cur) => cur);
    expect(received).toEqual(["task:VRN-449"]);

    // Functional update clears only when matching current sheet
    setHoveredLinkSheet((cur) => (cur === "task:VRN-449" ? null : cur));
    expect(getHoveredLinkSheet()).toBeNull();
    expect(received).toEqual(["task:VRN-449", null]);

    // Reset is a no-op when already null
    hoverLinkStore.getState().reset();
    expect(received).toEqual(["task:VRN-449", null]);

    unsubscribe();
    setHoveredLinkSheet("review:874");
    expect(received).toEqual(["task:VRN-449", null]);
  });

  it("supports selective subscriptions that skip unrelated sheet transitions", () => {
    const targetActiveEvents: boolean[] = [];
    const unsubscribe = hoverLinkStore.subscribe(
      (state) => state.hoveredSheetId === "sheet-a",
      (isActive) => targetActiveEvents.push(isActive),
    );

    setHoveredLinkSheet("sheet-b");
    setHoveredLinkSheet("sheet-c");
    expect(targetActiveEvents).toEqual([]);

    setHoveredLinkSheet("sheet-a");
    expect(targetActiveEvents).toEqual([true]);

    setHoveredLinkSheet("sheet-a");
    expect(targetActiveEvents).toEqual([true]);

    setHoveredLinkSheet("sheet-b");
    expect(targetActiveEvents).toEqual([true, false]);

    unsubscribe();
  });

  it("exposes React hooks compatible with SSR initial snapshot", () => {
    function Probe() {
      const hovered = useHoveredLinkSheet();
      const isTarget = useHoverLinkStore(
        (state) => state.hoveredSheetId === "sheet-a",
      );
      return React.createElement(
        "span",
        null,
        `${String(hovered)}:${String(isTarget)}`,
      );
    }

    const html = renderToStaticMarkup(React.createElement(Probe));
    expect(html).toBe("<span>null:false</span>");
  });
});

describe("coordinatorUIStore (zustand)", () => {
  it("manages liveMode with backwards-compatible exports and no-op deduplication", () => {
    expect(getCoordinatorLiveMode()).toBe(true);

    let liveCalls = 0;
    const unsubscribe = subscribeCoordinatorLiveMode(() => {
      liveCalls += 1;
    });

    setCoordinatorLiveMode(true);
    expect(liveCalls).toBe(0);

    setCoordinatorLiveMode(false);
    expect(getCoordinatorLiveMode()).toBe(false);
    expect(coordinatorUIStore.getState().liveMode).toBe(false);
    expect(liveCalls).toBe(1);

    setCoordinatorLiveMode(false);
    expect(liveCalls).toBe(1);

    coordinatorUIStore.getState().setLiveMode(true);
    expect(getCoordinatorLiveMode()).toBe(true);
    expect(liveCalls).toBe(2);

    unsubscribe();
    setCoordinatorLiveMode(false);
    expect(liveCalls).toBe(2);
  });

  it("manages chiefUnreadCount via store and backwards-compatible chief helpers", () => {
    markChiefRead();
    expect(getChiefUnreadCount()).toBe(0);

    let unreadCalls = 0;
    const unsubscribe = subscribeChiefUnread(() => {
      unreadCalls += 1;
    });

    // markChiefRead / zero delta / NaN are no-ops when count is unchanged
    markChiefRead();
    incrementChiefUnread(0);
    incrementChiefUnread(Number.NaN);
    expect(unreadCalls).toBe(0);

    incrementChiefUnread();
    expect(getChiefUnreadCount()).toBe(1);
    expect(unreadCalls).toBe(1);

    incrementChiefUnread(3);
    expect(getChiefUnreadCount()).toBe(4);
    expect(unreadCalls).toBe(2);

    // Negative deltas clamp at 0
    incrementChiefUnread(-10);
    expect(getChiefUnreadCount()).toBe(0);
    expect(unreadCalls).toBe(3);

    // Already 0 -> no notification
    incrementChiefUnread(-2);
    expect(unreadCalls).toBe(3);

    incrementChiefUnread(2);
    markChiefRead();
    expect(getChiefUnreadCount()).toBe(0);
    expect(unreadCalls).toBe(5);

    unsubscribe();
  });

  it("manages autonomy and pendingTab with strict cross-slice subscriber isolation", () => {
    let liveNotifications = 0;
    let unreadNotifications = 0;
    const autonomyHistory: Array<string | null> = [];

    const unsubLive = subscribeCoordinatorLiveMode(() => {
      liveNotifications += 1;
    });
    const unsubUnread = subscribeChiefUnread(() => {
      unreadNotifications += 1;
    });
    const unsubAutonomy = coordinatorUIStore.subscribe(
      (state) => state.autonomy,
      (mode) => autonomyHistory.push(mode),
    );

    // Updating autonomy does not wake liveMode or chiefUnread subscribers
    coordinatorUIStore.getState().setAutonomy("semi_auto");
    coordinatorUIStore.getState().setAutonomy("semi_auto");
    coordinatorUIStore.getState().setAutonomy("green_autopilot");
    expect(autonomyHistory).toEqual(["semi_auto", "green_autopilot"]);
    expect(liveNotifications).toBe(0);
    expect(unreadNotifications).toBe(0);

    // Updating unread does not wake liveMode or autonomy subscribers
    incrementChiefUnread(2);
    expect(unreadNotifications).toBe(1);
    expect(liveNotifications).toBe(0);
    expect(autonomyHistory).toEqual(["semi_auto", "green_autopilot"]);

    // Pending tab set & consume does not wake unrelated slices
    setPendingCoordinatorWorkspaceTab("intake");
    expect(coordinatorUIStore.getState().pendingTab).toBe("intake");
    expect(consumePendingCoordinatorTab()).toBe("intake");
    expect(consumePendingCoordinatorTab()).toBeNull();
    expect(liveNotifications).toBe(0);
    expect(unreadNotifications).toBe(1);

    // Reset restores all slices to initial defaults
    setCoordinatorLiveMode(false);
    expect(liveNotifications).toBe(1);
    coordinatorUIStore.getState().reset();
    expect(coordinatorUIStore.getState().liveMode).toBe(true);
    expect(coordinatorUIStore.getState().autonomy).toBeNull();
    expect(coordinatorUIStore.getState().chiefUnreadCount).toBe(0);
    expect(coordinatorUIStore.getState().pendingTab).toBeNull();
    expect(liveNotifications).toBe(2);
    expect(unreadNotifications).toBe(2);
    expect(autonomyHistory).toEqual(["semi_auto", "green_autopilot", null]);

    unsubLive();
    unsubUnread();
    unsubAutonomy();
  });

  it("renders React components selectively with useCoordinatorUIStore", () => {
    function CoordinatorProbe() {
      const live = useCoordinatorUIStore((state) => state.liveMode);
      const unread = useCoordinatorUIStore((state) => state.chiefUnreadCount);
      const autonomy = useCoordinatorUIStore((state) => state.autonomy);
      return React.createElement(
        "div",
        null,
        `${String(live)}|${unread}|${String(autonomy)}`,
      );
    }

    const html = renderToStaticMarkup(React.createElement(CoordinatorProbe));
    expect(html).toBe("<div>true|0|null</div>");
  });
});
