import type { C4Node } from "@/data/mock-desk-types";
import type { GraphEdge } from "./types";

export type ComponentTestTraces = ReadonlyMap<string, ReadonlySet<string>>;

export function componentTestPath(path: string): string {
  const relative = path.trim().replace(/^\.\//, "");
  if (
    relative.startsWith("/") ||
    relative.endsWith("/") ||
    relative.split("/").includes("..")
  ) {
    return "";
  }
  return relative;
}

export function indexComponentTestTraces(
  components: C4Node[],
): ComponentTestTraces {
  const byPath = new Map<string, Set<string>>();
  for (const component of components) {
    for (const trace of component.traces ?? []) {
      const path = componentTestPath(trace.test.split("#", 1)[0]);
      if (!path) continue;
      const matches = byPath.get(path) ?? new Set<string>();
      matches.add(component.id);
      byPath.set(path, matches);
    }
  }
  return byPath;
}

export function* componentTestEdges(
  from: string,
  paths: readonly string[],
  byPath: ComponentTestTraces,
  integrity: GraphEdge["integrity"],
): Generator<Omit<GraphEdge, "id">> {
  if (byPath.size === 0) return;
  const uniquePaths = new Set(paths.map(componentTestPath).filter(Boolean));
  const matches = new Map<string, { weight: number; locator: string }>();
  for (const path of uniquePaths) {
    const components = byPath.get(path);
    if (!components) continue;
    // A selected path contributes its share once, split across its components.
    const share = 1 / (uniquePaths.size * components.size);
    for (const component of components) {
      const entry = matches.get(component);
      if (entry) entry.weight += share;
      else matches.set(component, { weight: share, locator: path });
    }
  }
  for (const [component, { weight, locator }] of matches) {
    yield {
      from,
      to: `c4:${component}`,
      kind: "tests_component",
      forwardLabel: "проверяет компонент",
      reverseLabel: "проверяется тестом",
      tier: "declared",
      weight,
      provenance: { source: "architecture.yaml", locator },
      integrity,
      confidentiality: "public",
    };
  }
}
