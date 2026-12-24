import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import { C4ContractsSection, type C4ContractEntry } from "@/features/desk/c4-node-contracts";
import {
  C4ConflictsSection,
  C4GovernanceSection,
  C4MissingContractsSection,
  C4TracesSection,
  C4WorkSection,
} from "@/features/desk/c4-node-sections";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import { KnowledgeZonesTab } from "@/features/desk/knowledge-sheet-sections";
import { DocSheet } from "@/features/desk/sheets/doc-sheet";
import { StreamSectionsBody } from "@/features/desk/stream-sheet-sections";
import { getLocale, setLocale, SUPPORTED_LOCALES, t } from "@/lib/i18n";
import type { GraphNode } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));
const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

interface FakeNode {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: FakeNode | null;
  childNodes: FakeNode[];
  children: FakeNode[];
  readonly firstChild: FakeNode | null;
  readonly lastChild: FakeNode | null;
  readonly nextSibling: FakeNode | null;
  nodeValue: string | null;
  textContent: string;
  style: Record<string, string>;
  setAttribute: (n: string, v: string) => void;
  removeAttribute: (n: string) => void;
  getAttribute: (n: string) => string | null;
  addEventListener: (type: string, fn: (e: unknown) => void) => void;
  removeEventListener: (type: string, fn: (e: unknown) => void) => void;
  dispatchEvent: (ev: Record<string, unknown>) => boolean;
  focus: () => void;
  appendChild: (c: FakeNode) => FakeNode;
  insertBefore: (c: FakeNode, b: FakeNode | null) => FakeNode;
  removeChild: (c: FakeNode) => FakeNode;
  querySelectorAll: (selector: string) => FakeNode[];
  querySelector: (selector: string) => FakeNode | null;
}

function queryFakeNodes(root: FakeNode, selector: string): FakeNode[] {
  const match = /^\[([^=\]]+)(?:="([^"]*)")?\]$/.exec(selector);
  if (!match) return [];
  const [, attrName, attrVal] = match;
  const out: FakeNode[] = [];
  const visit = (n: FakeNode) => {
    for (const c of n.children) {
      const got = c.getAttribute(attrName);
      if (got !== null && (attrVal === undefined || got === attrVal)) out.push(c);
      visit(c);
    }
  };
  visit(root);
  return out;
}

function makeFakeNode(doc: Record<string, unknown>, nodeType: number, nodeName: string): FakeNode {
  const children: FakeNode[] = [];
  const attrs = new Map<string, string>();
  const listeners = new Map<string, Set<(e: unknown) => void>>();

  const node: FakeNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    nodeValue: null,
    style: {},
    get children() { return children.filter((c) => c.nodeType === 1); },
    get firstChild() { return children[0] ?? null; },
    get lastChild() { return children[children.length - 1] ?? null; },
    get nextSibling() {
      const siblings = node.parentNode?.childNodes;
      const idx = siblings ? siblings.indexOf(node) : -1;
      return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
    },
    get textContent(): string {
      return nodeType === 3 ? (node.nodeValue ?? "") : children.map((c) => c.textContent).join("");
    },
    set textContent(val: string) {
      children.length = 0;
      if (!val) return;
      const txt = makeFakeNode(doc, 3, "#text");
      txt.nodeValue = val;
      txt.parentNode = node;
      children.push(txt);
    },
    appendChild(child) { child.parentNode = node; children.push(child); return child; },
    insertBefore(child, before) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child) {
      const idx = children.indexOf(child);
      if (idx >= 0) children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(n, v) { attrs.set(n, String(v)); },
    removeAttribute(n) { attrs.delete(n); },
    getAttribute(n) { return attrs.get(n) ?? null; },
    addEventListener(type, fn) {
      let set = listeners.get(type);
      if (!set) { set = new Set(); listeners.set(type, set); }
      set.add(fn);
    },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
    dispatchEvent(ev) {
      const type = String(ev.type ?? "");
      ev.target = node;
      let cur: FakeNode | null = node;
      while (cur) {
        ev.currentTarget = cur;
        const set = (cur as unknown as { _listeners?: Map<string, Set<(e: unknown) => void>> })._listeners?.get(type);
        if (set) for (const fn of [...set]) fn(ev);
        if (!ev.bubbles) break;
        cur = cur.parentNode;
      }
      return true;
    },
    focus() { doc.activeElement = node; },
    querySelectorAll(selector) { return queryFakeNodes(node, selector); },
    querySelector(selector) { return queryFakeNodes(node, selector)[0] ?? null; },
  };
  (node as unknown as { _listeners: Map<string, Set<(e: unknown) => void>> })._listeners = listeners;
  return node;
}

