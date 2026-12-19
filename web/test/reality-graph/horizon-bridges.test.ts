import { expect, test } from "bun:test";
import { isBridgeAllowed } from "@/lib/reality-graph/horizon-bridges";
import type { EdgeKind, GraphEdge, GraphNode, NodeKind } from "@/lib/reality-graph/types";

const node = (kind: NodeKind, isArchived = false) =>
  ({ kind, isArchived, integrity: "trusted" }) as GraphNode;
const edge = (kind: EdgeKind, tier: GraphEdge["tier"] = "verified") =>
  ({ kind, tier, integrity: "trusted" }) as GraphEdge;

test("architecture links require two trusted explicit edges and a trusted middle", () => {
  const path = [node("task"), edge("touches_component"), node("c4_component"),
    edge("governs_component"), node("adr")] as const;
  expect(isBridgeAllowed(...path)).toBe(true);
  const [u, first, mid, second, v] = path;
  expect(isBridgeAllowed(u, first, { ...mid, integrity: "untrusted" }, second, v)).toBe(false);
  for (const change of [{ tier: "inferred" }, { integrity: "untrusted" }] as const) {
    expect(isBridgeAllowed(u, { ...first, ...change }, mid, second, v)).toBe(false);
    expect(isBridgeAllowed(u, first, mid, { ...second, ...change }, v)).toBe(false);
  }
  expect(isBridgeAllowed(u, first, mid, edge("implements_capability"), v)).toBe(false);
});

test("archival filters apply to specific traversal directions", () => {
  const spec = node("openspec"), adr = node("adr"), plan = node("plan");
  const trace = edge("references_adr"), governs = edge("governs_capability");
  const archived = node("task", true), part = edge("has_plan");
  expect(isBridgeAllowed(archived, trace, adr, governs, spec)).toBe(true);
  expect(isBridgeAllowed(spec, governs, adr, trace, archived)).toBe(false);
  expect(isBridgeAllowed(spec, governs, adr, trace, node("task"))).toBe(true);
  expect(isBridgeAllowed(spec, governs, adr, trace, node("plan", true))).toBe(true);
  expect(isBridgeAllowed(node("claim"), edge("supports"), archived, part, plan)).toBe(true);
  expect(isBridgeAllowed(node("task"), edge("unblocks"), archived, part, plan)).toBe(false);
  expect(isBridgeAllowed(plan, part, archived, trace, adr)).toBe(true);
  expect(isBridgeAllowed(adr, trace, archived, part, plan)).toBe(false);
});

test("only a conflict reaches a claim from a component via a task or diff", () => {
  const component = node("c4_component"), claim = node("claim"), touch = edge("touches_component");
  for (const mid of [node("task"), node("diff")]) {
    expect(isBridgeAllowed(component, touch, mid, edge("contradicts", "conflict"), claim)).toBe(true);
    expect(isBridgeAllowed(component, touch, mid, edge("contradicts"), claim)).toBe(false);
  }
  expect(isBridgeAllowed(component, touch, node("plan"), edge("contradicts", "conflict"), claim)).toBe(false);
});
