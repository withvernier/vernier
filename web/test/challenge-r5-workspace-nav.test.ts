import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import type { DataMode } from "@/api/use-desk-data";
import {
  computeClosedSheetState,
  computeOpenedStreamState,
  computePersistedTrailUpdate,
  resolveFallbackSheets,
  withStreamPosition,
} from "@/app/desk-trail-helpers";
import {
  loadWorkspaceRecovery,
  patchWorkspaceRecovery,
  savePersistedTrails,
  type SavedTrail,
} from "@/app/trail-storage";
import { buildDeskNavigationOptions } from "@/app/use-app-workspace";
import { computePrimaryEntitySwitch, useDeskNavigation } from "@/app/use-desk-navigation";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import type { DeskSheet } from "@/features/desk/sliding-desk";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const STREAM: DeskSheet = { id: "stream:root", kind: "stream" };
const ids = (sheets: DeskSheet[]) => sheets.map((s) => s.id);
const entitySheet = (code: string, fromSheetId?: string): DeskSheet =>
  fromSheetId
    ? { id: `entity:${code}`, kind: "entity", code, fromSheetId }
    : { id: `entity:${code}`, kind: "entity", code };
const docSheet = (docQuery: string, fromSheetId?: string): DeskSheet =>
  fromSheetId
    ? { id: `doc:${docQuery.toLowerCase()}`, kind: "doc", docQuery, fromSheetId }
    : { id: `doc:${docQuery.toLowerCase()}`, kind: "doc", docQuery };

function makeEntity(code: string, isPending = false): StreamEntity {
  const num = Number(code.replace(/\D/g, "")) || 1;
  return {
    id: code, code, number: num, title: `Task ${code}`, kind: "work", level: "L2",
    risk: "low", riskReason: "", origin: "internal", isPending, state: "in_progress",
    unread: false, time: "now", author: "Agent", summary: "", branch: `feat/${code.toLowerCase()}`,
    parentTaskId: null, paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [],
    inputChecks: [], history: [], letters: [], timeline: [], markdownBody: "",
    hasConversation: false, hasDiff: false,
  };
}

class MemoryStorage implements Storage {
  private map = new Map<string, string>();
  get length(): number { return this.map.size; }
  clear(): void { this.map.clear(); }
  getItem(key: string): string | null { return this.map.has(key) ? this.map.get(key)! : null; }
  key(index: number): string | null { return Array.from(this.map.keys())[index] ?? null; }
  removeItem(key: string): void { this.map.delete(key); }
  setItem(key: string, value: string): void { this.map.set(key, String(value)); }
}

interface HarnessProps {
  dataMode?: DataMode;
  projectKey?: string;
  entities: StreamEntity[];
  docs?: KnowledgeDoc[];
  liveReady?: boolean;
  rev?: number;
  initialOverlay?: DeskOverlayMode;
}

let restoreEnv: (() => void) | null = null;
const mountedRoots: Array<{ root: Root; container: HTMLElement }> = [];

function mountNavigation(initialProps: HarnessProps) {
  const container = document.createElement("div");
  document.body.appendChild(container);
  const root = createRoot(container);
  mountedRoots.push({ root, container });

  let latestNav: ReturnType<typeof useDeskNavigation> | null = null;
  let latestOverlay: DeskOverlayMode = initialProps.initialOverlay ?? null;
  let setter: React.Dispatch<React.SetStateAction<DeskOverlayMode>> = () => {};

  function Harness(props: HarnessProps) {
    const [activeOverlay, setActiveOverlay] = React.useState<DeskOverlayMode>(props.initialOverlay ?? null);
    const [, setKitOpen] = React.useState(false);
    latestOverlay = activeOverlay;
    setter = setActiveOverlay;
    latestNav = useDeskNavigation({
      dataMode: props.dataMode ?? "live",
      projectKey: props.projectKey,
      entities: props.entities,
      docs: props.docs ?? [],
      liveReady: props.liveReady ?? true,
      rev: props.rev ?? 1,
      activeOverlay,
      setActiveOverlay,
      setKitOpen,
    });
    return React.createElement("div");
  }

  act(() => { root.render(React.createElement(Harness, initialProps)); });
  return {
    nav: () => {
      if (!latestNav) throw new Error("Navigation hook not mounted");
      return latestNav;
    },
    overlay: () => latestOverlay,
    setOverlay: (next: DeskOverlayMode) => { act(() => { setter(next); }); },
    rerender: (next: HarnessProps) => { act(() => { root.render(React.createElement(Harness, next)); }); },
    unmount: () => {
      act(() => { root.unmount(); });
      container.remove();
      window.history.replaceState(null, "", "/");
    },
  };
}

