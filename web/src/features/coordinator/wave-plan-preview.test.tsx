import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { getLocale, type Locale, SUPPORTED_LOCALES, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { ChatLiveAgentsDock } from "./chat-live-agents-dock";
import type { CoordinatorStatusResponse, Dispatch } from "./types";
import {
  computeLocalWavePlan,
  getWavePlanCopy,
  WAVE_PLAN_COPY,
  type WavePlanCopy,
  WavePlanPreview,
  type WavePlanRequest,
  type WavePlanResponse,
} from "./wave-plan-preview";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const raf = (cb: FrameRequestCallback) => setTimeout(() => cb(Date.now()), 0) as unknown as number;
  const caf = (id: number) => clearTimeout(id);
  dom.window.requestAnimationFrame = raf;
  dom.window.cancelAnimationFrame = caf;

  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    Window: dom.window.Window,
    Document: dom.window.Document,
    HTMLElement: dom.window.HTMLElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    HTMLInputElement: dom.window.HTMLInputElement,
    HTMLTextAreaElement: dom.window.HTMLTextAreaElement,
    SVGElement: dom.window.SVGElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    requestAnimationFrame: raf,
    cancelAnimationFrame: caf,
    IS_REACT_ACT_ENVIRONMENT: true,
  });

  const container = dom.window.document.getElementById("root")!;
  let root: Root | null = null;
  return {
    dom,
    container,
    async render(el: React.ReactElement) {
      if (!root) root = createRoot(container);
      await React.act(async () => {
        root?.render(el);
      });
    },
    async cleanup() {
      if (root) {
        await React.act(async () => {
          root?.unmount();
        });
        root = null;
      }
      restore();
      dom.window.close();
    },
  };
}

function makeDispatch(overrides: Partial<Dispatch> = {}): Dispatch {
  return {
    id: 501,
    task_key: "VRN-877",
    part_key: "R1",
    task_title: "Wave plan preview",
    plan_version: 1,
    profile_id: "codex",
    status: "running",
    priority: 1,
    created_at: "2026-12-21T15:00:00Z",
    started_at: "2026-12-21T15:01:00Z",
    updated_at: "2026-12-21T15:02:00Z",
    paths: ["web/src/features/coordinator/wave-plan-preview.tsx"],
    ...overrides,
  };
}