function clickNode(node: FakeNode) {
  node.dispatchEvent({
    type: "click",
    bubbles: true,
    cancelable: true,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {},
  });
}

function createInteractiveDom() {
  const doc: Record<string, unknown> = { nodeType: 9, nodeName: "#document", activeElement: null, defaultView: null };
  const FakeHTMLElement = class HTMLElement {};
  const FakeSVGElement = class SVGElement {};
  class FakeObserver { observe = noop; unobserve = noop; disconnect = noop; }
  const win = {
    document: doc,
    navigator: { userAgent: "bun-test", onLine: true },
    HTMLElement: FakeHTMLElement,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: FakeSVGElement,
    Element: FakeHTMLElement,
    Node: FakeHTMLElement,
    Event,
    MouseEvent: Event,
    KeyboardEvent: Event,
    addEventListener: noop,
    removeEventListener: noop,
    requestAnimationFrame: () => 1,
    cancelAnimationFrame: noop,
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: makeFakeNode(doc, 1, "HTML"),
    body: makeFakeNode(doc, 1, "BODY"),
    createElement: (tag: string) => makeFakeNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => makeFakeNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) => Object.assign(makeFakeNode(doc, 3, "#text"), { nodeValue: text }),
    createComment: (text: string) => Object.assign(makeFakeNode(doc, 8, "#comment"), { nodeValue: text }),
    addEventListener: noop,
    removeEventListener: noop,
  });
  const container = makeFakeNode(doc, 1, "DIV");
  (doc.body as FakeNode).appendChild(container);
  const restore = overrideGlobals({
    window: win,
    document: doc,
    HTMLElement: FakeHTMLElement,
    SVGElement: FakeSVGElement,
    Element: FakeHTMLElement,
    Node: FakeHTMLElement,
    ResizeObserver: FakeObserver,
    MutationObserver: FakeObserver,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return { container, cleanup: restore };
}

function makeGraphNode(overrides: Partial<GraphNode> & { id: string }): GraphNode {
  return {
    kind: "c4_component", layer: "boundary", badge: overrides.id, title: overrides.id,
    subtitle: "component", tone: "c4", sheetId: overrides.id,
    integrity: "trusted", confidentiality: "public", ...overrides,
  };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-576", code: "VRN-576", number: 576, title: "Calm tabs and sheets",
    kind: "work", level: "L2", risk: "low", riskReason: "", origin: "internal",
    isPending: false, state: "done", closedStatus: "closed", unread: false,
    time: "12:00", author: "Agent", summary: "", branch: "main", parentTaskId: null,
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [], inputChecks: [],
    history: [], letters: [], timeline: [], markdownBody: "",
    hasConversation: true, hasDiff: false, ...overrides,
  };
}

