import { overrideGlobals, withWindow } from "./with-window";
import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  DEFAULT_WORKSPACE_PROJECT_KEY,
  TRAIL_TTL_MS,
  loadActiveSpace,
  loadChiefChatDraft,
  loadPersistedTrails,
  loadStreamFilters,
  loadWorkspaceRecovery,
  normalizeProjectKey,
  overlayToPersistedSpace,
  patchWorkspaceRecovery,
  persistedSpaceToOverlay,
  sanitizePersistedSpace,
  sanitizeStreamFilters,
  saveActiveSpace,
  saveChiefChatDraft,
  savePersistedTrails,
  saveStreamFilters,
  saveWorkspaceRecovery,
  workspaceStorageKey,
  type PersistedSpace,
  type PersistedStreamFilters,
} from "@/app/trail-storage";
import {
  computeInsertedSheetState,
  computePrimaryEntitySwitch,
  useDeskNavigation,
} from "@/app/use-desk-navigation";
import { resolveFallbackSheets, resolveInitialDeepLink } from "@/app/use-desk-trail";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";

class MemoryStorage implements Storage {
  private map = new Map<string, string>();

  get length(): number {
    return this.map.size;
  }

  clear(): void {
    this.map.clear();
  }

  getItem(key: string): string | null {
    return this.map.has(key) ? this.map.get(key)! : null;
  }

  key(index: number): string | null {
    return Array.from(this.map.keys())[index] ?? null;
  }

  removeItem(key: string): void {
    this.map.delete(key);
  }

  setItem(key: string, value: string): void {
    this.map.set(key, String(value));
  }
}

let restoreLocalStorage: (() => void) | null = null;

function installMockStorage(storage: Storage = new MemoryStorage()) {
  restoreLocalStorage?.();
  restoreLocalStorage = overrideGlobals({ localStorage: storage });
  return storage;
}

