import { expect, test } from "bun:test";
import type { C4Node, KnowledgeDoc } from "@/data/mock-desk-types";
import {
  buildRealityGraph,
  extractAffectedPlanContext,
  selectForwardHorizon,
} from "@/lib/reality-graph";
import { makeEntity } from "./fixtures";

const testPath = "apps/backend/__tests__/map-list-viewport-scope.test.ts";
const implementationPath = "apps/backend/routes/geo.ts";
const trace = (test: string) => ({
  file: implementationPath,
  symbol: "search",
  test,
});
const component = (
  id: string,
  codePaths: string[],
  traces?: C4Node["traces"],
): C4Node => ({
  id,
  label: id,
  tech: "TypeScript",
  layer: "core",
  codePaths,
  traces,
});
const docs: KnowledgeDoc[] = [
  {
    category: "c4",
    id: "c4",
    code: "C4",
    title: "Тестовая архитектура",
    status: "live",
    updated: "2026-12-17",
    summary: "",
    c4Nodes: [
      component("backend", ["apps/backend"]),
      component(
        "geo-routes",
        [implementationPath],
        [
          trace(testPath + "#tests viewport scope"),
          trace("./" + testPath + "#duplicate case"),
        ],
      ),
      component("viewport", [], [trace(testPath)]),
    ],
    relations: [],
  },
];

function horizon(
  graph: ReturnType<typeof buildRealityGraph>,
  anchorNodeId: string,
) {
  return selectForwardHorizon(graph, {
    anchorNodeId,
    openTrailNodeIds: [],
    lens: "architecture",
    nowMs: Date.parse("2026-12-17T00:00:00Z"),
  }).allItems;
}

test("links task and plan to each traced component without double weighting a test file", () => {
  const task = makeEntity({
    code: "VRN-801",
    number: 801,
    hasDiff: true,
    paths: ["./" + testPath, testPath],
    parts: [
      {
        key: "R1",
        text: "Сценарий",
        state: "open",
        requiredChecks: [],
        paths: [testPath],
      },
    ],
  });
  const graph = buildRealityGraph({ entities: [task], docs });
  const testEdges = [...graph.edgesById.values()].filter(
    (edge) => edge.kind === "tests_component",
  );
  expect(testEdges.map((edge) => [edge.from, edge.to, edge.weight])).toEqual([
    ["task:VRN-801", "c4:geo-routes", 0.5],
    ["task:VRN-801", "c4:viewport", 0.5],
    ["plan:VRN-801", "c4:geo-routes", 0.5],
    ["plan:VRN-801", "c4:viewport", 0.5],
  ]);
  for (const edge of testEdges) {
    expect(edge.tier).toBe("declared");
    expect(edge.provenance).toEqual({
      source: "architecture.yaml",
      locator: testPath,
    });
    expect(
      horizon(graph, edge.from).find((item) => item.node.id === edge.to)
        ?.relationLabel,
    ).toBe("проверяет компонент");
    expect(
      horizon(graph, edge.to).find((item) => item.node.id === edge.from)
        ?.relationLabel,
    ).toBe("проверяется тестом");
  }
  expect(
    [...graph.edgesById.values()].some(
      (edge) => edge.kind === "touches_component",
    ),
  ).toBe(false);
  expect(
    extractAffectedPlanContext(task, graph).c4.map((item) => item.id),
  ).toEqual(["geo-routes", "viewport"]);
  const graphWithoutTask = buildRealityGraph({ entities: [], docs });
  expect(
    extractAffectedPlanContext(task, graphWithoutTask).c4.map(
      (item) => item.id,
    ),
  ).toEqual(["geo-routes", "viewport"]);
});

test("matches the complete path and keeps real implementation changes separate", () => {
  const routeTask = makeEntity({
    code: "VRN-802",
    number: 802,
    paths: [implementationPath, testPath],
  });
  const otherTask = makeEntity({
    code: "VRN-803",
    number: 803,
    paths: ["other/" + testPath.split("/").at(-1), testPath + ".backup"],
  });
  const graph = buildRealityGraph({ entities: [routeTask, otherTask], docs });
  const links = [...graph.edgesById.values()].filter(
    (edge) => edge.from === "task:VRN-802",
  );
  expect(links.map((edge) => [edge.kind, edge.to])).toEqual([
    ["touches_component", "c4:geo-routes"],
    ["tests_component", "c4:geo-routes"],
    ["tests_component", "c4:viewport"],
  ]);
  expect(
    [...graph.edgesById.values()].some(
      (edge) => edge.from === "task:VRN-803" && edge.kind === "tests_component",
    ),
  ).toBe(false);
});

test("retains external provenance without turning test traces into verified proof", () => {
  const task = makeEntity({
    code: "VRN-804",
    number: 804,
    origin: "external_ai",
    paths: [testPath],
  });
  const graph = buildRealityGraph({ entities: [task], docs });
  const edges = graph.adjByNodeId.get("task:VRN-804") ?? [];
  expect(edges.map((edge) => [edge.kind, edge.tier, edge.integrity])).toEqual([
    ["tests_component", "declared", "untrusted"],
    ["tests_component", "declared", "untrusted"],
  ]);
});
