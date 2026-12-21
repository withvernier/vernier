import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import type { ActivityFrictionInput } from "@/lib/activity-timeline";
import { getLocale, SUPPORTED_LOCALES, setLocale } from "@/lib/i18n";
import { buildRealityGraph } from "@/lib/reality-graph";
import type { StreamEntity } from "@/lib/stream-items";
import {
  aggregateShiftFriction,
  buildFrictionTaskDraft,
  FRICTION_COPY,
  type FrictionTaskDraft,
  mapOptimizationRows,
  type ShiftFrictionCategory,
  TodayShiftFriction,
} from "./today-shift-friction";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeEmptyFriction(overrides: Partial<ActivityFrictionInput> = {}): ActivityFrictionInput {
  return {
    returns: 0,
    failed_runs: 0,
    test_guard_fails: 0,
    pending_reviews: 0,
    waivers: 0,
    total_events: 0,
    items: [],
    ...overrides,
  };
}

function makeEntity(code: string, paths: string[], systemArea?: string): StreamEntity {
  return {
    id: `task:${code}`,
    code,
    number: Number(code.replace(/\D/g, "")) || 1,
    title: `Task ${code}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    systemArea,
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "agent",
    summary: "",
    branch: `feat/${code.toLowerCase()}`,
    parentTaskId: null,
    paths,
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

const SAMPLE_C4_NODES: C4Node[] = [
  {
    id: "mail-ui",
    label: "Desk UI",
    tech: "web/src",
    layer: "client",
    codePaths: ["web/src/features/desk"],
  },
  {
    id: "desk-api",
    label: "Desk API",
    tech: "internal/desk",
    layer: "core",
    codePaths: ["internal/desk"],
  },
];

function mountWithJsdom() {
  const dom = new JSDOM('<!doctype html><html><body><div id="root"></div></body></html>', {
    url: "http://localhost/",
  });
  const keys = [
    "window",
    "document",
    "HTMLElement",
    "Element",
    "Node",
    "Event",
    "CustomEvent",
    "MouseEvent",
    "navigator",
  ] as const;
  const prev = new Map<string, PropertyDescriptor | undefined>();
  for (const key of keys) {
    prev.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, {
      configurable: true,
      writable: true,
      value: (dom.window as unknown as Record<string, unknown>)[key],
    });
  }
  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);
  const cleanup = async () => {
    await React.act(async () => {
      root.unmount();
    });
    for (const [key, desc] of prev.entries()) {
      if (desc) Object.defineProperty(globalThis, key, desc);
      else Reflect.deleteProperty(globalThis, key);
    }
    dom.window.close();
  };
  return { container, root, cleanup };
}

describe("aggregateShiftFriction", () => {
  it("returns empty summary for a clean shift", () => {
    const result = aggregateShiftFriction(makeEmptyFriction(), [], SAMPLE_C4_NODES);
    expect(result.totalEvents).toBe(0);
    expect(result.categories).toEqual([]);
    expect(result.hotspots).toEqual([]);
  });

  it("groups by category and C4 component and sorts hotspots from most frequent to rarest", () => {
    const entities = [
      makeEntity("VRN-801", ["web/src/features/desk/today-shift-overlay.tsx"]),
      makeEntity("VRN-802", ["web/src/features/desk/today-shift-chart.tsx"]),
      makeEntity("VRN-803", ["internal/desk/api_metrics.go"]),
    ];
    const friction = makeEmptyFriction({
      returns: 3,
      failed_runs: 1,
      test_guard_fails: 2,
      pending_reviews: 1,
      waivers: 1,
      total_events: 8,
      items: [
        { kind: "return", task: "VRN-801", summary: "Missing empty state", ts: 1_745_000_100 },
        { kind: "return", task: "VRN-802", summary: "Fix contrast in dark theme", ts: 1_745_000_200 },
        { kind: "return", task: "VRN-803", summary: "Validate window param", ts: 1_745_000_300 },
        { kind: "test_guard", task: "VRN-803", summary: "Assertion weakened", ts: 1_745_000_400 },
        { kind: "test_guard", task: "VRN-803", summary: "Skipped regression test", ts: 1_745_000_500 },
        { kind: "failed_run", task: "VRN-801", summary: "bun test timeout", ts: 1_745_000_600 },
        { kind: "waiver", task: "VRN-802", summary: "waiver", ts: 1_745_000_700 },
        { kind: "pending_review", task: "VRN-803", summary: "pending_review", ts: 1_745_000_800 },
      ],
    });

    const result = aggregateShiftFriction(friction, entities, SAMPLE_C4_NODES, [
      {
        category: "spec_test_conflict",
        task_key: "VRN-803",
        summary: "OpenSpec expects 24h default while test asserts 12h",
        suggestion: "Align OpenSpec default window with API handler",
        created_at: "2026-04-18T10:00:00Z",
      },
      {
        category: "none",
        task_key: "VRN-801",
        summary: "No friction",
      },
    ]);

    expect(result.totalEvents).toBe(9);
    // Top 2 hotspots both have count 2; test_guard has higher severity priority than return.
    expect({
      category: result.hotspots[0].category,
      c4Component: result.hotspots[0].c4Component,
      count: result.hotspots[0].count,
      tasks: result.hotspots[0].tasks,
    }).toEqual({
      category: "test_guard",
      c4Component: { id: "desk-api", label: "Desk API" },
      count: 2,
      tasks: ["VRN-803"],
    });
    expect({
      category: result.hotspots[1].category,
      c4Component: result.hotspots[1].c4Component,
      count: result.hotspots[1].count,
      tasks: result.hotspots[1].tasks,
    }).toEqual({
      category: "return",
      c4Component: { id: "mail-ui", label: "Desk UI" },
      count: 2,
      tasks: ["VRN-801", "VRN-802"],
    });
    const conflictHotspot = result.hotspots.find((h) => h.category === "spec_test_conflict");
    expect(conflictHotspot).toBeDefined();
    expect({
      category: conflictHotspot!.category,
      c4Component: conflictHotspot!.c4Component,
      count: conflictHotspot!.count,
      tasks: conflictHotspot!.tasks,
      suggestions: conflictHotspot!.suggestions,
    }).toEqual({
      category: "spec_test_conflict",
      c4Component: { id: "desk-api", label: "Desk API" },
      count: 1,
      tasks: ["VRN-803"],
      suggestions: ["Align OpenSpec default window with API handler"],
    });
  });

  it("resolves C4 components via RealityGraph and reconciles aggregate counts without item details", () => {
    const entity = makeEntity("VRN-810", ["internal/desk/api_metrics.go"]);
    const docs: KnowledgeDoc[] = [
      {
        id: "c4-doc",
        category: "c4",
        code: "C4",
        title: "Arch",
        status: "active",
        updated: "now",
        summary: "C4",
        c4Nodes: SAMPLE_C4_NODES,
      },
    ];
    const graph = buildRealityGraph({ entities: [entity], docs });
    const friction = makeEmptyFriction({
      returns: 3,
      total_events: 3,
      items: [{ kind: "return", task: "VRN-810", summary: "Fix SQL filter", ts: 1_745_000_900 }],
    });

    const result = aggregateShiftFriction(friction, [entity], graph);
    expect(result.totalEvents).toBe(3);
    expect(result.hotspots).toHaveLength(2);
    expect({
      category: result.hotspots[0].category,
      c4Component: result.hotspots[0].c4Component,
      count: result.hotspots[0].count,
    }).toEqual({ category: "return", c4Component: null, count: 2 });
    expect({
      category: result.hotspots[1].category,
      c4Component: result.hotspots[1].c4Component,
      count: result.hotspots[1].count,
      tasks: result.hotspots[1].tasks,
    }).toEqual({
      category: "return",
      c4Component: { id: "desk-api", label: "Desk API" },
      count: 1,
      tasks: ["VRN-810"],
    });
  });

  it("preserves row.events weights from optimization metrics and avoids double-counting categories already present in timeline.friction", () => {
    const friction = makeEmptyFriction({
      returns: 2,
      total_events: 2,
      items: [
        { kind: "return", task: "VRN-801", summary: "Fix boundary", ts: 1_745_000_100 },
        { kind: "return", task: "VRN-802", summary: "Add unit test", ts: 1_745_000_200 },
      ],
    });
    const optReports = mapOptimizationRows([
      {
        kind: "review_return",
        code: "return",
        target: "internal/desk",
        events: 5,
        first_error_events: 2,
        avg_duration_ms: 100,
        total_bytes: 0,
      },
      {
        kind: "hook_block",
        code: "pre_commit_lint",
        target: "web/src",
        events: 7,
        first_error_events: 3,
        avg_duration_ms: 120,
        total_bytes: 0,
      },
    ]);

    expect(optReports.map((r) => ({ category: r.category, count: r.count, source: r.source }))).toEqual([
      { category: "return", count: 5, source: "optimization" },
      { category: "pre_commit_lint", count: 7, source: "optimization" },
    ]);

    const summary = aggregateShiftFriction(friction, [], SAMPLE_C4_NODES, optReports);
    // "return" already covered by timeline.friction (2) is not summed with optimization (5),
    // while uncovered "other" (pre_commit_lint) preserves its real weight of 7.
    expect(summary.totalEvents).toBe(9);
    const byCategory = Object.fromEntries(summary.categories.map((c) => [c.category, c.count]));
    expect(byCategory).toEqual({ other: 7, return: 2 });
    expect(summary.hotspots[0].category).toBe("other");
    expect(summary.hotspots[0].count).toBe(7);
  });
});

describe("buildFrictionTaskDraft", () => {
  it("builds a concise title and structured body with tasks, signals, and recommendation", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const draft = buildFrictionTaskDraft({
      id: "test_guard::desk-api",
      category: "test_guard",
      c4Component: { id: "desk-api", label: "Desk API" },
      count: 3,
      tasks: ["VRN-801", "VRN-803"],
      summaries: ["Assertion weakened in metrics handler"],
      suggestions: [],
      latestTs: 1_745_000_500,
    });
    expect(draft.title).toBe("Reduce shift friction: Test-guard fails in desk-api");
    expect(draft.body).toContain("Category: Test-guard fails (3)");
    expect(draft.body).toContain("C4 component: Desk API (desk-api)");
    expect(draft.body).toContain("Affected tasks: VRN-801, VRN-803");
    expect(draft.body).toContain("- Assertion weakened in metrics handler");
    expect(draft.body).toContain("Suggested fix:");
    expect(draft.c4ComponentId).toBe("desk-api");
    expect(draft.tasks).toEqual(["VRN-801", "VRN-803"]);
  });
});

describe("TodayShiftFriction component", () => {
  it("renders calm empty state with semantic tokens only", () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const html = renderToStaticMarkup(
      <TodayShiftFriction friction={makeEmptyFriction()} onSelectTask={() => {}} />,
    );
    expect(html).toContain('data-today-friction-card="true"');
    expect(html).toContain('data-friction-empty="true"');
    expect(html).toContain("Clean shift");
    expect(html).not.toMatch(/emerald-|amber-|red-|#[0-9a-fA-F]{3,6}/);
  });

  it("renders hotspots, disables action without callback, and invokes onCreateFrictionTask on click", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const entities = [makeEntity("VRN-875", ["web/src/features/desk/today-shift-friction.tsx"])];
    const friction = makeEmptyFriction({
      returns: 2,
      total_events: 2,
      items: [
        { kind: "return", task: "VRN-875", summary: "Expand edge-case tests", ts: 1_745_001_000 },
        { kind: "return", task: "VRN-875", summary: "Use semantic OKLCH tokens", ts: 1_745_001_200 },
      ],
    });

    const staticHtml = renderToStaticMarkup(
      <TodayShiftFriction
        friction={friction}
        entities={entities}
        c4Nodes={SAMPLE_C4_NODES}
        onSelectTask={() => {}}
      />,
    );
    expect(staticHtml).toContain("Топ источников трения смены");
    expect(staticHtml).toContain('data-friction-bar="true"');
    expect(staticHtml).toContain('data-friction-c4="mail-ui"');
    expect(staticHtml).toContain("Создать задачу");
    expect(staticHtml).toMatch(/data-friction-create-task="return::mail-ui"[^>]*disabled=""|disabled=""[^>]*data-friction-create-task="return::mail-ui"/);
    expect(staticHtml).not.toMatch(/emerald-|amber-|red-|#[0-9a-fA-F]{3,6}/);

    const { container, root, cleanup } = mountWithJsdom();
    const created: FrictionTaskDraft[] = [];
    const openedTasks: string[] = [];
    try {
      await React.act(async () => {
        root.render(
          <TodayShiftFriction
            friction={friction}
            entities={entities}
            c4Nodes={SAMPLE_C4_NODES}
            onSelectTask={(code) => openedTasks.push(code)}
            onCreateFrictionTask={(draft) => created.push(draft)}
          />,
        );
      });

      const createBtn = container.querySelector(
        '[data-friction-create-task="return::mail-ui"]',
      ) as HTMLButtonElement | null;
      expect(createBtn).not.toBeNull();
      expect(createBtn!.disabled).toBe(false);

      await React.act(async () => {
        createBtn!.click();
      });

      expect(created).toHaveLength(1);
      expect(created[0].title).toContain("Возвраты");
      expect(created[0].title).toContain("mail-ui");
      expect(created[0].body).toContain("VRN-875");
      expect(created[0].body).toContain("Expand edge-case tests");
      expect(created[0].category).toBe("return");

      const taskBtn = Array.from(container.querySelectorAll("button")).find(
        (btn) => btn.textContent?.trim() === "VRN-875",
      );
      expect(taskBtn).toBeDefined();
      await React.act(async () => {
        taskBtn!.click();
      });
      expect(openedTasks).toEqual(["VRN-875"]);
    } finally {
      await cleanup();
    }
  });

  it("stays fail-safe when live optimization friction fetch fails", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const prevFetch = globalThis.fetch;
    globalThis.fetch = (async () => {
      throw new Error("network down");
    }) as unknown as typeof fetch;

    const { container, root, cleanup } = mountWithJsdom();
    const friction = makeEmptyFriction({
      failed_runs: 1,
      total_events: 1,
      items: [{ kind: "failed_run", task: "VRN-880", summary: "runner timeout", ts: 1_745_002_000 }],
    });
    try {
      await React.act(async () => {
        root.render(
          <TodayShiftFriction friction={friction} isLive onSelectTask={() => {}} />,
        );
      });
      await React.act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 10));
      });
      expect(container.textContent).toContain("Top shift friction sources");
      expect(container.textContent).toContain("VRN-880");
      expect(container.textContent).toContain("runner timeout");
    } finally {
      globalThis.fetch = prevFetch;
      await cleanup();
    }
  });

  it("queries /api/metrics/optimization with the selected windowKey and weights returned events", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const prevFetch = globalThis.fetch;
    const requestedUrls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      requestedUrls.push(url);
      return new Response(
        JSON.stringify({
          top_friction: [
            {
              kind: "hook_block",
              code: "hook_block",
              target: "web/src",
              events: 4,
              first_error_events: 1,
              avg_duration_ms: 50,
              total_bytes: 0,
            },
          ],
        }),
        { status: 200, headers: { "Content-Type": "application/json" } },
      );
    }) as unknown as typeof fetch;

    const { container, root, cleanup } = mountWithJsdom();
    try {
      await React.act(async () => {
        root.render(
          <TodayShiftFriction
            friction={makeEmptyFriction()}
            isLive
            windowKey="6h"
            onSelectTask={() => {}}
          />,
        );
      });
      await React.act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(requestedUrls.some((u) => u.includes("/api/metrics/optimization?window=6h"))).toBe(true);
      expect(container.querySelector('[data-friction-category="other"]')?.textContent).toContain("4");

      await React.act(async () => {
        root.render(
          <TodayShiftFriction
            friction={makeEmptyFriction()}
            isLive
            windowKey="1h"
            onSelectTask={() => {}}
          />,
        );
      });
      await React.act(async () => {
        await new Promise((resolve) => setTimeout(resolve, 20));
      });
      expect(requestedUrls.some((u) => u.includes("/api/metrics/optimization?window=1h"))).toBe(true);
    } finally {
      globalThis.fetch = prevFetch;
      await cleanup();
    }
  });
});

describe("FRICTION_COPY 9-locale completeness", () => {
  const allCategories: ShiftFrictionCategory[] = [
    "return",
    "failed_run",
    "test_guard",
    "spec_test_conflict",
    "waiver",
    "pending_review",
    "other",
  ];

  it("provides complete non-empty copy for all 9 supported locales", () => {
    expect(SUPPORTED_LOCALES).toHaveLength(9);
    for (const meta of SUPPORTED_LOCALES) {
      const copy = FRICTION_COPY[meta.code];
      expect(copy).toBeDefined();
      expect(copy.title.trim().length).toBeGreaterThan(0);
      expect(copy.emptyTitle.trim().length).toBeGreaterThan(0);
      expect(copy.emptyDesc.trim().length).toBeGreaterThan(0);
      expect(copy.createTask.trim().length).toBeGreaterThan(0);
      expect(copy.topHotspots.trim().length).toBeGreaterThan(0);
      expect(copy.unknownComponent.trim().length).toBeGreaterThan(0);
      expect(copy.draftTitlePrefix.trim().length).toBeGreaterThan(0);
      expect(copy.draftInComponent.trim().length).toBeGreaterThan(0);
      expect(copy.draftCategory.trim().length).toBeGreaterThan(0);
      expect(copy.draftComponent.trim().length).toBeGreaterThan(0);
      expect(copy.draftTasks.trim().length).toBeGreaterThan(0);
      expect(copy.draftSignals.trim().length).toBeGreaterThan(0);
      expect(copy.draftRecommendation.trim().length).toBeGreaterThan(0);

      for (const cat of allCategories) {
        expect(copy.categories[cat].trim().length).toBeGreaterThan(0);
        expect(copy.recommendations[cat].trim().length).toBeGreaterThan(0);
      }

      setLocale(meta.code, { persist: false, notifyBridge: false });
      const html = renderToStaticMarkup(
        <TodayShiftFriction friction={makeEmptyFriction()} onSelectTask={() => {}} />,
      );
      expect(html).toContain(copy.title);
      expect(html).toContain(copy.emptyTitle);
    }
  });
});