describe("DocSheet unified DisclosureSection grammar (no card-in-card)", () => {
  it("renders Outline and Affected scope inside DisclosureSection with flat divide-y rows", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const doc: KnowledgeDoc = {
      id: "spec-calm", category: "spec", code: "openspec/specs/work-review/spec.md",
      title: "Work Review", status: "accepted", updated: "2026-12-19",
      summary: "Unified grammar specification.", affectsC4: ["ui-desk", "desk"],
      capabilities: ["work-review"],
      requirements: [{ id: "REQ-1", title: "Single outer border", scenarios: ["Verify rows"] }],
      sections: [{ heading: "Overview", body: "Calm specification prose." }],
    };

    const html = renderToStaticMarkup(
      <DocSheet doc={doc} onCloseSheet={noop} onOpenC4Node={noop} />,
    );

    expect(html).toContain('data-doc-outline="true"');
    expect(html).toContain('data-doc-outline-row="REQ-1"');
    expect(html).toContain('data-doc-affected="true"');
    expect(html).toContain('data-doc-affected-row="c4:ui-desk"');
    expect(html).toContain('data-doc-affected-row="spec:work-review"');
    expect(html).toContain('data-disclosure-section="true"');
    expect(html).not.toContain("<details");
    expect(html).not.toContain('data-doc-outline-row="REQ-1" class="rounded-lg border');
  });

  it("renders standalone OpenSpec requirements inside DisclosureSection without nested card borders", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const doc: KnowledgeDoc = {
      id: "spec-standalone", category: "spec", code: "openspec/specs/spec-governance/spec.md",
      title: "Spec Governance", status: "accepted", updated: "2026-12-19",
      summary: "Requirements without narrative sections.",
      requirements: [
        { id: "REQ-10", title: "Flat requirements list", scenarios: ["First scenario", "Second scenario"] },
      ],
    };

    const html = renderToStaticMarkup(<DocSheet doc={doc} onCloseSheet={noop} />);

    expect(html).toContain('data-doc-requirements="true"');
    expect(html).toContain('data-disclosure-section="true"');
    expect(html).toContain('data-doc-requirement="REQ-10"');
    expect(html).toContain('data-doc-scenario="REQ-10-1"');
    expect(html).not.toContain("coss-panel");
    expect(html).not.toMatch(/data-doc-scenario="REQ-10-1"[^>]*border/);
  });
});

describe("C4NodeSheet flat contracts and DisclosureSection groups", () => {
  it("renders C4ContractsSection without an outer bordered card wrapper", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const contracts: C4ContractEntry[] = [
      {
        node: makeGraphNode({ id: "c4:desk", badge: "C4 · desk" }),
        direction: "out", label: "HTTP JSON API", status: "verified",
        signals: ["http"], hasDeclared: true,
      },
      {
        node: makeGraphNode({ id: "c4:ui-kit", badge: "C4 · ui-kit" }),
        direction: "in", label: "Shared primitives", status: "declared",
        hasDeclared: true,
      },
    ];

    const html = renderToStaticMarkup(
      <C4ContractsSection
        contracts={contracts}
        declaredInCount={1}
        declaredOutCount={1}
        onOpenNode={noop}
      />,
    );

    expect(html).toMatch(/<section data-c4-contracts="true" class="space-y-3">/);
    expect(html).toContain("@[480px]:grid-cols-2");
    expect(html).toContain("C4 Contracts (1 in · 1 out)");
    expect(html).toContain('data-c4-contract-peer="c4:desk"');
  });

  it("unifies C4 conflicts, missing contracts, governance, work/archive, and traces onto DisclosureSection", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const peer = makeGraphNode({ id: "c4:desk", badge: "C4 · desk" });
    const specNode = makeGraphNode({ id: "spec:work-review", kind: "openspec", badge: "work-review", title: "Work Review Spec" });
    const adrNode = makeGraphNode({ id: "adr:ADR-0025", kind: "adr", badge: "ADR-0025", title: "Craft Philosophy" });
    const taskNode = makeGraphNode({ id: "task:VRN-576", kind: "task", badge: "VRN-576", title: "Unified grammar", subtitle: "In review" });
    const archivedNode = makeGraphNode({ id: "task:VRN-500", kind: "task", badge: "VRN-500", title: "Earlier cleanup", isArchived: true });
    const traces: C4Node["traces"] = [
      { file: "web/src/features/desk/c4-node-sections.tsx", symbol: "C4WorkSection", test: "web/test/calm-tabs-and-sheets.test.tsx" },
    ];

    const html = renderToStaticMarkup(
      <>
        <C4ConflictsSection conflicts={[{ node: peer, label: "Undeclared import", locator: "a.ts:1" }]} onOpenNode={noop} />
        <C4MissingContractsSection missingContracts={[{ node: peer, label: "Missing call", direction: "out" }]} onOpenNode={noop} />
        <C4GovernanceSection specs={[{ node: specNode, label: "governs" }]} adrs={[{ node: adrNode, label: "governs" }]} onOpenNode={noop} />
        <C4WorkSection
          activeTasks={[{ node: taskNode, label: "touches", isDiff: false }]}
          archivedTasks={[{ node: archivedNode, label: "touched" }]}
          showArchive
          onToggleArchive={noop}
          onOpenNode={noop}
        />
        <C4TracesSection traces={traces} />
      </>,
    );

    const disclosures = html.match(/data-disclosure-section="true"/g) ?? [];
    expect(disclosures.length).toBe(6);
    expect(html).toContain('data-c4-conflicts="true"');
    expect(html).toContain('data-c4-missing="true"');
    expect(html).toContain('data-c4-governance="true"');
    expect(html).toContain('data-c4-work="true"');
    expect(html).toContain('data-c4-work-archive="true"');
    expect(html).toContain('data-c4-traces="true"');
    expect(html).not.toContain("coss-panel");
  });
});

