import { describe, expect, it } from "bun:test";
import type { ClaimView } from "@/api/generated/model";
import type { DeskTaskItem } from "@/api/use-desk-data";
import { extractEntityLinks } from "./nav-graph";
import {
  buildRealityGraph,
  selectForwardHorizon,
  selectStratifiedGraph,
} from "./reality-graph";
import { dedupeUnblocks } from "./stream-entity-labels";
import { buildTaskEntity } from "./stream-task-builder";
import {
  DEFAULT_TASK_PREFIX,
  TASK_PREFIX_PATTERN,
  formatTaskKey,
  isTaskKey,
  normalizeTaskPrefix,
  parseTaskKey,
  taskKeyRegex,
} from "./task-prefix";

function makeTask(overrides: Partial<DeskTaskItem> = {}): DeskTaskItem {
  return {
    id: "t-15",
    code: "RINT-15",
    number: 15,
    title: "P1 · Custom prefix task",
    kind: "work",
    parent: null,
    state: "results_due",
    risk: "low",
    branch: "main",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    unblocks: [],
    ...overrides,
  };
}

describe("task-prefix helpers", () => {
  it("normalizes and formats task prefixes with VRN default fallback", () => {
    expect(DEFAULT_TASK_PREFIX).toBe("VRN");
    expect(TASK_PREFIX_PATTERN.test("VRN")).toBe(true);
    expect(TASK_PREFIX_PATTERN.test("RINT")).toBe(true);
    expect(TASK_PREFIX_PATTERN.test("PROJ2")).toBe(true);
    expect(TASK_PREFIX_PATTERN.test("A")).toBe(false);
    expect(TASK_PREFIX_PATTERN.test("1ABC")).toBe(false);
    expect(TASK_PREFIX_PATTERN.test("ABCDEFGHIJK")).toBe(false);

    expect(normalizeTaskPrefix(undefined)).toBe("VRN");
    expect(normalizeTaskPrefix(null)).toBe("VRN");
    expect(normalizeTaskPrefix("   ")).toBe("VRN");
    expect(normalizeTaskPrefix(" rint ")).toBe("RINT");
    expect(normalizeTaskPrefix("proj2")).toBe("PROJ2");
    expect(normalizeTaskPrefix("bad-prefix")).toBe("VRN");

    expect(formatTaskKey(15)).toBe("VRN-15");
    expect(formatTaskKey(15, "rint")).toBe("RINT-15");
    expect(formatTaskKey(7, "PROJ2")).toBe("PROJ2-7");
    expect(formatTaskKey(12, "bad!")).toBe("VRN-12");
  });

  it("parses and validates task keys for generic and explicit prefixes", () => {
    expect(parseTaskKey("VRN-15")).toBe(15);
    expect(parseTaskKey("vrn-15")).toBe(15);
    expect(parseTaskKey("RINT-42")).toBe(42);
    expect(parseTaskKey("proj2-7")).toBe(7);

    expect(parseTaskKey("rint-15", "RINT")).toBe(15);
    expect(parseTaskKey("VRN-15", "RINT")).toBeNull();
    expect(parseTaskKey("VRN-15", "bad-prefix")).toBeNull();

    for (const invalid of ["", "VRN-0", "VRN-01", "A-1", "1ABC-2", "ABCDEFGHIJK-1", "VRN-15:R1"]) {
      expect(parseTaskKey(invalid)).toBeNull();
      expect(isTaskKey(invalid)).toBe(false);
    }
    expect(isTaskKey("RINT-15")).toBe(true);
    expect(isTaskKey("RINT-15", "RINT")).toBe(true);
    expect(isTaskKey("VRN-15", "RINT")).toBe(false);

    const genericMatches = "Check VRN-15, RINT-42 and PROJ2-7".match(taskKeyRegex());
    expect(genericMatches).toEqual(["VRN-15", "RINT-42", "PROJ2-7"]);
    const scopedMatches = "Check VRN-15 and rint-42".match(taskKeyRegex("RINT"));
    expect(scopedMatches).toEqual(["rint-42"]);
  });
});

