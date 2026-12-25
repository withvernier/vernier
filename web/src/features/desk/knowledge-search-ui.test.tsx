import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { RAGSearchResponse } from "@/api/desk/rag";
import type { KnowledgeSpecDocument } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { collectCatalogInvariants } from "@/features/desk/knowledge-invariants-section";
import { KnowledgeRAGSearchResults } from "@/features/desk/knowledge-rag-section";
import { KnowledgeNavigatorSheet } from "@/features/desk/knowledge-sheet";
import { KnowledgeCatalogResults } from "@/features/desk/knowledge-sheet-sections";
import { getLocale, setLocale } from "@/lib/i18n";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

const SAMPLE_SPECS: KnowledgeSpecDocument[] = [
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

const SAMPLE_DOCS: KnowledgeDoc[] = [
  {
    id: "spec-desk-workbench",
    category: "spec",
    code: "openspec/specs/desk-workbench/spec.md",
    title: "desk-workbench",
    status: "Live · main",
    updated: "abc1234",
    summary: "Sliding Desk workbench spec",
    sections: [
      {
        heading: "Invariants",
        body: "INV-007: Nine-locale i18n parity and WCAG AA+ OKLCH themes",
      },
    ],
  },
];

const SAMPLE_RAG_RESULT: RAGSearchResponse = {
  mode: "hybrid",
  hits: [
    {
      uri: "rag://docs/retry.md#backoff",
      source_key: "docs",
      title: "Retry Policy",
      section_path: "Retry > Backoff",
      snippet: "Exponential backoff with jitter.",
      score: 0.92,
      authority: 2,
      trust: "trusted",
      content_sha256: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
    },
    {
      uri: "rag://docs/circuit.md#breaker",
      source_key: "docs",
      title: "Circuit Breaker",
      section_path: "Resilience > Circuit",
      snippet: "Open circuit after 5 consecutive failures.",
      score: 0.85,
      authority: 2,
      trust: "untrusted",
      content_sha256: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
    },
  ],
};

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

function createDomEnv(fetchImpl?: typeof fetch) {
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
    ...(fetchImpl ? { fetch: fetchImpl } : {}),
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    window: dom.window,
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

function setInputValue(win: JSDOM["window"], input: HTMLInputElement, value: string) {
  const setter = Object.getOwnPropertyDescriptor(win.HTMLInputElement.prototype, "value")?.set;
  setter?.call(input, value);
  input.dispatchEvent(new win.Event("input", { bubbles: true }));
}

describe("Knowledge search UI and RAG section unification", () => {
  it("omits the extra OpenSpec source badge above invariants in KnowledgeCatalogResults", () => {
    const invariants = collectCatalogInvariants(SAMPLE_SPECS);
    const html = renderToStaticMarkup(
      <KnowledgeCatalogResults
        filteredDocs={[]}
        invariants={invariants}
        openDocIds={[]}
        isOverlay
        showSource
        onOpenDoc={() => {}}
      />,
    );
    expect(html).toContain('data-knowledge-invariants="true"');
    expect(html).not.toContain('data-knowledge-source="OpenSpec"');
  });

  it("renders KnowledgeRAGSearchResults in a 2-column grid in overlay mode and stacked list in sheet mode", () => {
    const overlayHtml = renderToStaticMarkup(
      <KnowledgeRAGSearchResults result={SAMPLE_RAG_RESULT} isOverlay onOpenDoc={() => {}} />,
    );
    expect(overlayHtml).toContain("md:grid-cols-2");
    expect(overlayHtml).toContain("grid-cols-1");
    expect(overlayHtml).toContain('data-rag-hit="rag://docs/retry.md#backoff"');
    expect(overlayHtml).toContain('data-rag-hit="rag://docs/circuit.md#breaker"');

    const sheetHtml = renderToStaticMarkup(
      <KnowledgeRAGSearchResults result={SAMPLE_RAG_RESULT} onOpenDoc={() => {}} />,
    );
    expect(sheetHtml).not.toContain("md:grid-cols-2");
    expect(sheetHtml).toContain("space-y-1.5");
  });

  it("omits separate invariants block during Knowledge search while matching OpenSpec docs", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const env = createDomEnv();
    const client = new QueryClient();
    const root = createRoot(env.container);
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <KnowledgeNavigatorSheet
              docs={SAMPLE_DOCS}
              specs={SAMPLE_SPECS}
              isLive={false}
              layout="overlay"
              openDocIds={[]}
              onOpenDoc={() => {}}
              onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      // Catalog tab without query still shows invariants section.
      expect(env.container.querySelector('[data-knowledge-invariants="true"]')).not.toBeNull();

      // Typing a query matching an invariant hides the separate invariants block
      // and surfaces the matching OpenSpec document instead.
      const input = env.container.querySelector<HTMLInputElement>("[data-knowledge-catalog-search]")!;
      await React.act(async () => {
        setInputValue(env.window, input, "INV-007");
      });

      const results = env.container.querySelector("[data-knowledge-search-results]")!;
      expect(results).not.toBeNull();
      expect(results.querySelector('[data-knowledge-invariants="true"]')).toBeNull();
      expect(results.textContent).toContain("desk-workbench");
      expect(results.querySelector('[data-knowledge-source="OpenSpec"]')).not.toBeNull();
    } finally {
      await React.act(async () => root.unmount());
      client.clear();
      env.cleanup();
    }
  });

  it("renders unified uppercase RAG section header with count and 2-column grid in overlay search", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const fetchMock = (async (input: RequestInfo | URL) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.toString() : input.url;
      if (url.startsWith("/api/rag/search")) {
        return new Response(JSON.stringify(SAMPLE_RAG_RESULT), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url.startsWith("/api/context-zones")) {
        return new Response(JSON.stringify({ records: [] }), {
          status: 200,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({}), {
        status: 200,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const env = createDomEnv(fetchMock);
    const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
    const root = createRoot(env.container);
    try {
      await React.act(async () => {
        root.render(
          <QueryClientProvider client={client}>
            <KnowledgeNavigatorSheet
              docs={SAMPLE_DOCS}
              specs={SAMPLE_SPECS}
              isLive
              layout="overlay"
              openDocIds={[]}
              onOpenDoc={() => {}}
              onCloseSheet={() => {}}
            />
          </QueryClientProvider>,
        );
      });

      const input = env.container.querySelector<HTMLInputElement>("[data-knowledge-catalog-search]")!;
      await React.act(async () => {
        setInputValue(env.window, input, "retry");
      });

      for (let attempt = 0; attempt < 30 && !env.container.querySelector("[data-rag-hit]"); attempt += 1) {
        await React.act(async () => {
          await new Promise((resolve) => setTimeout(resolve, 25));
        });
      }

      const results = env.container.querySelector("[data-knowledge-search-results]")!;
      expect(results).not.toBeNull();
      expect(results.querySelector('[data-knowledge-invariants="true"]')).toBeNull();

      const ragHeading = Array.from(results.querySelectorAll("h3")).find((el) =>
        el.textContent?.includes("RAG"),
      );
      expect(ragHeading).toBeDefined();
      expect(ragHeading?.className).toContain("uppercase");
      expect(ragHeading?.className).toContain("tracking-wider");
      expect(ragHeading?.textContent).toContain("2");

      const ragGrid = results.querySelector(".md\\:grid-cols-2");
      expect(ragGrid).not.toBeNull();
      expect(ragGrid?.querySelectorAll("[data-rag-hit]").length).toBe(2);
    } finally {
      await React.act(async () => root.unmount());
      client.clear();
      env.cleanup();
    }
  });
});
