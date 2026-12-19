import { afterEach, describe, expect, it } from "bun:test";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  GraphOverlay,
  computeAdrCoverageSummary,
  useAdrCoverageSpotlight,
} from "@/features/desk/graph-overlay";
import {
  GraphAdrCoverageBadge,
  GraphAdrCoverageStrip,
  type GraphViewMode,
} from "@/features/desk/graph-overlay-controls";
import { getLocale, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import { overrideGlobals } from "./with-window";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

type FakeNode = Record<string, unknown> & {
  childNodes: FakeNode[];
  getAttribute: (name: string) => string | null;
  textContent: string;
};

function createMinimalDom() {
  const attrs = new WeakMap<object, Map<string, string>>();
  const doc: Record<string, unknown> = {
    nodeType: 9,
    nodeName: "#document",
    activeElement: null,
    defaultView: null,
  };
  const noop = () => {};
  const makeNode = (nodeType: number, nodeName: string): FakeNode => {
    const children: FakeNode[] = [];
    const node: FakeNode = {
      nodeType,
      nodeName,
      tagName: nodeName,
      ownerDocument: doc,
      parentNode: null,
      childNodes: children,
      style: {},
      value: "",
      defaultValue: "",
      checked: false,
      disabled: false,
      namespaceURI: "http://www.w3.org/1999/xhtml",
      get firstChild() {
        return children[0] ?? null;
      },
      get lastChild() {
        return children[children.length - 1] ?? null;
      },
      get nextSibling() {
        const siblings = (node.parentNode as { childNodes?: FakeNode[] } | null)?.childNodes;
        const idx = siblings ? siblings.indexOf(node) : -1;
        return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
      },
      get textContent(): string {
        return nodeType === 3
          ? String(node.nodeValue ?? "")
          : children.map((c) => String(c.textContent ?? "")).join("");
      },
      set textContent(val: string) {
        children.length = 0;
        if (val) {
          children.push(Object.assign(makeNode(3, "#text"), { nodeValue: val, parentNode: node }));
        }
      },
      appendChild(child: FakeNode) {
        child.parentNode = node;
        children.push(child);
        return child;
      },
      insertBefore(child: FakeNode, before: FakeNode | null) {
        child.parentNode = node;
        const idx = before ? children.indexOf(before) : -1;
        if (idx >= 0) children.splice(idx, 0, child);
        else children.push(child);
        return child;
      },
      removeChild(child: FakeNode) {
        const idx = children.indexOf(child);
        if (idx >= 0) children.splice(idx, 1);
        child.parentNode = null;
        return child;
      },
      setAttribute(name: string, val: string) {
        let map = attrs.get(node);
        if (!map) {
          map = new Map();
          attrs.set(node, map);
        }
        map.set(name, String(val));
      },
      removeAttribute(name: string) {
        attrs.get(node)?.delete(name);
      },
      getAttribute(name: string) {
        return attrs.get(node)?.get(name) ?? null;
      },
      addEventListener: noop,
      removeEventListener: noop,
      dispatchEvent: () => true,
    };
    return node;
  };
  const win = {
    document: doc,
    navigator: { userAgent: "bun-test" },
    HTMLElement: Object,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: class SVGElement {},
    Element: Object,
    Node: Object,
    Event,
    addEventListener: noop,
    removeEventListener: noop,
    setTimeout: globalThis.setTimeout.bind(globalThis),
    clearTimeout: globalThis.clearTimeout.bind(globalThis),
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: makeNode(1, "HTML"),
    body: makeNode(1, "BODY"),
    createElement: (tag: string) => makeNode(1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => makeNode(1, tag.toUpperCase()),
    createTextNode: (text: string) => Object.assign(makeNode(3, "#text"), { nodeValue: text }),
    createComment: (text: string) => Object.assign(makeNode(8, "#comment"), { nodeValue: text }),
    addEventListener: noop,
    removeEventListener: noop,
  });
  const cleanup = overrideGlobals({ window: win, document: doc, IS_REACT_ACT_ENVIRONMENT: true });
  return { container: makeNode(1, "DIV"), cleanup };
}

function findDomNode(root: FakeNode, predicate: (n: FakeNode) => boolean): FakeNode | null {
  if (predicate(root)) return root;
  for (const child of root.childNodes) {
    const hit = findDomNode(child, predicate);
    if (hit) return hit;
  }
  return null;
}

function buildCleanDocs(): KnowledgeDoc[] {
  return [
    {
      id: "c4-clean",
      category: "c4",
      code: "C4",
      title: "Architecture",
      status: "Live",
      updated: "2026-12-19",
      summary: "Clean architecture",
      c4Nodes: [
        {
          id: "api",
          label: "Desk API",
          tech: "Go",
          layer: "core",
          container: "server",
          codePaths: ["internal/desk"],
          capabilities: ["mail"],
        },
        {
          id: "ui",
          label: "Desk UI",
          tech: "React",
          layer: "client",
          container: "mailbox",
          codePaths: ["web/src"],
          capabilities: ["mail"],
        },
      ],
      relations: [{ from: "ui", to: "api", label: "HTTP" }],
    },
    {
      id: "adr-0001",
      category: "adr",
      code: "ADR-0001",
      title: "Mail contract and API boundary",
      status: "accepted",
      updated: "2026-12-19",
      summary: "Accepted ADR governing api, ui, and mail spec",
      affectsC4: ["api", "ui"],
      capabilities: ["mail"],
    },
    {
      id: "spec-mail",
      category: "spec",
      code: "openspec/specs/mail/spec.md",
      title: "Mail",
      status: "live",
      updated: "2026-12-19",
      summary: "Mail capability",
    },
  ];
}

function buildGapDocs(): KnowledgeDoc[] {
  return [
    {
      id: "c4-gaps",
      category: "c4",
      code: "C4",
      title: "Architecture with gaps",
      status: "Live",
      updated: "2026-12-19",
      summary: "Includes accepted, proposed-only, orphan, and bypass cases",
      c4Nodes: [
        {
          id: "api",
          label: "Desk API",
          tech: "Go",
          layer: "core",
          container: "server",
          codePaths: ["internal/desk"],
          capabilities: ["mail"],
        },
        {
          id: "ui",
          label: "Desk UI",
          tech: "React",
          layer: "client",
          container: "mailbox",
          codePaths: ["web/src"],
          capabilities: [],
        },
        {
          id: "skill-catalog",
          label: "Skill Catalog",
          tech: "Go",
          layer: "core",
          container: "server",
          codePaths: ["internal/skills"],
          capabilities: ["spec-governance"],
        },
        {
          id: "research",
          label: "Research Engine",
          tech: "Go",
          layer: "core",
          container: "server",
          codePaths: ["internal/research"],
          capabilities: [],
        },
      ],
      relations: [{ from: "ui", to: "api", label: "HTTP" }],
    },
    {
      id: "adr-0001",
      category: "adr",
      code: "ADR-0001",
      title: "API and Mail",
      status: "accepted",
      updated: "2026-12-19",
      summary: "Accepted ADR",
      affectsC4: ["api"],
      capabilities: ["mail"],
    },
    {
      id: "adr-0002",
      category: "adr",
      code: "ADR-0002",
      title: "Proposed UI layout",
      status: "proposed",
      updated: "2026-12-19",
      summary: "Proposed ADR only",
      affectsC4: ["ui"],
      capabilities: [],
    },
    {
      id: "adr-0003",
      category: "adr",
      code: "ADR-0003",
      title: "Legacy Research ADR",
      status: "deprecated",
      updated: "2026-12-19",
      summary: "Deprecated ADR must not count as active coverage",
      affectsC4: ["research"],
      capabilities: [],
    },
    {
      id: "spec-mail",
      category: "spec",
      code: "openspec/specs/mail/spec.md",
      title: "Mail",
      status: "live",
      updated: "2026-12-19",
      summary: "Governed spec",
    },
    {
      id: "spec-governance",
      category: "spec",
      code: "openspec/specs/spec-governance/spec.md",
      title: "Spec Governance",
      status: "live",
      updated: "2026-12-19",
      summary: "Orphan spec bypassed by skill-catalog",
    },
  ];
}

describe("Reality Graph ADR coverage indicator and gap spotlight", () => {
  it("computes 100% coverage and renders a calm badge with 0 gaps", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildCleanDocs() });
    const summary = computeAdrCoverageSummary(graph);

    expect(summary.c4Total).toBe(2);
    expect(summary.c4Governed).toBe(2);
    expect(summary.c4ProposedOnly).toBe(0);
    expect(summary.c4Covered).toBe(2);
    expect(summary.orphanC4Ids).toEqual([]);
    expect(summary.unmediatedEdges).toBe(0);
    expect(summary.specsTotal).toBe(1);
    expect(summary.specsGoverned).toBe(1);
    expect(summary.c4LinksTotal).toBe(2);
    expect(summary.c4LinksMediated).toBe(2);
    expect(summary.gapsCount).toBe(0);
    expect(summary.gapNodeIds).toEqual([]);
    expect(summary.gaps).toEqual([]);

    const html = renderToStaticMarkup(
      React.createElement(GraphOverlay, {
        open: true,
        embedded: true,
        graph,
        sheets: [],
        focusedSheetId: "",
        onClose: () => {},
        onSelectNode: () => {},
      }),
    );

    expect(html).toContain('data-graph-adr-coverage="true"');
    expect(html).toContain('data-adr-coverage-state="clean"');
    expect(html).toContain('data-adr-gaps-count="0"');
    expect(html).toContain("text-success-fg");
    expect(html).toContain("ADR: 2/2");
    expect(html).toContain("C4 governed by accepted ADR: 2/2");
    expect(html).toContain("OpenSpec governed: 1/1");
    expect(html).not.toContain('data-graph-adr-spotlight="true"');
  });

  it("detects orphan C4 components, proposed-only C4, deprecated ADR, and unmediated OpenSpec bypass", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildGapDocs() });
    const summary = computeAdrCoverageSummary(graph);

    expect(summary.c4Total).toBe(4);
    expect(summary.c4Governed).toBe(1);
    expect(summary.c4ProposedOnly).toBe(1);
    expect(summary.c4Covered).toBe(2);
    expect(summary.proposedOnlyC4Ids).toEqual(["c4:ui"]);
    expect(summary.orphanC4Ids).toEqual(["c4:research", "c4:skill-catalog"]);
    expect(summary.unmediatedEdges).toBe(1);
    expect(summary.gapsCount).toBe(3);
    expect(summary.gapNodeIds).toEqual([
      "c4:research",
      "c4:skill-catalog",
      "spec:spec-governance",
    ]);
    expect(summary.gaps.map((g) => g.kind)).toEqual([
      "orphan_c4",
      "orphan_c4",
      "c4_unmediated",
    ]);

    const html = renderToStaticMarkup(
      React.createElement(GraphOverlay, {
        open: true,
        embedded: true,
        graph,
        sheets: [],
        focusedSheetId: "",
        onClose: () => {},
        onSelectNode: () => {},
      }),
    );

    expect(html).toContain('data-graph-adr-coverage="true"');
    expect(html).toContain('data-adr-coverage-state="gaps"');
    expect(html).toContain('data-adr-gaps-count="3"');
    expect(html).toContain("text-warning-fg");
    expect(html).toContain("ADR 2/4 · 3");
    expect(html).toContain("Proposed ADR only: 1");
    expect(html).toContain("Orphan C4 without ADR: research, skill-catalog");
    expect(html).toContain("Unmediated OpenSpec bypasses: skill-catalog -&gt; spec-governance");
  });

  it("toggles gap spotlight via badge, switches to layers, lists exact gaps, focuses a gap, and dismisses", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const graph = buildRealityGraph({ entities: [], docs: buildGapDocs() });
    const env = createMinimalDom();
    let root: ReturnType<typeof createRoot> | null = null;
    const stateRef: {
      current: {
        viewMode: GraphViewMode;
        spotlight: ReturnType<typeof useAdrCoverageSpotlight>;
      } | null;
    } = { current: null };

    function SpotlightHarness() {
      const [viewMode, setViewMode] = React.useState<GraphViewMode>("horizon");
      const spotlight = useAdrCoverageSpotlight(graph, viewMode, setViewMode);
      stateRef.current = { viewMode, spotlight };
      return (
        <div>
          <GraphAdrCoverageBadge
            coverage={spotlight.coverage}
            spotlightOpen={spotlight.open}
            onToggleSpotlight={spotlight.toggle}
          />
          {spotlight.open && (
            <GraphAdrCoverageStrip
              embedded
              coverage={spotlight.coverage}
              focusedGapNodeId={spotlight.focusedNodeId}
              focusedGapEdgeId={spotlight.focusedEdgeId}
              onFocusGap={spotlight.focusGap}
              onDismiss={spotlight.dismiss}
            />
          )}
        </div>
      );
    }

    try {
      root = createRoot(env.container as unknown as Element);
      await React.act(async () => {
        root!.render(<SpotlightHarness />);
      });

      const badge = findDomNode(
        env.container,
        (n) => n.getAttribute("data-graph-adr-coverage") === "true",
      );
      expect(badge).not.toBeNull();
      expect(badge!.getAttribute("aria-pressed")).toBe("false");
      expect(
        findDomNode(env.container, (n) => n.getAttribute("data-graph-adr-spotlight") === "true"),
      ).toBeNull();

      await React.act(async () => {
        stateRef.current!.spotlight.toggle();
      });

      expect(stateRef.current!.spotlight.open).toBe(true);
      expect(stateRef.current!.viewMode).toBe("layers");
      expect(stateRef.current!.spotlight.focusedNodeId).toBe("c4:research");

      const strip = findDomNode(
        env.container,
        (n) => n.getAttribute("data-graph-adr-spotlight") === "true",
      );
      expect(strip).not.toBeNull();
      expect(strip!.textContent).toContain("ADR coverage gaps (3)");
      expect(strip!.textContent).toContain("research");
      expect(strip!.textContent).toContain("skill-catalog -> spec-governance");

      const bypassGap = stateRef.current!.spotlight.coverage.gaps.find(
        (g) => g.kind === "c4_unmediated",
      )!;
      await React.act(async () => {
        stateRef.current!.spotlight.focusGap(bypassGap);
      });

      expect(stateRef.current!.spotlight.focusedNodeId).toBe("c4:skill-catalog");
      expect(stateRef.current!.spotlight.focusedEdgeId).toBe(bypassGap.edgeId);
      const bypassChip = findDomNode(
        env.container,
        (n) => n.getAttribute("data-adr-gap-item") === bypassGap.id,
      );
      expect(bypassChip?.getAttribute("aria-pressed")).toBe("true");

      await React.act(async () => {
        stateRef.current!.spotlight.dismiss();
      });

      expect(stateRef.current!.spotlight.open).toBe(false);
      expect(stateRef.current!.spotlight.focusedNodeId).toBeNull();
      expect(
        findDomNode(env.container, (n) => n.getAttribute("data-graph-adr-spotlight") === "true"),
      ).toBeNull();
    } finally {
      if (root) {
        await React.act(async () => {
          root!.unmount();
        });
      }
      env.cleanup();
    }
  });
});