describe("computeLocalWavePlan", () => {
  it("keeps disjoint workers in 1 parallel layer with recommend_sequential=false", () => {
    const plan = computeLocalWavePlan({
      task_key: "VRN-877",
      part: "R1",
      workers: [
        { label: "worker-b", allowed_paths: ["internal/routes/b.go"] },
        { label: "worker-a", allowed_paths: ["./internal/runtime/a.go", "internal/runtime/a.go"] },
        { label: "spoke-ro", role: "quarantine_spoke", allowed_paths: ["ignored/path.go"] },
      ],
    });

    expect(plan.overlaps).toEqual([]);
    expect(plan.recommend_sequential).toBe(false);
    expect(plan.suggested_layers).toEqual([["spoke-ro", "worker-a", "worker-b"]]);
    expect(plan.workers[0].allowed_paths).toEqual([]);
    expect(plan.workers[1].allowed_paths).toEqual(["internal/runtime/a.go"]);
    expect(plan.convention_block).toContain("## Wave Shared Convention Block");
    expect(plan.convention_block).toContain("- Task: VRN-877");
    expect(plan.convention_block).toContain("| worker-a | wave_worker |");
    expect(plan.convention_block).toContain("| spoke-ro | quarantine_spoke |");
  });

  it("detects exact, nested, and glob overlaps and splits conflicting workers into 2+ layers", () => {
    const cases: Array<{ name: string; a: string; b: string; kind: "exact" | "nested" | "glob" }> = [
      { name: "exact", a: "internal/a/foo.go", b: "internal/a/foo.go", kind: "exact" },
      { name: "nested dir", a: "internal/a/", b: "internal/a/sub/bar.go", kind: "nested" },
      { name: "glob vs file", a: "internal/a/*.go", b: "internal/a/foo.go", kind: "glob" },
      { name: "glob vs glob", a: "internal/a/**/*.go", b: "internal/a/f*.go", kind: "glob" },
    ];

    for (const tc of cases) {
      const plan = computeLocalWavePlan({
        workers: [
          { label: "w1", allowed_paths: [tc.a] },
          { label: "w2", allowed_paths: [tc.b] },
          { label: "w3", allowed_paths: ["internal/clean/other.go"] },
        ],
      });

      expect({ case: tc.name, seq: plan.recommend_sequential }).toEqual({ case: tc.name, seq: true });
      expect({ case: tc.name, kinds: plan.overlaps.map((o) => o.kind) }).toEqual({
        case: tc.name,
        kinds: [tc.kind],
      });
      expect(plan.overlaps[0].left_worker).toBe("w1");
      expect(plan.overlaps[0].right_worker).toBe("w2");
      expect(plan.overlaps[0].worker_a).toBe("w1");
      expect(plan.overlaps[0].worker_b).toBe("w2");
      expect(plan.suggested_layers.length).toBeGreaterThanOrEqual(2);
      expect(plan.suggested_layers).toEqual([["w1", "w3"], ["w2"]]);
    }
  });

  it("deduplicates identical worker labels deterministically", () => {
    const plan = computeLocalWavePlan({
      workers: [
        { label: "alpha", allowed_paths: ["web/src/a.ts"] },
        { label: "alpha", allowed_paths: ["web/src/a.ts"] },
        { label: "alpha", allowed_paths: ["web/src/b.ts"] },
      ],
    });

    expect(plan.workers.map((w) => w.label)).toEqual(["alpha", "alpha#2", "alpha#3"]);
    expect(plan.overlaps.length).toBe(1);
    expect(plan.overlaps[0].left_worker).toBe("alpha");
    expect(plan.overlaps[0].right_worker).toBe("alpha#2");
    expect(plan.recommend_sequential).toBe(true);
    expect(plan.suggested_layers).toEqual([["alpha", "alpha#3"], ["alpha#2"]]);
  });

  it("handles invalid glob patterns like [z-a], [^], and unclosed [ without throwing and matches glob suffixes accurately", () => {
    expect(() =>
      computeLocalWavePlan({
        workers: [
          { label: "w1", allowed_paths: ["internal/a/[z-a].go", "internal/b/[^].go", "internal/c/foo[bar"] },
          { label: "w2", allowed_paths: ["internal/a/m.go", "internal/b/x.go", "internal/c/foo[baz"] },
        ],
      }),
    ).not.toThrow();

    const suffixOverlap = computeLocalWavePlan({
      workers: [
        { label: "w1", allowed_paths: ["internal/a/*.go"] },
        { label: "w2", allowed_paths: ["internal/a/*foo.go"] },
      ],
    });
    expect(suffixOverlap.overlaps).toHaveLength(1);
    expect(suffixOverlap.overlaps[0].kind).toBe("glob");

    const suffixDisjoint = computeLocalWavePlan({
      workers: [
        { label: "w1", allowed_paths: ["internal/a/*.go"] },
        { label: "w2", allowed_paths: ["internal/a/*.ts"] },
      ],
    });
    expect(suffixDisjoint.overlaps).toHaveLength(0);
  });
});

