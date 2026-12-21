import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { expect, test } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { HTTPRegistryPanel, HTTPResults, type HTTPReport } from "./http-registry";

test("HTTP registry filters by method and path, preserves evidence and separates dynamic calls", () => {
  const route = {
    method: "GET",
    path: "/items/:id",
    status: "matched" as const,
    registrations: [
      {
        server: true,
        method: "GET",
        path: "/items/:id",
        source: { file: "routes.ts", line: 4 },
        handler: {
          file: "api.ts",
          line: 1,
          response: "Count",
          symbol: "count",
        },
      },
    ],
    clients: [{ file: "client.ts", line: 12, components: ["web-ui"] }],
    tests: [{ file: "api.test.ts", symbol: "returns count" }],
    scenarios: [{ file: "spec.md", symbol: "Item count" }],
    snapshot: [
      { index: 2, method: "HEAD", path: "/items/:id", autoHead: true },
    ],
  };
  const report: HTTPReport = {
    coverage: {
      indexed_files: 5,
      partial_parses: 0,
      walk_incomplete: false,
      skipped_files: {},
    },
    routes: [
      route,
      { ...route, method: "POST", status: "code_only", clients: [] },
    ],
    dynamic: [
      {
        source: { file: "dynamic.ts", line: 9 },
        method: "GET",
        path: "",
        server: false,
      },
    ],
    snapshot: "routes.json",
  };
  const html = renderToStaticMarkup(
    <HTTPResults report={report} query="get /ITEMS" />,
  );
  for (const text of [
    "routes.ts:4",
    "api.ts:1",
    "Count",
    "client.ts:12",
    "web-ui",
    "returns count",
    "Item count",
    "routes.json #2",
    "Авто-HEAD",
    "dynamic.ts:9",
  ])
    expect(html).toContain(text);
  expect(html).not.toContain("POST");
  const post = renderToStaticMarkup(
    <HTTPResults report={report} query="POST" />,
  );
  expect(post).toContain("Нет в снимке");
  expect(post).toContain("Клиент неизвестен");
});

test("HTTPResults filters drift-only routes and renders EmptyState with reset action when 0 match", () => {
  const matchedRoute = {
    method: "GET",
    path: "/health",
    status: "matched" as const,
    registrations: [],
    clients: [{ file: "client.ts", line: 1 }],
    tests: [],
    scenarios: [],
    snapshot: [],
  };
  const driftRoute = {
    method: "DELETE",
    path: "/items/:id",
    status: "code_only" as const,
    registrations: [],
    clients: [],
    tests: [],
    scenarios: [],
    snapshot: [],
  };
  const clientOnlyRoute = {
    method: "PATCH",
    path: "/items/:id",
    status: "client_only" as const,
    registrations: [],
    clients: [{ file: "web.ts", line: 42 }],
    tests: [],
    scenarios: [],
    snapshot: [],
  };
  const mixedReport: HTTPReport = {
    coverage: {
      indexed_files: 3,
      partial_parses: 0,
      walk_incomplete: false,
      skipped_files: {},
    },
    routes: [matchedRoute, driftRoute, clientOnlyRoute],
    dynamic: [],
    snapshot: "routes.json",
  };

  const driftHtml = renderToStaticMarkup(
    <HTTPResults report={mixedReport} query="" driftOnly />,
  );
  expect(driftHtml).toContain("DELETE");
  expect(driftHtml).toContain("PATCH");
  expect(driftHtml).toContain("Нет в снимке");
  expect(driftHtml).toContain("Без регистрации");
  expect(driftHtml).not.toContain("/health");
  expect(driftHtml).toContain('data-slot="badge"');

  const cleanReport: HTTPReport = {
    ...mixedReport,
    routes: [matchedRoute],
  };
  const emptyDriftHtml = renderToStaticMarkup(
    <HTTPResults
      report={cleanReport}
      query=""
      driftOnly
      onResetFilters={() => {}}
    />,
  );
  expect(emptyDriftHtml).toContain('data-slot="empty-state"');
  expect(emptyDriftHtml).toContain('data-http-empty-state="true"');
  expect(emptyDriftHtml).toContain("Маршруты не найдены");
  expect(emptyDriftHtml).toContain("Расхождений и дрейфа маршрутов не обнаружено.");
  expect(emptyDriftHtml).toContain('data-http-reset-filters="true"');
  expect(emptyDriftHtml).toContain("Сбросить фильтры");
});

test("HTTPRegistryPanel toggles drift-only filter interactively and resets from EmptyState", async () => {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const prev = new Map<string, PropertyDescriptor | undefined>();
  const globals: Record<string, unknown> = {
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    SVGElement: dom.window.SVGElement,
    Element: dom.window.Element,
    Node: dom.window.Node,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    IS_REACT_ACT_ENVIRONMENT: true,
  };
  for (const [k, v] of Object.entries(globals)) {
    prev.set(k, Object.getOwnPropertyDescriptor(globalThis, k));
    Object.defineProperty(globalThis, k, { value: v, configurable: true, writable: true });
  }

  const report: HTTPReport = {
    coverage: {
      indexed_files: 2,
      partial_parses: 0,
      walk_incomplete: false,
      skipped_files: {},
    },
    routes: [
      {
        method: "GET",
        path: "/ok",
        status: "matched",
        registrations: [],
        clients: [{ file: "c.ts", line: 1 }],
        tests: [],
        scenarios: [],
        snapshot: [],
      },
    ],
    dynamic: [],
    snapshot: "routes.json",
  };
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Number.POSITIVE_INFINITY } },
  });
  qc.setQueryData(["http-registry"], report);

  const container = dom.window.document.getElementById("root")!;
  const root = createRoot(container);

  try {
    await React.act(async () => {
      root.render(
        <QueryClientProvider client={qc}>
          <HTTPRegistryPanel />
        </QueryClientProvider>,
      );
    });

    const toggle = container.querySelector('[data-http-drift-toggle="true"]') as HTMLButtonElement | null;
    expect(toggle).not.toBeNull();
    expect(toggle!.getAttribute("aria-pressed")).toBe("false");
    expect(container.querySelector('[data-slot="input"]')).not.toBeNull();
    expect(container.textContent).toContain("/ok");
    expect(container.querySelector('[data-http-empty-state="true"]')).toBeNull();

    await React.act(async () => {
      toggle!.click();
    });
    expect(toggle!.getAttribute("aria-pressed")).toBe("true");
    expect(container.querySelector('[data-http-empty-state="true"]')).not.toBeNull();

    const resetBtn = container.querySelector('[data-http-reset-filters="true"]') as HTMLButtonElement | null;
    expect(resetBtn).not.toBeNull();
    await React.act(async () => {
      resetBtn!.click();
    });
    expect(toggle!.getAttribute("aria-pressed")).toBe("false");
    expect(container.querySelector('[data-http-empty-state="true"]')).toBeNull();
    expect(container.textContent).toContain("/ok");

    await React.act(async () => {
      root.unmount();
    });
  } finally {
    for (const [k, desc] of prev.entries()) {
      if (desc) Object.defineProperty(globalThis, k, desc);
      else Reflect.deleteProperty(globalThis, k);
    }
    dom.window.close();
  }
});
