import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetKnowledgeQueryKey } from "@/api/generated/desk";
import type { KnowledgeResponse, KnowledgeSpecDocument } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { C4NodeSheet } from "@/features/desk/c4-node-sheet";
import {
  C4InvariantsSection,
  collectC4Invariants,
  collectCatalogInvariants,
  INVARIANTS_LABELS,
  KnowledgeInvariantsSection,
  parseInvariantTestLink,
} from "@/features/desk/knowledge-invariants-section";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import { BUNDLED_LOCALES, getLocale, setLocale } from "@/lib/i18n";
import { DeskNavContext, type DeskFileTarget, type DeskNavigator } from "@/lib/nav-graph";
import { buildRealityGraph } from "@/lib/reality-graph";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

const SAMPLE_SPECS: KnowledgeSpecDocument[] = [
  {
    name: "worktree-git",
    path: "openspec/specs/worktree-git/spec.md",
    body: "# worktree-git",
    requirements: [],
    invariants: [
      {
        id: "INV-015",
        title: "BisectBatch preserves probe(Passed) == true",
        spec: "worktree-git",
        line: 560,
        has_property: true,
        properties: ["Binary batch bisection never merges a failing subset."],
        tests: ["internal/desk/merge/bisect_test.go#TestBisectBatch"],
      },
      {
        id: "INV-016",
        title: "Unconditional holdout checks and ProtectedPaths guard",
        spec: "worktree-git",
        line: 565,
        has_property: true,
        properties: ["ProtectedPaths stay fail-closed during merge."],
        verifications: ["`internal/desk/merge/holdout_test.go` and `go test ./internal/desk/merge/...`"],
      },
    ],
  },
  {
    name: "agent-inbox",
    path: "openspec/specs/agent-inbox/spec.md",
    body: "# agent-inbox",
    requirements: [],
    invariants: [
      {
        id: "INV-001",
        title: "Idempotent monotonic watch/ack cursor",
        spec: "agent-inbox",
        line: 402,
        has_property: true,
        properties: ["Ack cursor rejects foreign project cursors and never duplicates packets."],
        tests: [
          "cmd/vrn-agent/inbox_test.go#TestInboxDelivery",
          "cmd/vrn-agent/inbox_test.go#TestWatchAfterDisconnect",
        ],
      },
    ],
  },
  {
    name: "desk-workbench",
    path: "openspec/specs/desk-workbench/spec.md",
    body: "# desk-workbench",
    requirements: [],
    invariants: [
      {
        id: "INV-007",
        title: "Nine-locale i18n parity and WCAG AA+ OKLCH themes",
        spec: "desk-workbench",
        line: 283,
        has_property: true,
        properties: ["All 9 locales maintain key parity without hardcoded colors."],
        tests: ["web/test/i18n-parity.test.ts"],
      },
    ],
  },
];

function overrideGlobals(values: Record<string, unknown>): () => void {
  const prev = new Map<string, PropertyDescriptor | undefined>();
  for (const [key, val] of Object.entries(values)) {
    prev.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, { value: val, configurable: true, writable: true });
  }
  return () => {
    for (const [key, desc] of prev.entries()) {
      if (desc) Object.defineProperty(globalThis, key, desc);
      else Reflect.deleteProperty(globalThis, key);
    }
  };
}

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: raf,
    cancelAnimationFrame: caf,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

