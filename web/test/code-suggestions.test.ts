import { expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { createElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { getGetStateQueryKey } from "@/api/generated/desk";
import {
  codeHistoryKey, collectCodeSuggestions, recordOpenedCode, useCodeSuggestions,
} from "@/features/search/code-suggestions";

const task = {
  kind: "work" as const, code: "VRN-17", state: "results_due",
  runs: [{ id: 5, part: "R2", branch: "feat/x", base: "head", root: "/checkout" }],
  parts: [
    { key: "R1", state: "open", text: "", requiredChecks: [], paths: ["other.go"] },
    { key: "R2", state: "open", text: "", requiredChecks: [], paths: ["src/main.go", "desk.swift"] },
  ],
};

it("includes only exact code paths for active parts, preferring the agent over duplicate opens", () => {
  expect(collectCodeSuggestions([task], ["src/main.go", "web/view.tsx", "web/view.tsx"])).toEqual([
    { path: "src/main.go", detail: task.code, group: "agent" },
    { path: "desk.swift", detail: task.code, group: "agent" },
    { path: "web/view.tsx", group: "opened" },
  ]);
  expect(collectCodeSuggestions([
    { ...task, runs: [] }, { ...task, closedStatus: "closed" }, { ...task, state: "evidence_complete" },
    { ...task, parts: [task.parts[0]] },
  ], [])).toEqual([]);
});

it("skips unsafe, generated and non-code paths in both suggestion groups", () => {
  const paths = ["", "../secrets.go", "bin/", "src/*.go", "web/src/api/generated/client.ts",
    ".git/hooks/save.sh", "dist/app.js", "README.md", "lib.min.js", "/tmp/file.go", "a%2fb.py"];
  expect(collectCodeSuggestions([{ ...task, parts: [{ ...task.parts[1], paths }] }], paths)).toEqual([]);
});

it("scopes recent files to the project, repository and branch and remembers only the most recent paths", () => {
  const snapshot = { project: "same", projectId: "p1", repositoryId: "r1", active_branch: "main" };
  const key = codeHistoryKey(snapshot);
  const client = new QueryClient();
  const storage = new Map<string, string>();
  const original = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  Object.defineProperty(globalThis, "localStorage", { configurable: true, value: {
    getItem: (k: string) => storage.get(k) ?? null,
    setItem: (k: string, value: string) => storage.set(k, value),
  } });
  try {
    for (let i = 0; i < 10; i++) recordOpenedCode(client, key, `src/${i}.go`);
    recordOpenedCode(client, key, "src/7.go");
    recordOpenedCode(client, key, "../secret.go");
    const expected = [7, 9, 8, 6, 5, 4, 3, 2].map(n => `src/${n}.go`);
    expect(client.getQueryData([key])).toEqual(expected);
    expect([...storage.values()]).toEqual([JSON.stringify(expected)]);
    client.clear();
    function Suggestions() {
      return useCodeSuggestions(true, []).suggestions.map(item => item.path).join(",");
    }
    function render(scope: typeof snapshot) {
      client.setQueryData(getGetStateQueryKey(), scope);
      return renderToStaticMarkup(createElement(QueryClientProvider, { client }, createElement(Suggestions)));
    }
    expect(render(snapshot)).toBe(expected.join(","));
    expect(render({ ...snapshot, projectId: "p2" })).toBe("");
    expect(render({ ...snapshot, repositoryId: "r2" })).toBe("");
    expect(render({ ...snapshot, active_branch: "feature" })).toBe("");
  } finally {
    client.clear();
    if (original) Object.defineProperty(globalThis, "localStorage", original);
    else Reflect.deleteProperty(globalThis, "localStorage");
  }
});