function makeEntity(code: string, isPending = false): StreamEntity {
  const num = Number(code.replace(/\D/g, "")) || 1;
  return {
    id: code,
    code,
    number: num,
    title: `Task ${code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending,
    state: "in_progress",
    unread: false,
    time: "now",
    author: "Agent",
    summary: "",
    branch: `feat/${code.toLowerCase()}`,
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
  };
}

describe("VRN-390 R2: workspace recovery persistence & reload hydration", () => {
  beforeEach(() => {
    installMockStorage();
  });

  afterEach(() => {
    restoreLocalStorage?.();
    restoreLocalStorage = null;
  });

  it("persists and restores open sheets, active Штаб space/tab, stream filters, and Chief chat draft per project key", () => {
    const now = 1_700_000_000_000;
    const sheetsA: DeskSheet[] = [
      { id: "entity:VRN-390", kind: "entity", code: "VRN-390" },
      { id: "diff:VRN-390", kind: "diff", code: "VRN-390", fromSheetId: "entity:VRN-390" },
    ];
    const sheetsB: DeskSheet[] = [
      { id: "entity:VRN-101", kind: "entity", code: "VRN-101" },
    ];

    saveWorkspaceRecovery(
      "live",
      {
        activeRoot: "VRN-390",
        trails: {
          "VRN-390": {
            sheets: sheetsA,
            focusedId: "diff:VRN-390",
            updatedAt: now,
            lastSeenRev: 42,
            hasStream: true,
          },
        },
        activeSpace: { kind: "coordinator", tab: "runners" },
        coordinatorTab: "runners",
        streamFilters: {
          scope: "pending",
          query: "recovery",
          levels: ["L2", "L4"],
          risks: ["high"],
        },
        chiefChatDraft: "Продолжить волну после перезапуска\nПроверить R2",
      },
      "Vernier",
      now,
    );

    saveWorkspaceRecovery(
      "live",
      {
        activeRoot: "VRN-101",
        trails: {
          "VRN-101": {
            sheets: sheetsB,
            focusedId: "entity:VRN-101",
            updatedAt: now,
            lastSeenRev: 7,
            hasStream: false,
          },
        },
        activeSpace: { kind: "knowledge", tab: "zones" },
        coordinatorTab: "dispatches",
        streamFilters: { scope: "all", query: "api", levels: ["L1"], risks: ["low"] },
        chiefChatDraft: "Черновик второго проекта",
      },
      "acme-core-api",
      now,
    );

    expect(normalizeProjectKey("  Vernier  ")).toBe("vernier");
    expect(workspaceStorageKey("live", "Vernier")).toBe("vrn-next-ui-workspace-v1:live:vernier");

    const restoredA = loadWorkspaceRecovery("live", "vernier", now + 1000);
    expect(restoredA.activeRoot).toBe("VRN-390");
    expect(restoredA.trails["VRN-390"].sheets).toEqual(sheetsA);
    expect(restoredA.trails["VRN-390"].focusedId).toBe("diff:VRN-390");
    expect(restoredA.trails["VRN-390"].hasStream).toBe(true);
    expect(restoredA.activeSpace).toEqual({ kind: "coordinator", tab: "runners" });
    expect(restoredA.coordinatorTab).toBe("runners");
    expect(restoredA.streamFilters).toEqual({
      scope: "pending",
      query: "recovery",
      levels: ["L2", "L4"],
      risks: ["high"],
    });
    expect(restoredA.chiefChatDraft).toBe("Продолжить волну после перезапуска\nПроверить R2");

    // Project B and demo mode remain strictly isolated
    const restoredB = loadWorkspaceRecovery("live", "acme-core-api", now + 1000);
    expect(restoredB.activeRoot).toBe("VRN-101");
    expect(restoredB.trails["VRN-101"].hasStream).toBe(false);
    expect(restoredB.activeSpace).toEqual({ kind: "knowledge", tab: "zones" });
    expect(restoredB.chiefChatDraft).toBe("Черновик второго проекта");

    const restoredDemo = loadWorkspaceRecovery("demo", "vernier", now + 1000);
    expect(restoredDemo.activeRoot).toBeNull();
    expect(restoredDemo.chiefChatDraft).toBe("");
    expect(restoredDemo.activeSpace).toEqual({ kind: "desk" });
  });

  it("preserves space, filters, and Chief chat draft when updating trails or patching subsets", () => {
    const now = 1_700_000_000_000;
    saveActiveSpace("live", { kind: "coordinator", tab: "runners" }, "vernier", now);
    saveStreamFilters("live", { scope: "pending", query: "VRN-390", levels: ["L3"] }, "vernier", now);
    saveChiefChatDraft("live", "Неотправленный промпт Шефу", "vernier", now);

    // Updating trails must NOT clobber activeSpace, streamFilters, or chiefChatDraft
    savePersistedTrails(
      "live",
      {
        activeRoot: "VRN-390",
        trails: {
          "VRN-390": {
            sheets: [{ id: "entity:VRN-390", kind: "entity", code: "VRN-390" }],
            focusedId: "entity:VRN-390",
            updatedAt: now,
            lastSeenRev: 12,
          },
        },
      },
      now + 50,
      "vernier",
    );

    expect(loadActiveSpace("live", "vernier", now + 100)).toEqual({
      kind: "coordinator",
      tab: "runners",
    });
    expect(loadStreamFilters("live", "vernier", now + 100)).toEqual({
      scope: "pending",
      query: "VRN-390",
      levels: ["L3"],
      risks: [],
    });
    expect(loadChiefChatDraft("live", "vernier", now + 100)).toBe("Неотправленный промпт Шефу");

    // Partial filter patch keeps existing fields intact
    patchWorkspaceRecovery("live", { streamFilters: { risks: ["medium", "high"] } }, "vernier", now + 150);
    expect(loadStreamFilters("live", "vernier", now + 200)).toEqual({
      scope: "pending",
      query: "VRN-390",
      levels: ["L3"],
      risks: ["medium", "high"],
    });

    // Clearing draft persists empty string cleanly
    saveChiefChatDraft("live", "", "vernier", now + 250);
    expect(loadChiefChatDraft("live", "vernier", now + 300)).toBe("");
  });

  it("migrates legacy trails for default project without leaking to named projects, and handles TTL/corruption", () => {
    const now = 1_700_000_000_000;
    const legacyEntity: DeskSheet = { id: "entity:VRN-310", kind: "entity", code: "VRN-310" };
    localStorage.setItem(
      "vrn-next-ui-trails-v1:live",
      JSON.stringify({
        activeRoot: "VRN-310",
        trails: {
          "VRN-310": { sheets: [legacyEntity], focusedId: "entity:VRN-310", updatedAt: now, lastSeenRev: 9 },
        },
      }),
    );

    const migrated = loadPersistedTrails("live", now + 500, DEFAULT_WORKSPACE_PROJECT_KEY);
    expect(migrated.activeRoot).toBe("VRN-310");
    expect(migrated.trails["VRN-310"].sheets).toEqual([legacyEntity]);

    // Named project does NOT inherit unrelated legacy default data
    expect(loadPersistedTrails("live", now + 500, "other-repo").activeRoot).toBeNull();

    // Expired snapshot (> TRAIL_TTL_MS) resets cleanly
    saveChiefChatDraft("live", "Старый черновик", "expiring", now);
    const afterTtl = loadWorkspaceRecovery("live", "expiring", now + TRAIL_TTL_MS + 10);
    expect(afterTtl.chiefChatDraft).toBe("");
    expect(afterTtl.activeSpace).toEqual({ kind: "desk" });

    // Corrupted JSON falls back gracefully without throwing
    localStorage.setItem(workspaceStorageKey("live", "broken"), "{not valid json");
    const recoveredBroken = loadWorkspaceRecovery("live", "broken", now);
    expect(recoveredBroken.activeRoot).toBeNull();
    expect(recoveredBroken.streamFilters).toEqual({
      scope: "active",
      query: "",
      levels: [],
      risks: [],
    });
  });

  it("ignores transient overlays (search, expose) and sanitizes invalid space/filter inputs", () => {
    expect(overlayToPersistedSpace({ kind: "search" })).toBeNull();
    expect(overlayToPersistedSpace({ kind: "expose" })).toBeNull();
    expect(overlayToPersistedSpace({ kind: "coordinator" }, "runners")).toEqual({
      kind: "coordinator",
      tab: "runners",
    });
    expect(overlayToPersistedSpace({ kind: "today" })).toEqual({ kind: "today" });
    expect(overlayToPersistedSpace(null)).toEqual({ kind: "desk" });

    expect(persistedSpaceToOverlay({ kind: "desk" })).toBeNull();
    expect(persistedSpaceToOverlay({ kind: "today" })).toEqual({ kind: "today" });
    expect(persistedSpaceToOverlay({ kind: "coordinator", tab: "runners" })).toEqual({
      kind: "coordinator",
      tab: "runners",
    });
    expect(persistedSpaceToOverlay({ kind: "knowledge", tab: "search" })).toEqual({
      kind: "knowledge",
      tab: "search",
    });

    const sanitized = saveWorkspaceRecovery(
      "live",
      {
        activeSpace: { kind: "search" } as unknown as PersistedSpace,
        streamFilters: {
          scope: "bogus" as unknown as PersistedStreamFilters["scope"],
          query: "x".repeat(600),
          levels: ["L1", "L9" as never, "L1"],
          risks: ["high", "critical" as never],
        },
        chiefChatDraft: "a".repeat(25_000),
      },
      "sanitized",
    );
    expect(sanitized.activeSpace).toEqual({ kind: "desk" });
    expect(sanitized.streamFilters).toEqual({
      scope: "active",
      query: "x".repeat(500),
      levels: ["L1"],
      risks: ["high"],
    });
    expect(sanitized.chiefChatDraft.length).toBe(20_000);
  });

  it("recovers valid fields independently when stored selections and tabs are malformed", () => {
    expect(sanitizeStreamFilters({
      scope: "pending",
      query: 42,
      levels: ["L3", null, "L1", "L3", {}, "L9"],
      risks: "medium",
    })).toEqual({ scope: "pending", query: "", levels: ["L3", "L1"], risks: [] });
    expect(sanitizeStreamFilters(null)).toEqual({ scope: "active", query: "", levels: [], risks: [] });
    expect(sanitizePersistedSpace({ kind: "knowledge", tab: false }))
      .toEqual({ kind: "knowledge", tab: "catalog" });
    expect(sanitizePersistedSpace({ kind: "coordinator", tab: "  RUNNERS  ", extra: true }))
      .toEqual({ kind: "coordinator", tab: "runners" });
    expect(sanitizePersistedSpace({ kind: "coordinator", tab: "a".repeat(65) }))
      .toStrictEqual({ kind: "coordinator" });
  });

  it("restores saved trail stack and Штаб space on reload even when ?open= matches saved focused sheet", () => {
    const streamSheet: DeskSheet = { id: "stream:root", kind: "stream" };
    const entities = [makeEntity("VRN-390"), makeEntity("VRN-391")];
    const trailsByRoot = {
      "VRN-390": {
        sheets: [
          { id: "entity:VRN-390", kind: "entity", code: "VRN-390" } as DeskSheet,
          { id: "diff:VRN-390", kind: "diff", code: "VRN-390" } as DeskSheet,
        ],
        focusedId: "diff:VRN-390",
        updatedAt: Date.now(),
        lastSeenRev: 10,
        hasStream: true,
      },
      "VRN-391": {
        sheets: [{ id: "entity:VRN-391", kind: "entity", code: "VRN-391" } as DeskSheet],
        focusedId: "entity:VRN-391",
        updatedAt: Date.now(),
        lastSeenRev: 10,
        hasStream: false,
      },
    };

    // Case 1: Reload with self-synced ?open=diff:VRN-390 -> restores full stack AND allows saved Штаб overlay!
    const selfReload = withWindow({ location: { search: "?open=diff:VRN-390", hash: "" } }, () =>
      resolveInitialDeepLink([], entities, "VRN-390", trailsByRoot, streamSheet),
    );
    expect(selfReload.handledSheets?.sheets.map((s) => s.id)).toEqual([
      "stream:root",
      "entity:VRN-390",
      "diff:VRN-390",
    ]);
    expect(selfReload.handledSheets?.focusedId).toBe("diff:VRN-390");
    expect(selfReload.suppressSavedSpace).toBe(false);

    // Case 2: External deep link ?open=entity:VRN-391 -> opens VRN-391 (preserving hasStream:false) and suppresses stale overlay!
    const externalLink = withWindow({ location: { search: "?open=entity:VRN-391", hash: "" } }, () =>
      resolveInitialDeepLink([], entities, "VRN-390", trailsByRoot, streamSheet),
    );
    expect(externalLink.handledSheets?.sheets.map((s) => s.id)).toEqual(["entity:VRN-391"]);
    expect(externalLink.suppressSavedSpace).toBe(true);

    // Case 3: Fallback restoration preserves hasStream=false and focused sheet
    const fallback = resolveFallbackSheets([], entities, "VRN-391", trailsByRoot, streamSheet);
    expect(fallback.sheets.map((s) => s.id)).toEqual(["entity:VRN-391"]);
    expect(fallback.nextFocusedId).toBe("entity:VRN-391");

    // Case 4: Switching primary entities preserves outgoing trail + hasStream flag
    const switched = computePrimaryEntitySwitch({
      code: "VRN-391",
      currentSheets: [
        streamSheet,
        { id: "entity:VRN-390", kind: "entity", code: "VRN-390" },
        { id: "diff:VRN-390", kind: "diff", code: "VRN-390" },
      ],
      currentRoot: "VRN-390",
      focusedId: "diff:VRN-390",
      trails: trailsByRoot,
      entities,
      currentRev: 55,
      nowMs: 1_700_000_000_000,
    });
    expect(switched.nextTrails["VRN-390"].focusedId).toBe("diff:VRN-390");
    expect(switched.nextTrails["VRN-390"].hasStream).toBe(true);
    expect(switched.nextSheets.map((s) => s.id)).toEqual(["entity:VRN-391"]);

    // Case 5: Sheet insertion respects non-evictable anchor cap (6)
    const inserted = computeInsertedSheetState(
      [streamSheet, { id: "entity:VRN-390", kind: "entity", code: "VRN-390" }],
      [],
      { id: "spec:VRN-390", kind: "spec", code: "VRN-390" },
      "entity:VRN-390",
    );
    expect(inserted.sheets.map((s) => s.id)).toEqual([
      "stream:root",
      "entity:VRN-390",
      "spec:VRN-390",
    ]);
  });

  it("hydrates initial workspace recovery fields inside useDeskNavigation from localStorage", () => {
    saveWorkspaceRecovery(
      "live",
      {
        activeRoot: "VRN-390",
        trails: {
          "VRN-390": {
            sheets: [{ id: "entity:VRN-390", kind: "entity", code: "VRN-390" }],
            focusedId: "entity:VRN-390",
            updatedAt: Date.now(),
            lastSeenRev: 14,
            hasStream: true,
          },
        },
        activeSpace: { kind: "coordinator", tab: "runners" },
        coordinatorTab: "runners",
        streamFilters: { scope: "pending", query: "chief", levels: ["L2"], risks: [] },
        chiefChatDraft: "Восстановить сессию Шефа",
      },
      "vernier",
    );

    let captured: {
      activeTrailRoot: string | null;
      spaceKind: string;
      coordTab: string;
      scope: string;
      query: string;
      draft: string;
    } | null = null;

    function Harness() {
      const nav = useDeskNavigation({
        dataMode: "live",
        projectKey: "vernier",
        entities: [makeEntity("VRN-390", true)],
        docs: [],
        liveReady: true,
        rev: 14,
        setActiveOverlay: () => {},
        setKitOpen: () => {},
      });
      captured = {
        activeTrailRoot: nav.activeTrailRoot,
        spaceKind: nav.persistedSpace.kind,
        coordTab: nav.coordinatorTab,
        scope: nav.persistedStreamFilters.scope,
        query: nav.persistedStreamFilters.query,
        draft: nav.persistedChiefChatDraft,
      };
      return React.createElement("div", null, nav.persistedChiefChatDraft);
    }

    const html = renderToStaticMarkup(React.createElement(Harness));
    expect(html).toContain("Восстановить сессию Шефа");
    expect(captured).toEqual({
      activeTrailRoot: "VRN-390",
      spaceKind: "coordinator",
      coordTab: "runners",
      scope: "pending",
      query: "chief",
      draft: "Восстановить сессию Шефа",
    });
  });
});