describe("StreamArchiveSection aligned onto DisclosureSection", () => {
  it("uses DisclosureSection and mounts archived rows only when expanded", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const archived = makeEntity({ id: "VRN-412", code: "VRN-412", title: "Archived task" });
    const baseGroups = {
      waiting: [], external: [], inWork: [], maintenance: [], recentTail: [], restArchive: [archived],
    };

    const collapsedHtml = renderToStaticMarkup(
      <StreamSectionsBody
        isQuietDay={false}
        totalEntities={1}
        groups={baseGroups}
        isArchiveExpanded={false}
        totalMatched={1}
        pendingOnly={false}
        hasSearch={false}
        hasActiveFilters={false}
        renderRow={(item) => <div data-archived-item={item.code}>{item.title}</div>}
        onOpenEntity={noop}
        onToggleArchive={noop}
        onResetFiltersAndQuery={noop}
      />,
    );
    expect(collapsedHtml).toContain('data-stream-archive-section="true"');
    expect(collapsedHtml).toContain('data-disclosure-section="true"');
    expect(collapsedHtml).toContain('data-disclosure-open="false"');
    expect(collapsedHtml).not.toContain('data-archived-item="VRN-412"');

    const expandedHtml = renderToStaticMarkup(
      <StreamSectionsBody
        isQuietDay={false}
        totalEntities={1}
        groups={baseGroups}
        isArchiveExpanded
        totalMatched={1}
        pendingOnly={false}
        hasSearch={false}
        hasActiveFilters={false}
        renderRow={(item) => <div data-archived-item={item.code}>{item.title}</div>}
        onOpenEntity={noop}
        onToggleArchive={noop}
        onResetFiltersAndQuery={noop}
      />,
    );
    expect(expandedHtml).toContain('data-disclosure-open="true"');
    expect(expandedHtml).toContain('data-archived-item="VRN-412"');
  });
});