describe("WavePlanPreview interactive UI", () => {
  it("invokes planWaveFn, renders DAG layers, collision badges, and toggles Shared Convention Block", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    const received: WavePlanRequest[] = [];
    const mockResponse: WavePlanResponse = {
      task_key: "VRN-877",
      part: "R1",
      workers: [
        { label: "w1", role: "wave_worker", allowed_paths: ["web/src/a.tsx"] },
        { label: "w2", role: "wave_worker", allowed_paths: ["web/src/a.tsx"] },
        { label: "w3", role: "wave_worker", allowed_paths: ["web/src/c.tsx"] },
      ],
      overlaps: [
        {
          worker_a: "w1",
          worker_b: "w2",
          path_a: "web/src/a.tsx",
          path_b: "web/src/a.tsx",
          kind: "exact",
        },
        {
          left_worker: "w1",
          right_worker: "w2",
          left_path: "web/src/",
          right_path: "web/src/a.tsx",
          kind: "nested",
        },
        {
          left_worker: "w1",
          right_worker: "w2",
          left_path: "web/src/*.tsx",
          right_path: "web/src/a.tsx",
          kind: "glob",
        },
      ],
      suggested_layers: [["w1", "w3"], ["w2"]],
      recommend_sequential: true,
      convention_block: "## Wave Shared Convention Block\n- Task: VRN-877\n- Workers: 3",
    };

    try {
      await env.render(
        React.createElement(WavePlanPreview, {
          enabled: true,
          taskKey: "VRN-877",
          part: "R1",
          activeWorkers: [
            { label: "w1", allowedPaths: ["web/src/a.tsx"] },
            { label: "w2", allowedPaths: ["web/src/a.tsx"] },
          ],
          planWaveFn: async (req) => {
            received.push(req);
            return mockResponse;
          },
        }),
      );

      // Compute plan via injected planWaveFn
      const computeBtn = env.container.querySelector<HTMLButtonElement>('[data-wave-compute="true"]');
      expect(computeBtn).not.toBeNull();
      await React.act(async () => {
        computeBtn?.click();
      });

      expect(received.length).toBe(1);
      expect(received[0].task_key).toBe("VRN-877");
      expect(received[0].workers.map((w) => w.label)).toEqual(["w1", "w2"]);

      // DAG layers & recommendation
      expect(env.container.querySelector('[data-wave-recommend-sequential="true"]')?.textContent).toContain(
        "Рекомендуется последовательный запуск",
      );
      expect(env.container.querySelector('[data-wave-layer="1"]')?.textContent).toContain("Слой 1");
      expect(env.container.querySelector('[data-wave-layer="2"]')?.textContent).toContain("Слой 2");
      expect(env.container.querySelector('[data-wave-overlap-kind="exact"]')).not.toBeNull();
      expect(env.container.querySelector('[data-wave-overlap-kind="nested"]')).not.toBeNull();
      expect(env.container.querySelector('[data-wave-overlap-kind="glob"]')).not.toBeNull();

      // Shared Convention Block collapsed by default, expands on toggle click
      expect(env.container.querySelector('[data-wave-convention-content="true"]')).toBeNull();
      const convToggle = env.container.querySelector<HTMLButtonElement>('[data-wave-convention-toggle="true"]');
      expect(convToggle?.getAttribute("aria-expanded")).toBe("false");
      await React.act(async () => {
        convToggle?.click();
      });
      expect(convToggle?.getAttribute("aria-expanded")).toBe("true");
      expect(env.container.querySelector('[data-wave-convention-content="true"]')?.textContent).toContain(
        "## Wave Shared Convention Block",
      );
    } finally {
      await env.cleanup();
    }
  });

  it("renders safe parallel badge when recommend_sequential is false and supports adding/seeding workers", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    try {
      await env.render(
        React.createElement(WavePlanPreview, {
          enabled: false,
          activeWorkers: [{ label: "active-1", allowedPaths: ["internal/x/a.go"] }],
          initialWorkers: [
            { label: "w-left", allowedPaths: ["web/src/left.ts"] },
            { label: "w-right", allowedPaths: ["web/src/right.ts"] },
          ],
        }),
      );

      // Add a worker row
      const addBtn = env.container.querySelector<HTMLButtonElement>('[data-wave-add-worker="true"]');
      await React.act(async () => {
        addBtn?.click();
      });
      expect(env.container.querySelectorAll("[data-wave-worker-row]").length).toBe(3);

      // Seed from active workers
      const seedBtn = env.container.querySelector<HTMLButtonElement>('[data-wave-seed-active="true"]');
      await React.act(async () => {
        seedBtn?.click();
      });
      expect(env.container.querySelectorAll("[data-wave-worker-row]").length).toBe(1);

      // Compute locally in offline mode
      const computeBtn = env.container.querySelector<HTMLButtonElement>('[data-wave-compute="true"]');
      await React.act(async () => {
        computeBtn?.click();
      });
      expect(env.container.querySelector('[data-wave-safe-parallel="true"]')?.textContent).toContain(
        "Safe parallel launch",
      );
      expect(env.container.textContent).not.toMatch(/[А-Яа-яЁё]/);
    } finally {
      await env.cleanup();
    }
  });

  it("surfaces 400 server errors in live mode without falling back to local plan and omits extra worker label field on the wire", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    const prevFetch = globalThis.fetch;
    let sentBody: Record<string, unknown> | null = null;
    globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      sentBody = JSON.parse(String(init?.body ?? "{}")) as Record<string, unknown>;
      return new Response(
        JSON.stringify({ title: "Bad Request", detail: "too many workers (max 32)" }),
        { status: 400, headers: { "Content-Type": "application/problem+json" } },
      );
    }) as unknown as typeof fetch;

    try {
      await env.render(
        React.createElement(WavePlanPreview, {
          enabled: true,
          taskKey: "VRN-894",
          part: "R1",
          initialWorkers: [
            { label: "w-1", allowedPaths: ["web/src/a.ts"] },
            { label: "w-2", allowedPaths: ["web/src/b.ts"] },
          ],
        }),
      );

      const computeBtn = env.container.querySelector<HTMLButtonElement>('[data-wave-compute="true"]');
      await React.act(async () => {
        computeBtn?.click();
      });

      expect(sentBody).not.toBeNull();
      const sentWorkers = (sentBody as unknown as { workers: Record<string, unknown>[] }).workers;
      expect(sentWorkers).toHaveLength(2);
      expect("label" in sentWorkers[0]).toBe(false);
      expect(sentWorkers[0].holder).toBe("w-1");

      const errorEl = env.container.querySelector('[data-wave-plan-error="true"]');
      expect(errorEl?.textContent).toContain("too many workers (max 32)");
      expect(env.container.querySelector('[data-wave-plan-result="true"]')).toBeNull();
    } finally {
      globalThis.fetch = prevFetch;
      await env.cleanup();
    }
  });

  it("renders plan.reason and plan.package_coupling even when overlaps is empty", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    const coupledPlan: WavePlanResponse = {
      task_key: "VRN-894",
      part: "R1",
      workers: [
        { label: "w1", role: "wave_worker", allowed_paths: ["internal/desk/a.go"] },
        { label: "w2", role: "wave_worker", allowed_paths: ["internal/desk/b.go"] },
      ],
      overlaps: [],
      suggested_layers: [["w1"], ["w2"]],
      recommend_sequential: true,
      package_coupling: 0.75,
      reason: "High shared package coupling across internal/desk",
      convention_block: "## Wave Shared Convention Block",
    };

    try {
      await env.render(
        React.createElement(WavePlanPreview, {
          enabled: true,
          initialPlan: coupledPlan,
        }),
      );

      expect(env.container.querySelector('[data-wave-recommend-sequential="true"]')).not.toBeNull();
      expect(env.container.querySelector('[data-wave-package-coupling="0.75"]')?.textContent).toContain("75%");
      expect(env.container.querySelector('[data-wave-plan-reason="true"]')?.textContent).toContain(
        "High shared package coupling across internal/desk",
      );
    } finally {
      await env.cleanup();
    }
  });
});

