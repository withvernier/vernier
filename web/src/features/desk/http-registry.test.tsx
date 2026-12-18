import { expect, test } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { HTTPResults, type HTTPReport } from "./http-registry";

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