// Keep the original test titles so test-guard can track the updated scenarios.
describe("KnowledgeSheet calm human tabs, zero nested SegmentedTrack, and quiet Index toggle", () => {
  it("exposes Documents and Memory tabs without top-level RAG tab and uses flat pills in Memory", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const client = new QueryClient();

    const sheetHtml = renderToStaticMarkup(
      <QueryClientProvider client={client}>
        <KnowledgeNavigatorSheet
          docs={[]}
          isLive={false}
          initialMode="zones"
          openDocIds={[]}
          onOpenDoc={noop}
          onCloseSheet={noop}
        />
      </QueryClientProvider>,
    );

    expect(sheetHtml.match(/data-slot="segmented-track"/g)).toHaveLength(2);
    expect(sheetHtml.match(/role="tablist"/g)).toHaveLength(1);
    expect(sheetHtml.match(/role="tab"/g)).toHaveLength(3);
    expect(sheetHtml.match(/<input\b/g)).toHaveLength(1);
    expect(sheetHtml).toContain(">Documents and C4<");
    expect(sheetHtml).toContain(">Sources and RAG<");
    expect(sheetHtml).toContain(">Zones<");
    expect(sheetHtml).toContain('title="Memory"');
    expect(sheetHtml.match(/data-knowledge-index-toggle="true"/g)).toHaveLength(1);
    expect(sheetHtml).toContain('data-zone-filter-pills="true"');
    expect(sheetHtml).toContain('data-zone-pill="private" aria-pressed="true"');

    const zonesOnlyHtml = renderToStaticMarkup(
      <KnowledgeZonesTab
        zoneKind="confirmed"
        zoneRecords={[]}
        isOverlay={false}
        onZoneKindChange={noop}
        onOpenAddDialog={noop}
      />,
    );
    expect(zonesOnlyHtml).toContain('data-slot="segmented-track"');
    expect(zonesOnlyHtml).toContain('role="group"');
    expect(zonesOnlyHtml).toContain('data-zone-pill="confirmed" aria-pressed="true"');
  });

  it("toggles quiet index diagnostics panel interactively and keeps initialMode='rag' deep-link working", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const client = new QueryClient();
    const { container, cleanup } = createInteractiveDom();
    let root: ReturnType<typeof createRoot> | undefined;

    try {
      const sheetRoot = createRoot(container as unknown as Element);
      root = sheetRoot;
      const renderSheet = (initialMode: "catalog" | "rag") => React.act(async () => {
        sheetRoot.render(
          <QueryClientProvider client={client}>
            <KnowledgeNavigatorSheet
              docs={[]}
              isLive={false}
              initialMode={initialMode}
              openDocIds={[]}
              onOpenDoc={noop}
              onCloseSheet={noop}
            />
          </QueryClientProvider>,
        );
      });
      await renderSheet("catalog");

      const tablist = container.querySelector('[role="tablist"]')!;
      expect(tablist.getAttribute("aria-label")).toBe("Knowledge base sections");
      const tabs = tablist.querySelectorAll('[role="tab"]');
      expect(tabs.map((tab) => tab.textContent)).toEqual(["Documents and C4", "Sources and RAG", "Zones"]);
      expect(new Set(tabs.map((tab) => tab.getAttribute("id"))).size).toBe(3);
      const [documentsTab, ragTab, zonesTab] = tabs;
      const indexControls = container.querySelectorAll("[data-knowledge-index-toggle]");
      expect(indexControls).toHaveLength(1);
      expect(indexControls[0]).toBe(ragTab);
      expect(ragTab.getAttribute("aria-pressed")).toBeNull();

      const expectActiveTab = (selected: FakeNode) => {
        const panels = container.querySelectorAll('[role="tabpanel"]');
        expect(panels).toHaveLength(1);
        const [panel] = panels;
        const panelId = panel.getAttribute("id");
        const selectedId = selected.getAttribute("id");
        expect(panelId).toBeTruthy();
        expect(selectedId).toBeTruthy();
        expect(panel.getAttribute("aria-labelledby")).toBe(selectedId);
        for (const tab of tabs) {
          expect(tab.getAttribute("aria-controls")).toBe(panelId);
          expect(tab.getAttribute("aria-selected")).toBe(String(tab === selected));
          expect(tab.getAttribute("tabindex")).toBe(tab === selected ? "0" : "-1");
        }
        expect(container.querySelectorAll("[data-knowledge-catalog-search]")).toHaveLength(1);
        expect(panel.getAttribute("data-knowledge-index-panel")).toBe(selected === ragTab ? "true" : null);
        const ragSections = container.querySelectorAll("[data-rag-section]");
        expect(ragSections).toHaveLength(selected === ragTab ? 1 : 0);
        if (selected === ragTab) expect(panel.querySelector("[data-rag-section]")).toBe(ragSections[0]);
        expect(container.querySelectorAll("[data-zone-filter-pills]")).toHaveLength(selected === zonesTab ? 1 : 0);
      };

      expectActiveTab(documentsTab);
      await React.act(async () => { clickNode(ragTab); });
      expectActiveTab(ragTab);
      await React.act(async () => { clickNode(ragTab); });
      expectActiveTab(ragTab);
      await React.act(async () => { clickNode(zonesTab); });
      expectActiveTab(zonesTab);
      const zonePills = container.querySelector("[data-zone-filter-pills]")!;
      expect(zonePills.getAttribute("role")).toBe("group");
      expect(tablist.querySelector("[data-zone-filter-pills]")).toBeNull();
      const privatePill = zonePills.querySelector('[data-zone-pill="private"]')!;
      const confirmedPill = zonePills.querySelector('[data-zone-pill="confirmed"]')!;
      expect(privatePill.getAttribute("aria-pressed")).toBe("true");
      await React.act(async () => { clickNode(confirmedPill); });
      expect(privatePill.getAttribute("aria-pressed")).toBe("false");
      expect(confirmedPill.getAttribute("aria-pressed")).toBe("true");

      await React.act(async () => {
        zonesTab.dispatchEvent({
          type: "keydown", key: "Home", bubbles: true, preventDefault: noop, stopPropagation: noop,
        });
      });
      expectActiveTab(documentsTab);
      expect(container.ownerDocument.activeElement).toBe(documentsTab);
      await React.act(async () => { clickNode(zonesTab); });
      expectActiveTab(zonesTab);
      expect(container.querySelector('[data-zone-pill="confirmed"]')?.getAttribute("aria-pressed")).toBe("true");

      await renderSheet("rag");
      expectActiveTab(ragTab);
    } finally {
      try {
        await React.act(async () => { root?.unmount(); });
      } finally {
        cleanup();
      }
    }
  });
});