describe("ChatLiveAgentsDock Wave Plan Preview integration", () => {
  it("toggles WavePlanPreview from the dock header while preserving idle selector and text", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const idleStatus: CoordinatorStatusResponse = {
      mode: "suggest",
      max_parallel: 3,
      wave_budget: 10,
      wave_used: 0,
      default_profile: "codex",
      paused_by_breaker: false,
      rev: 1,
      active_count: 0,
      ready_count: 0,
      stalled_count: 0,
      total_active_runs: 0,
      dispatches: [],
      manual_runs: [],
      waiting: [],
      runners: [],
    };

    const ssrIdle = renderToStaticMarkup(
      React.createElement(ChatLiveAgentsDock, {
        status: idleStatus,
        runners: [],
        defaultProfile: "codex",
        enabled: true,
        busyAction: null,
      }),
    );
    expect(ssrIdle).toContain('data-chat-live-dock="true"');
    expect(ssrIdle).toContain("Агенты не запущены");
    expect(ssrIdle).not.toContain('data-chat-dock-wave-plan-toggle="true"');
    expect(ssrIdle).not.toContain('data-chat-dock-wave-plan-panel="true"');
    expect(ssrIdle).not.toContain('data-wave-plan-preview="true"');

    const env = createDomEnv();
    try {
      const activeStatus: CoordinatorStatusResponse = {
        ...idleStatus,
        active_count: 1,
        total_active_runs: 1,
        dispatches: [makeDispatch()],
      };
      await env.render(
        React.createElement(ChatLiveAgentsDock, {
          status: activeStatus,
          runners: [],
          defaultProfile: "codex",
          enabled: true,
          busyAction: null,
        }),
      );

      expect(env.container.querySelector('[data-chat-live-dock="true"]')).not.toBeNull();
      expect(
        env.container
          .querySelector('[data-chat-live-dock="true"]')
          ?.getAttribute("data-chat-dock-active-count"),
      ).toBe("1");
      expect(env.container.querySelector('[data-chat-dock-wave-plan-toggle="true"]')).toBeNull();
      expect(env.container.querySelector('[data-chat-dock-wave-plan-panel="true"]')).toBeNull();
      expect(env.container.querySelector('[data-wave-plan-preview="true"]')).toBeNull();
    } finally {
      await env.cleanup();
    }
  });
});