beforeEach(() => {
  const dom = new JSDOM("<!doctype html><html><body></body></html>", { url: "http://127.0.0.1:8791/" });
  restoreEnv = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    HTMLElement: dom.window.HTMLElement,
    CustomEvent: dom.window.CustomEvent,
    Event: dom.window.Event,
    localStorage: new MemoryStorage(),
  });
});

afterEach(() => {
  while (mountedRoots.length > 0) {
    const entry = mountedRoots.pop()!;
    act(() => { entry.root.unmount(); });
    entry.container.remove();
  }
  restoreEnv?.();
  restoreEnv = null;
});

describe("R5 workspace navigation and trail recovery regressions (C1..C18)", () => {
  const entitiesAll = ["A", "B", "C", "D", "F", "G", "H", "I"].map((code) => makeEntity(code));

  it("C1: preserves reordered stream index and focus across reload and entity switches", () => {
    const pair = entitiesAll.slice(0, 2);
    const h1 = mountNavigation({ projectKey: "c1-proj", entities: pair });
    act(() => { h1.nav().stackEntitySheet("B"); });
    expect(ids(h1.nav().sheets)).toEqual(["stream:root", "entity:A", "entity:B"]);

    // Move stream 0 -> 1 -> [A, S, B]
    act(() => { h1.nav().reorderSheet(0, 1); });
    expect(ids(h1.nav().sheets)).toEqual(["entity:A", "stream:root", "entity:B"]);
    expect(h1.nav().savedTrailCounts.A).toBe(2);
    h1.unmount();

    const h2 = mountNavigation({ projectKey: "c1-proj", entities: pair });
    expect(ids(h2.nav().sheets)).toEqual(["entity:A", "stream:root", "entity:B"]);
    expect(h2.nav().focusedSheetId).toBe("entity:B");

    // Move stream to end [A, B, S], focus stream, reload
    act(() => {
      h2.nav().reorderSheet(1, 2);
      h2.nav().focusAndUnfold("stream:root");
    });
    h2.unmount();

    const h3 = mountNavigation({ projectKey: "c1-proj", entities: pair });
    expect(ids(h3.nav().sheets)).toEqual(["entity:A", "entity:B", "stream:root"]);
    expect(h3.nav().focusedSheetId).toBe("stream:root");

    // Move stream back to index 0 -> [S, A, B]
    act(() => {
      h3.nav().reorderSheet(2, 0);
      h3.nav().focusAndUnfold("entity:B");
    });
    h3.unmount();

    const h4 = mountNavigation({ projectKey: "c1-proj", entities: pair });
    expect(ids(h4.nav().sheets)).toEqual(["stream:root", "entity:A", "entity:B"]);
    expect(h4.nav().focusedSheetId).toBe("entity:B");

    const savedMoved: SavedTrail = {
      sheets: [entitySheet("A"), STREAM, entitySheet("B")],
      focusedId: "entity:B",
      updatedAt: Date.now(),
      lastSeenRev: 1,
      hasStream: true,
    };
    expect(ids(withStreamPosition("A", [entitySheet("A"), entitySheet("B")], savedMoved, STREAM)))
      .toEqual(["entity:A", "stream:root", "entity:B"]);
  });

  it("C2: closing a background sheet keeps active focus while closing active moves to neighbor", () => {
    const sheets = [STREAM, entitySheet("A"), entitySheet("B")];
    expect(computeClosedSheetState(sheets, "entity:B", "entity:A")).toEqual({
      sheets: [STREAM, entitySheet("B")], nextFocusedId: "entity:B", focusChanged: false,
    });
    expect(computeClosedSheetState(sheets, "entity:B", "entity:B")).toEqual({
      sheets: [STREAM, entitySheet("A")], nextFocusedId: "entity:A", focusChanged: true,
    });

    const h = mountNavigation({ projectKey: "c2-proj", entities: entitiesAll.slice(0, 2) });
    act(() => { h.nav().stackEntitySheet("B"); });
    act(() => { h.nav().closeSheet("entity:A"); });
    expect(ids(h.nav().sheets)).toEqual(["stream:root", "entity:B"]);
    expect(h.nav().focusedSheetId).toBe("entity:B");

    act(() => { h.nav().closeSheet("entity:B"); });
    expect(ids(h.nav().sheets)).toEqual(["stream:root"]);
    expect(h.nav().focusedSheetId).toBe("stream:root");
  });

  it("C4: returning to a task without stream uses 6 slots and evicts at most one sheet", () => {
    const swap = (
      code: string, currentRoot: string, currentSheets: DeskSheet[],
      focusedId: string, trails: Record<string, SavedTrail> = {},
    ) => computePrimaryEntitySwitch({
      code, currentRoot, currentSheets, focusedId, trails,
      entities: entitiesAll, currentRev: 1, nowMs: 1_700_000_000_000,
    });

    // 5 saved sheets [B,C,D,F,H] without stream + root A -> all 6 fit and focus H stays
    const out5 = swap("I", "A", ["B", "C", "D", "F", "H"].map((c) => entitySheet(c)), "entity:H");
    const back5 = swap("A", "I", out5.nextSheets, out5.targetFocus, out5.nextTrails);
    expect(ids(back5.nextSheets)).toEqual(
      ["entity:A", "entity:B", "entity:C", "entity:D", "entity:F", "entity:H"],
    );
    expect(back5.targetFocus).toBe("entity:H");

    // 6 saved sheets [B,C,D,F,G,H] without stream + root A -> 6 returned, max 1 evicted
    const out6 = swap("I", "A", ["B", "C", "D", "F", "G", "H"].map((c) => entitySheet(c)), "entity:H");
    const back6 = swap("A", "I", out6.nextSheets, out6.targetFocus, out6.nextTrails);
    expect(ids(back6.nextSheets)).toEqual(
      ["entity:A", "entity:B", "entity:C", "entity:D", "entity:F", "entity:G"],
    );
    expect(back6.targetFocus).toBe("entity:A");

    // With stream open -> 5 non-stream + stream = 6 total
    const outS = swap("I", "A", [STREAM, ...["B", "C", "D", "F", "H"].map((c) => entitySheet(c))], "entity:H");
    const backS = swap("A", "I", outS.nextSheets, outS.targetFocus, outS.nextTrails);
    expect(ids(backS.nextSheets)).toEqual(
      ["stream:root", "entity:A", "entity:B", "entity:C", "entity:D", "entity:F"],
    );
  });

  it("C6: opening stream on a full 6-sheet desk pushes displaced sheet into eviction stack", () => {
    const full = ["A", "B", "C", "D", "F", "G"].map((c) => entitySheet(c));
    const opened = computeOpenedStreamState(full, []);
    expect(ids(opened.sheets)).toEqual(
      ["stream:root", "entity:A", "entity:B", "entity:C", "entity:D", "entity:F"],
    );
    expect(ids(opened.evicted)).toEqual(["entity:G"]);

    savePersistedTrails("live", {
      activeRoot: "A",
      trails: {
        A: { sheets: full, focusedId: "entity:G", updatedAt: Date.now(), lastSeenRev: 1, hasStream: false },
      },
    }, Date.now(), "c6-proj");

    const h = mountNavigation({ projectKey: "c6-proj", entities: entitiesAll });
    act(() => { h.nav().openStreamSheet(); });
    expect(ids(h.nav().sheets)).toEqual(
      ["stream:root", "entity:A", "entity:B", "entity:C", "entity:D", "entity:F"],
    );
    expect(ids(h.nav().evictedMidSheets)).toEqual(["entity:G"]);

    act(() => { h.nav().restoreEvictedSheet(); });
    expect(ids(h.nav().sheets)).toEqual(
      ["stream:root", "entity:G", "entity:A", "entity:B", "entity:C", "entity:D"],
    );
    expect(h.nav().focusedSheetId).toBe("entity:G");
  });

  it("C8 (and C7): reassigns active root when old root vanishes or keepOnlyFocused isolates B", () => {
    const entitiesAB = [makeEntity("A"), makeEntity("B")];
    const entitiesCB = [makeEntity("C"), makeEntity("B")];

    const fb = resolveFallbackSheets([STREAM, entitySheet("A"), entitySheet("B")], entitiesCB, "A", {}, STREAM);
    expect(ids(fb.sheets)).toEqual(["stream:root", "entity:B"]);
    expect(fb.nextRoot).toBe("B");

    const ctrl = resolveFallbackSheets([STREAM, entitySheet("A")], entitiesCB, "A", {}, STREAM);
    expect(ids(ctrl.sheets)).toEqual(["stream:root", "entity:C"]);
    expect(ctrl.nextRoot).toBe("C");

    const h1 = mountNavigation({ projectKey: "c8-proj", entities: entitiesAB });
    act(() => { h1.nav().stackEntitySheet("B"); });
    h1.rerender({ projectKey: "c8-proj", entities: entitiesCB });
    expect(ids(h1.nav().sheets)).toEqual(["stream:root", "entity:B"]);
    expect(h1.nav().activeTrailRoot).toBe("B");
    h1.unmount();

    const h2 = mountNavigation({ projectKey: "c8-proj", entities: entitiesCB });
    expect(ids(h2.nav().sheets)).toEqual(["stream:root", "entity:B"]);
    expect(h2.nav().focusedSheetId).toBe("entity:B");
    expect(h2.nav().activeTrailRoot).toBe("B");
    h2.unmount();

    // C7: keepOnlyFocused on B in [S, A, B] moves root to B and survives A vanishing
    const h3 = mountNavigation({ projectKey: "c7-proj", entities: entitiesAB });
    act(() => { h3.nav().stackEntitySheet("B"); });
    act(() => { h3.nav().keepOnlyFocused(); });
    expect(ids(h3.nav().sheets)).toEqual(["entity:B"]);
    expect(h3.nav().activeTrailRoot).toBe("B");
    h3.unmount();

    const h4 = mountNavigation({ projectKey: "c7-proj", entities: entitiesCB });
    expect(ids(h4.nav().sheets)).toEqual(["entity:B"]);
    expect(h4.nav().focusedSheetId).toBe("entity:B");
    expect(h4.nav().activeTrailRoot).toBe("B");
  });

  it("C9: opening doc after stream on an empty desk assigns doc root and restores [S, doc]", () => {
    const h1 = mountNavigation({ projectKey: "c9-proj", entities: [], docs: [] });
    act(() => { h1.nav().openStreamSheet(); });
    expect(ids(h1.nav().sheets)).toEqual(["stream:root"]);
    expect(h1.nav().activeTrailRoot).toBeNull();

    act(() => { h1.nav().stackDocSheet("test"); });
    expect(ids(h1.nav().sheets)).toEqual(["stream:root", "doc:test"]);
    expect(h1.nav().activeTrailRoot).toBe("doc:test");
    expect(h1.nav().focusedSheetId).toBe("doc:test");
    h1.unmount();

    const h2 = mountNavigation({ projectKey: "c9-proj", entities: [], docs: [] });
    expect(ids(h2.nav().sheets)).toEqual(["stream:root", "doc:test"]);
    expect(h2.nav().focusedSheetId).toBe("doc:test");
    expect(h2.nav().activeTrailRoot).toBe("doc:test");
  });

  it("C11: passes projectKey from workspace options so alpha and beta stay isolated", () => {
    const shared = [makeEntity("A"), makeEntity("B")];
    const mkOpts = (mode: DataMode, projectId: string, demoId = "vernier") =>
      buildDeskNavigationOptions({
        dataMode: mode,
        project: { id: demoId, name: demoId, branch: "main" },
        desk: { projectId, projectName: projectId, knowledgeDocs: [], liveReady: true, rev: 1 },
        entities: shared,
        activeOverlay: null,
        setKitOpen: () => {},
        setActiveOverlay: () => {},
      });

    const alpha = mkOpts("live", "alpha");
    const beta = mkOpts("live", "beta");
    expect(alpha.projectKey).toBe("alpha");
    expect(beta.projectKey).toBe("beta");
    expect(mkOpts("demo", "", "core").projectKey).toBe("core");

    const hAlpha = mountNavigation({ projectKey: alpha.projectKey, entities: shared });
    act(() => {
      hAlpha.nav().stackEntitySheet("B");
      hAlpha.nav().closeSheet("stream:root");
    });
    expect(ids(hAlpha.nav().sheets)).toEqual(["entity:A", "entity:B"]);
    hAlpha.unmount();

    const hBeta = mountNavigation({ projectKey: beta.projectKey, entities: shared });
    expect(ids(hBeta.nav().sheets)).toEqual(["stream:root", "entity:A"]);
    expect(hBeta.nav().focusedSheetId).toBe("entity:A");

    // Switching live projectKey beta -> alpha -> beta keeps sheets and focus isolated
    hBeta.rerender({ projectKey: alpha.projectKey, entities: shared });
    expect(ids(hBeta.nav().sheets)).toEqual(["entity:A", "entity:B"]);
    expect(hBeta.nav().focusedSheetId).toBe("entity:B");
    hBeta.rerender({ projectKey: beta.projectKey, entities: shared });
    expect(ids(hBeta.nav().sheets)).toEqual(["stream:root", "entity:A"]);
    expect(hBeta.nav().focusedSheetId).toBe("entity:A");
  });

  it("C12: passes activeOverlay so closing Today persists desk without wiping initial saved Today", () => {
    const entities = [makeEntity("A")];
    const opts = buildDeskNavigationOptions({
      dataMode: "live",
      project: { id: "vernier", name: "vernier", branch: "main" },
      desk: { projectId: "c12-proj", projectName: "C12", knowledgeDocs: [], liveReady: true, rev: 1 },
      entities,
      activeOverlay: null,
      setKitOpen: () => {},
      setActiveOverlay: () => {},
    });
    expect(opts.activeOverlay).toBeNull();

    patchWorkspaceRecovery("live", { activeSpace: { kind: "today" } }, "c12-proj");
    const h1 = mountNavigation({ projectKey: "c12-proj", entities, initialOverlay: null });
    expect(h1.overlay()).toEqual({ kind: "today" });
    expect(loadWorkspaceRecovery("live", "c12-proj").activeSpace).toEqual({ kind: "today" });

    h1.setOverlay(null);
    expect(h1.overlay()).toBeNull();
    expect(loadWorkspaceRecovery("live", "c12-proj").activeSpace).toEqual({ kind: "desk" });
    h1.unmount();

    const h2 = mountNavigation({ projectKey: "c12-proj", entities, initialOverlay: null });
    expect(h2.overlay()).toBeNull();
  });

  it("C15: saves activeRoot switch even with matching sheet list, and saves fromSheetId changes", () => {
    const now = Date.now();
    const docFromA = docSheet("test", "entity:A");
    const prevTrails: Record<string, SavedTrail> = {
      "doc:test": { sheets: [docFromA], focusedId: "doc:test", updatedAt: now, lastSeenRev: 1, hasStream: false },
      A: { sheets: [entitySheet("A"), docFromA], focusedId: "doc:test", updatedAt: now, lastSeenRev: 1, hasStream: false },
    };

    expect(computePersistedTrailUpdate({
      prev: prevTrails, persistedActiveRoot: "A", activeTrailRoot: "doc:test",
      sheets: [docFromA], focusedSheetId: "doc:test", currentRev: 1,
    }).shouldSave).toBe(true);
    expect(computePersistedTrailUpdate({
      prev: prevTrails, persistedActiveRoot: "doc:test", activeTrailRoot: "doc:test",
      sheets: [docFromA], focusedSheetId: "doc:test", currentRev: 1,
    }).shouldSave).toBe(false);

    // C15origin: same sheet IDs & focus, changed fromSheetId must persist
    const originUpd = computePersistedTrailUpdate({
      prev: {
        A: {
          sheets: [entitySheet("A"), entitySheet("B"), entitySheet("C")],
          focusedId: "entity:C", updatedAt: now, lastSeenRev: 1, hasStream: false,
        },
      },
      persistedActiveRoot: "A", activeTrailRoot: "A",
      sheets: [entitySheet("A"), entitySheet("B"), entitySheet("C", "entity:B")],
      focusedSheetId: "entity:C", currentRev: 1,
    });
    expect(originUpd.shouldSave).toBe(true);
    expect(originUpd.nextTrails.A.sheets[2].fromSheetId).toBe("entity:B");

    // Full hook flow (C15doc): keepOnlyFocused on doc:test switches persisted activeRoot from A -> doc:test
    savePersistedTrails("live", { activeRoot: "A", trails: prevTrails }, now, "c15-proj");
    const h1 = mountNavigation({ projectKey: "c15-proj", entities: [makeEntity("A")] });
    expect(ids(h1.nav().sheets)).toEqual(["entity:A", "doc:test"]);
    act(() => { h1.nav().keepOnlyFocused(); });
    expect(h1.nav().activeTrailRoot).toBe("doc:test");
    expect(loadWorkspaceRecovery("live", "c15-proj").activeRoot).toBe("doc:test");
    h1.unmount();

    const h2 = mountNavigation({ projectKey: "c15-proj", entities: [makeEntity("A")] });
    expect(ids(h2.nav().sheets)).toEqual(["doc:test"]);
    expect(h2.nav().activeTrailRoot).toBe("doc:test");
  });

  it("C18: restores saved Today overlay on a ready empty project without entities or docs", () => {
    patchWorkspaceRecovery("live", { activeSpace: { kind: "today" } }, "c18-empty");

    const h = mountNavigation({
      projectKey: "c18-empty", entities: [], docs: [], liveReady: false, initialOverlay: null,
    });
    expect(h.overlay()).toBeNull();
    expect(loadWorkspaceRecovery("live", "c18-empty").activeSpace).toEqual({ kind: "today" });

    h.rerender({
      projectKey: "c18-empty", entities: [], docs: [], liveReady: true, initialOverlay: null,
    });
    expect(h.overlay()).toEqual({ kind: "today" });

    h.setOverlay(null);
    expect(loadWorkspaceRecovery("live", "c18-empty").activeSpace).toEqual({ kind: "desk" });
  });
});