describe("task-prefix consumer integration", () => {
  it("deduplicates unblocks and builds task entities for both RINT and VRN prefixes", () => {
    expect(
      dedupeUnblocks([
        "RINT-15 · P1: Extended summary",
        "RINT-15",
        "VRN-15",
        "VRN-15 · Default summary",
      ]),
    ).toEqual(["RINT-15 · P1: Extended summary", "VRN-15 · Default summary"]);

    const customEntity = buildTaskEntity(
      makeTask({
        code: "",
        number: 15,
        unblocks: ["RINT-16 · Follow-up", "RINT-16"],
      }),
      [],
      undefined,
      "RINT",
    );
    expect(customEntity.code).toBe("RINT-15");
    expect(customEntity.unblocks).toEqual(["RINT-16 · Follow-up"]);

    const defaultEntity = buildTaskEntity(
      makeTask({
        id: "t-default",
        code: "",
        number: 15,
        unblocks: ["VRN-16", "VRN-16 · Default follow-up"],
      }),
      [],
    );
    expect(defaultEntity.code).toBe("VRN-15");
    expect(defaultEntity.unblocks).toEqual(["VRN-16 · Default follow-up"]);
  });

  it("extracts entity links with custom and default prefixes while keeping ADR/MAIL separate", () => {
    const generic = extractEntityLinks(
      "Compare RINT-15, PROJ2-7, VRN-15 with ADR-0014, MAIL-99 and openspec/specs/work-review/spec.md",
    );
    expect(generic.tasks).toEqual(["RINT-15", "PROJ2-7", "VRN-15"]);
    expect(generic.docs.map((d) => d.query)).toEqual(["ADR-0014", "work-review"]);

    const scoped = extractEntityLinks("See rint-15 and VRN-15", "RINT");
    expect(scoped.tasks).toEqual(["RINT-15"]);
  });

  it("wires reality-graph nodes, claim targets, unblock edges, stratified layout and horizon for RINT prefix", () => {
    const entityA = buildTaskEntity(
      makeTask({
        id: "t-15",
        code: "RINT-15",
        number: 15,
        unblocks: ["RINT-16 · Downstream"],
      }),
      [],
    );
    const entityB = buildTaskEntity(
      makeTask({
        id: "t-16",
        code: "RINT-16",
        number: 16,
        title: "P1 · Downstream",
      }),
      [],
    );
    const claims: ClaimView[] = [
      {
        id: "cl-1",
        statement: "Verified contract for RINT-15",
        claim_state: "verified",
        topic_key: "RINT-15",
        scope: {},
        created_at: new Date().toISOString(),
        integrity: "trusted",
        confidentiality: "public",
      } as ClaimView,
      {
        id: "cl-2",
        statement: "Scoped to RINT-16",
        claim_state: "verified",
        topic_key: "scope-check",
        scope: { task_ids: ["rint-16"] },
        created_at: new Date().toISOString(),
        integrity: "trusted",
        confidentiality: "public",
      } as ClaimView,
    ];

    const graph = buildRealityGraph({
      entities: [entityA, entityB],
      docs: [],
      claims,
    });

    expect(graph.nodesById.has("task:RINT-15")).toBe(true);
    expect(graph.nodesById.has("task:RINT-16")).toBe(true);
    expect(graph.nodesById.get("claim:cl-1")?.sheetId).toBe("entity:RINT-15");
    expect(graph.nodesById.get("claim:cl-2")?.sheetId).toBe("entity:RINT-16");
    expect(graph.edgesById.has("task:RINT-15--unblocks-->task:RINT-16")).toBe(true);

    const stratified = selectStratifiedGraph(graph, {
      anchorNodeId: "task:RINT-15",
      openTrailNodeIds: ["task:RINT-15"],
    });
    expect(stratified.nodes.some((n) => n.node.id === "task:RINT-15" && n.isFocused)).toBe(true);

    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "task:RINT-15",
      openTrailNodeIds: ["task:RINT-15"],
      lens: "work",
    });
    expect(horizon.items.some((item) => item.node.id === "task:RINT-16")).toBe(true);
  });
});