describe("WavePlanPreview 9-locale dictionary completeness", () => {
  const expectedLocales: readonly Locale[] = [
    "en",
    "ru",
    "de",
    "es",
    "fr",
    "ja",
    "ko",
    "pt-BR",
    "zh-CN",
  ];

  it("provides non-empty translations for all 9 supported locales without falling back to English copy", () => {
    const supportedCodes = SUPPORTED_LOCALES.map((m) => m.code);
    for (const code of expectedLocales) {
      expect(supportedCodes).toContain(code);
      const copy = getWavePlanCopy(code);
      expect(copy).toBe(WAVE_PLAN_COPY[code]);
      for (const [key, value] of Object.entries(copy) as Array<[keyof WavePlanCopy, string]>) {
        expect({ locale: code, key, nonEmpty: value.trim().length > 0 }).toEqual({
          locale: code,
          key,
          nonEmpty: true,
        });
      }
      if (code !== "en") {
        expect(copy.triggerLabel).not.toBe(WAVE_PLAN_COPY.en.triggerLabel);
        expect(copy.title).not.toBe(WAVE_PLAN_COPY.en.title);
        expect(copy.computePlan).not.toBe(WAVE_PLAN_COPY.en.computePlan);
        expect(copy.layerPrefix).not.toBe(WAVE_PLAN_COPY.en.layerPrefix);
        expect(copy.safeParallel).not.toBe(WAVE_PLAN_COPY.en.safeParallel);
        expect(copy.recommendSequential).not.toBe(WAVE_PLAN_COPY.en.recommendSequential);
      }
    }
  });
});