describe("collectCatalogInvariants and collectC4Invariants", () => {
  it("collects, sorts by INV number, deduplicates, and parses test & verification paths", () => {
    const duplicated = [...SAMPLE_SPECS, SAMPLE_SPECS[1]];
    const items = collectCatalogInvariants(duplicated);

    expect(items.map((item) => item.id)).toEqual(["INV-001", "INV-007", "INV-015", "INV-016"]);
    expect(items[0].capability).toBe("agent-inbox");
    expect(items[0].specPath).toBe("openspec/specs/agent-inbox/spec.md");
    expect(items[0].tests).toEqual([
      {
        raw: "cmd/vrn-agent/inbox_test.go#TestInboxDelivery",
        filePath: "cmd/vrn-agent/inbox_test.go",
        symbol: "TestInboxDelivery",
      },
      {
        raw: "cmd/vrn-agent/inbox_test.go#TestWatchAfterDisconnect",
        filePath: "cmd/vrn-agent/inbox_test.go",
        symbol: "TestWatchAfterDisconnect",
      },
    ]);
    expect(items[3].tests).toEqual([
      {
        raw: "internal/desk/merge/holdout_test.go",
        filePath: "internal/desk/merge/holdout_test.go",
        symbol: undefined,
      },
    ]);
    expect(parseInvariantTestLink("../escape/file.go")).toBeNull();
  });

  it("filters catalog invariants by ID, title, capability, property, and test file", () => {
    expect(collectCatalogInvariants(SAMPLE_SPECS, "INV-007").map((i) => i.id)).toEqual(["INV-007"]);
    expect(collectCatalogInvariants(SAMPLE_SPECS, "bisect").map((i) => i.id)).toEqual(["INV-015"]);
    expect(collectCatalogInvariants(SAMPLE_SPECS, "holdout_test.go").map((i) => i.id)).toEqual(["INV-016"]);
    expect(collectCatalogInvariants(SAMPLE_SPECS, "foreign project cursors").map((i) => i.id)).toEqual([
      "INV-001",
    ]);
    expect(collectCatalogInvariants(SAMPLE_SPECS, "nonexistent-token")).toEqual([]);
  });

  it("collects invariants governing a C4 component via capabilities, specs, and extraCapabilities", () => {
    const byCaps = collectC4Invariants(
      { id: "ui-desk", capabilities: ["desk-workbench", "worktree-git"] },
      SAMPLE_SPECS,
    );
    expect(byCaps.map((i) => i.id)).toEqual(["INV-007", "INV-015", "INV-016"]);

    const bySpecs = collectC4Invariants(
      { id: "agent", specs: ["openspec/specs/agent-inbox/spec.md"] },
      SAMPLE_SPECS,
    );
    expect(bySpecs.map((i) => i.id)).toEqual(["INV-001"]);

    const byExtra = collectC4Invariants({ id: "merge" }, SAMPLE_SPECS, ["worktree-git"]);
    expect(byExtra.map((i) => i.id)).toEqual(["INV-015", "INV-016"]);

    expect(collectC4Invariants({ id: "isolated", capabilities: [] }, SAMPLE_SPECS)).toEqual([]);
    expect(collectC4Invariants(null, SAMPLE_SPECS)).toEqual([]);
  });
});

describe("KnowledgeInvariantsSection rendering and click interactions", () => {
  it("renders all invariants with capability badges, properties, and test links, and triggers handlers on click", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    const openedDocs: string[] = [];
    const openedFiles: string[] = [];
    try {
      await React.act(async () => {
        root = createRoot(env.container);
        root.render(
          React.createElement(KnowledgeInvariantsSection, {
            specs: SAMPLE_SPECS,
            isOverlay: true,
            onOpenDoc: (q) => openedDocs.push(q),
            onOpenFile: (path) => openedFiles.push(path),
          }),
        );
      });

      expect(env.container.querySelector('[data-knowledge-invariants="true"]')).not.toBeNull();
      expect(env.container.querySelectorAll("[data-invariant-card]").length).toBe(4);
      expect(env.container.textContent).toContain("System invariants");
      expect(env.container.textContent).toContain("INV-001");
      expect(env.container.textContent).toContain("Ack cursor rejects foreign project cursors");

      const specBtn = env.container.querySelector('[data-invariant-spec="agent-inbox"]') as HTMLButtonElement | null;
      const testBtn = env.container.querySelector(
        '[data-invariant-test="cmd/vrn-agent/inbox_test.go"]',
      ) as HTMLButtonElement | null;
      expect(specBtn).not.toBeNull();
      expect(testBtn).not.toBeNull();

      await React.act(async () => {
        specBtn?.click();
        testBtn?.click();
      });

      expect(openedDocs).toEqual(["openspec/specs/agent-inbox/spec.md"]);
      expect(openedFiles).toEqual(["cmd/vrn-agent/inbox_test.go"]);
    } finally {
      await React.act(async () => {
        root?.unmount();
      });
      env.cleanup();
    }
  });

  it("opens test files via DeskNavContext.openFile and closes overlay when onOpenFile is omitted", async () => {
    const env = createDomEnv();
    let root: ReturnType<typeof createRoot> | null = null;
    const openedTargets: DeskFileTarget[] = [];
    let overlayClosed = 0;
    const nav: DeskNavigator = {
      openTask: () => {},
      openTaskThread: () => {},
      openFile: (source) => openedTargets.push(source),
      openReview: () => {},
      openKnowledge: () => {},
    };
    try {
      await React.act(async () => {
        root = createRoot(env.container);
        root.render(
          React.createElement(
            DeskNavContext.Provider,
            { value: nav },
            React.createElement(KnowledgeInvariantsSection, {
              specs: SAMPLE_SPECS,
              isOverlay: true,
              onCloseOverlay: () => {
                overlayClosed += 1;
              },
            }),
          ),
        );
      });

      const testBtn = env.container.querySelector(
        '[data-invariant-test="web/test/i18n-parity.test.ts"]',
      ) as HTMLButtonElement | null;
      await React.act(async () => {
        testBtn?.click();
      });

      expect(openedTargets).toEqual([{ kind: "repository", path: "web/test/i18n-parity.test.ts" }]);
      expect(overlayClosed).toBe(1);
    } finally {
      await React.act(async () => {
        root?.unmount();
      });
      env.cleanup();
    }
  });

  it("surfaces invariants inside KnowledgeNavigatorSheet catalog tab", () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const qc = new QueryClient();
    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(KnowledgeNavigatorSheet, {
          docs: [],
          specs: SAMPLE_SPECS,
          isLive: false,
          layout: "overlay",
          openDocIds: [],
          onOpenDoc: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-knowledge-invariants="true"');
    expect(html).toContain("Системные инварианты");
    expect(html).toContain("INV-001");
    expect(html).toContain("INV-016");
  });
});