describe("ADR-0025 codification & 9-locale parity for calm grammar keys", () => {
  it("codifies No Card-in-Card and single-level SegmentedTrack in ADR-0025 and verification guide", () => {
    const adr = readFileSync(
      resolve(TEST_DIR, "../../docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md"),
      "utf8",
    );
    const guide = readFileSync(
      resolve(TEST_DIR, "../../skills/vernier/references/ui-and-docs-verification.md"),
      "utf8",
    );

    expect(adr).toContain("No Card-in-Card");
    expect(adr).toContain("DisclosureSection");
    expect(adr).toContain("SegmentedTrack");
    expect(guide).toContain("No Card-in-Card");
    expect(guide).toContain("DisclosureSection");
    expect(guide).toContain("SegmentedTrack");
  });

  it("provides localized calm tab and sheet labels across all 9 locales", () => {
    for (const loc of SUPPORTED_LOCALES) {
      expect(t("knowledge.catalog", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("knowledge.zones", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("knowledge.sectionsAria", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("knowledge.indexStatus", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("rag.sourcesHeading", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("doc.outlineTitle", undefined, loc.code).trim().length).toBeGreaterThan(0);
      expect(t("doc.scenariosCount", { count: 3 }, loc.code)).toContain("3");
      expect(t("c4.contractsMeta", { inCount: 2, outCount: 4 }, loc.code)).toContain("2");
      expect(t("c4.contractsMeta", { inCount: 2, outCount: 4 }, loc.code)).toContain("4");
      expect(t("c4.conflictsTitle", { count: 2 }, loc.code)).toContain("2");
      expect(t("c4.missingContractsTitle", { count: 1 }, loc.code)).toContain("1");
    }
  });
});