describe("C4InvariantsSection and C4NodeSheet integration", () => {
  it("renders governing invariants for a C4 component and handles empty state honestly", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      React.createElement(C4InvariantsSection, {
        c4: { id: "merge", capabilities: ["worktree-git"] },
        specs: SAMPLE_SPECS,
        onOpenDoc: () => {},
      }),
    );
    expect(html).toContain('data-c4-invariants="true"');
    expect(html).toContain("Invariants");
    expect(html).toContain("INV-015");
    expect(html).toContain("INV-016");
    expect(html).not.toContain("INV-001");

    const hiddenEmpty = renderToStaticMarkup(
      React.createElement(C4InvariantsSection, {
        c4: { id: "empty-comp", capabilities: [] },
        specs: SAMPLE_SPECS,
      }),
    );
    expect(hiddenEmpty).toBe("");

    const explicitEmpty = renderToStaticMarkup(
      React.createElement(C4InvariantsSection, {
        c4: { id: "empty-comp", capabilities: [] },
        specs: SAMPLE_SPECS,
        showEmptyState: true,
      }),
    );
    expect(explicitEmpty).toContain('data-c4-invariants-empty="true"');
    expect(explicitEmpty).toContain("No invariants linked to this component.");
  });

  it("renders C4InvariantsSection inside C4NodeSheet from cached React Query knowledge specs", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const docs: KnowledgeDoc[] = [
      {
        id: "live-c4",
        category: "c4",
        code: "C4 · Live Architecture",
        title: "Vernier",
        status: "Live · main",
        updated: "abc1234",
        summary: "C4",
        c4Nodes: [
          {
            id: "ui-desk",
            label: "Sliding Desk UI",
            tech: "web/src/features/desk",
            layer: "client",
            capabilities: ["desk-workbench"],
          },
        ],
        relations: [],
      },
    ];
    const graph = buildRealityGraph({ entities: [], docs });
    const qc = new QueryClient();
    const cachedKnowledge: KnowledgeResponse = {
      adrs: [],
      architecture: {
        components: [],
        containers: [],
        external: [],
        people: [],
        relations: [],
        system: { id: "vernier", name: "Vernier" },
        traces: [],
      },
      branch: "main",
      checklists: {},
      sha: "abc1234",
      specs: SAMPLE_SPECS,
    };
    qc.setQueryData(getGetKnowledgeQueryKey(), cachedKnowledge);

    const html = renderToStaticMarkup(
      React.createElement(
        QueryClientProvider,
        { client: qc },
        React.createElement(C4NodeSheet, {
          nodeId: "ui-desk",
          graph,
          onOpenC4Node: () => {},
          onOpenDoc: () => {},
          onOpenTask: () => {},
          onOpenDiff: () => {},
          onCloseSheet: () => {},
        }),
      ),
    );
    expect(html).toContain('data-c4-invariants="true"');
    expect(html).toContain("INV-007");
    expect(html).not.toContain("INV-015");
  });
});

describe("9-locale dictionary completeness", () => {
  it("provides non-empty localized labels for all 9 supported locales with zero Cyrillic leaks in English", () => {
    expect(BUNDLED_LOCALES).toHaveLength(9);
    const enKeys = Object.keys(INVARIANTS_LABELS.en).sort();
    for (const locale of BUNDLED_LOCALES) {
      const entry = INVARIANTS_LABELS[locale.code];
      expect(entry).toBeDefined();
      expect(Object.keys(entry).sort()).toEqual(enKeys);
      for (const value of Object.values(entry)) {
        expect(typeof value).toBe("string");
        expect(String(value).trim().length).toBeGreaterThan(0);
      }
    }
    for (const value of Object.values(INVARIANTS_LABELS.en)) {
      expect(value).not.toMatch(/[А-Яа-яЁё]/);
    }
  });
});
