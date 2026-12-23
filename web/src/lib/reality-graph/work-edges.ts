import { taskKeyRegex } from "@/lib/task-prefix";
import type { AdrMediationTracker } from "./adr-mediation";
import {
  type ComponentTestTraces,
  componentTestEdges,
  componentTestPath,
  indexComponentTestTraces,
} from "./component-test-edges";
import type { GraphNodeIndex } from "./graph-nodes";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import { matchPathToC4Component } from "./rules";
import { type EpistemicTier } from "./types";
import {
  evidenceCardEdges,
  mentionEdges,
  oobEdges,
  scenarioEdges,
  specificationEdges,
} from "./work-spec-edges";

type WorkEdgeInputs = Pick<GraphBuildInputs, "entities"> &
  Pick<GraphWriter, "nodesById" | "addEdge"> &
  Pick<GraphNodeIndex, "c4Nodes" | "entityById" | "entityByTaskUuid"> & {
    mediation: AdrMediationTracker;
    taskPrefix?: string;
  };
type Entity = GraphBuildInputs["entities"][number];
type WorkEdge = Parameters<GraphWriter["addEdge"]>[0];
type Integrity = WorkEdge["integrity"];

export function addWorkEdges(inputs: WorkEdgeInputs) {
  const { entities, addEdge } = inputs;
  const testTraces = indexComponentTestTraces(inputs.c4Nodes);
  for (const ent of entities) {
    const code = ent.code.toUpperCase();
    const taskId = `task:${code}`;
    const planId = `plan:${code}`;
    const diffId = `diff:${code}`;
    const isExternal =
      ent.origin === "external_human" || ent.origin === "external_ai";
    const edgeIntegrity: Integrity = isExternal ? "untrusted" : "trusted";
    const touchedC4Ids = new Set<string>();

    for (const edge of structuralEdges(ent, taskId, planId, diffId, inputs))
      addEdge(edge);
    for (const edge of dependencyEdges(ent, taskId, code, inputs.taskPrefix))
      addEdge(edge);
    for (const edge of componentEdges(
      ent,
      taskId,
      planId,
      diffId,
      edgeIntegrity,
      inputs,
      testTraces,
    )) {
      if (
        (edge.kind === "touches_component" ||
          edge.kind === "tests_component") &&
        edge.to.startsWith("c4:")
      ) {
        touchedC4Ids.add(edge.to);
      }
      addEdge(edge);
    }
    for (const rawCompId of ent.oobCommit?.affectedC4 ?? []) {
      const compId = rawCompId.trim();
      if (compId) touchedC4Ids.add(`c4:${compId}`);
    }
    for (const edge of oobEdges(
      ent,
      taskId,
      code,
      edgeIntegrity,
      touchedC4Ids,
      inputs,
    ))
      addEdge(edge);
    for (const edge of specificationEdges(
      ent,
      taskId,
      planId,
      code,
      edgeIntegrity,
      touchedC4Ids,
      inputs,
    ))
      addEdge(edge);
    for (const edge of scenarioEdges(ent, diffId, code, touchedC4Ids, inputs))
      addEdge(edge);
    for (const edge of evidenceCardEdges(
      ent,
      taskId,
      code,
      edgeIntegrity,
      touchedC4Ids,
      inputs,
    ))
      addEdge(edge);
    for (const edge of mentionEdges(ent, taskId, edgeIntegrity, inputs))
      addEdge(edge);
  }
}

function* structuralEdges(
  ent: Entity,
  taskId: string,
  planId: string,
  diffId: string,
  { nodesById, entityByTaskUuid, entityById }: WorkEdgeInputs,
): Generator<WorkEdge> {
  if (nodesById.has(planId)) {
    yield {
      from: taskId,
      to: planId,
      kind: "has_plan",
      forwardLabel: "план и критерии OpenSpec",
      reverseLabel: "задача этого плана",
      tier: "declared",
      weight: 1.0,
      provenance: { source: "postgres_state" },
      integrity: "trusted",
      confidentiality: "public",
    };
  }
  if (nodesById.has(diffId)) {
    const hasProof = ent.history.some((h) => h.hasProof);
    const hasTestFail = ent.parts.some((p) => p.testGuardPassed === false);
    yield {
      from: taskId,
      to: diffId,
      kind: "has_diff",
      forwardLabel: "изменения и проверки",
      reverseLabel: "задача этого диффа",
      tier: hasTestFail ? "conflict" : hasProof ? "verified" : "declared",
      weight: 1.0,
      provenance: { source: hasProof ? "git_proof" : "postgres_state" },
      integrity: "trusted",
      confidentiality: "public",
    };
    if (nodesById.has(planId)) {
      yield {
        from: planId,
        to: diffId,
        kind: "has_diff",
        forwardLabel: "проверка реализации",
        reverseLabel: "критерии приёмки",
        tier: hasTestFail ? "conflict" : hasProof ? "verified" : "declared",
        weight: 0.96,
        provenance: { source: "postgres_state" },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }

  // Parent group & superseded_by
  if (ent.parentTaskId) {
    const parentEnt =
      entityByTaskUuid.get(ent.parentTaskId) ??
      entityById.get(ent.parentTaskId.toUpperCase());
    if (parentEnt) {
      yield {
        from: taskId,
        to: `task:${parentEnt.code.toUpperCase()}`,
        kind: "belongs_to_group",
        forwardLabel: "входит в группу",
        reverseLabel: "включает задачу",
        tier: "declared",
        weight: 0.9,
        provenance: { source: "postgres_state" },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }
  if (ent.supersededBy) {
    const supEnt =
      entityByTaskUuid.get(ent.supersededBy) ??
      entityById.get(ent.supersededBy.toUpperCase());
    if (supEnt) {
      yield {
        from: `task:${supEnt.code.toUpperCase()}`,
        to: taskId,
        kind: "supersedes_task",
        forwardLabel: "заменяет задачу",
        reverseLabel: "заменена задачей",
        tier: "declared",
        weight: 0.88,
        provenance: { source: "postgres_state" },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }
}

function* dependencyEdges(
  ent: Entity,
  taskId: string,
  code: string,
  taskPrefix?: string,
): Generator<WorkEdge> {
  // Part inputs (plan_input)
  const failedParts = new Set(
    ent.inputChecks.filter((c) => c.status === "failed").map((c) => c.part),
  );
  const passedParts = new Set(
    ent.inputChecks.filter((c) => c.status === "passed").map((c) => c.part),
  );
  for (const part of ent.parts) {
    for (const inp of part.inputs ?? []) {
      const targetCode = inp.task.toUpperCase();
      const tier: EpistemicTier = failedParts.has(part.key)
        ? "conflict"
        : passedParts.has(part.key)
          ? "verified"
          : "declared";
      yield {
        from: taskId,
        to: `task:${targetCode}`,
        kind: "consumes_input",
        forwardLabel: `зависит от ${targetCode} · ${inp.part}`,
        reverseLabel: `поставляет вход для ${code}`,
        tier,
        weight: 0.94,
        provenance: {
          source: "postgres_state",
          stale: failedParts.has(part.key),
        },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }

  // Unblocks
  const trimmedPrefix = taskPrefix?.trim();
  const keyPattern = taskKeyRegex(trimmedPrefix);
  for (const rawUnblock of ent.unblocks) {
    const matches = rawUnblock.match(keyPattern);
    const matched = matches?.find((token) => {
      if (trimmedPrefix) return true;
      const prefix = token.toUpperCase().split("-")[0];
      return prefix !== "ADR" && prefix !== "MAIL";
    });
    if (!matched) continue;
    const targetCode = matched.toUpperCase();
    yield {
      from: taskId,
      to: `task:${targetCode}`,
      kind: "unblocks",
      forwardLabel: "разблокирует задачу",
      reverseLabel: "ждёт решения по",
      tier: "declared",
      weight: 0.92,
      provenance: { source: "postgres_state" },
      integrity: "trusted",
      confidentiality: "public",
    };
  }
}

function collectProvenDiffComponentIds(
  ent: Entity,
  c4Nodes: GraphNodeIndex["c4Nodes"],
  testTraces: ComponentTestTraces,
): Set<string> {
  const provenCompIds = new Set<string>();
  const addProvenPaths = (paths: readonly string[]) => {
    for (const [compId] of componentPathShares(
      [...paths],
      c4Nodes,
      testTraces,
    )) {
      provenCompIds.add(compId);
    }
  };

  if (ent.oobCommit?.commitSha && ent.oobCommit.files?.length) {
    addProvenPaths(ent.oobCommit.files);
  }

  const proofEntries = ent.history.filter((h) => h.hasProof);
  if (proofEntries.length === 0) {
    return provenCompIds;
  }

  const provenPartKeys = new Set(
    proofEntries
      .map((h) => h.key?.trim())
      .filter((key): key is string => Boolean(key)),
  );
  let scopedPathsFound = false;

  if (provenPartKeys.size > 0) {
    const matchedPartPaths = ent.parts
      .filter((p) => provenPartKeys.has(p.key.trim()))
      .flatMap((p) => p.paths ?? []);
    if (matchedPartPaths.length > 0) {
      addProvenPaths(matchedPartPaths);
      scopedPathsFound = true;
    }
  }

  const reviewItem = ent.reviewItem;
  if (reviewItem && reviewItem.paths.length > 0) {
    const matchingHistory =
      reviewItem.requestId != null
        ? ent.history.find((h) => h.id === reviewItem.requestId)
        : undefined;
    const reviewHasProof = matchingHistory
      ? Boolean(matchingHistory.hasProof)
      : true;
    if (reviewHasProof) {
      addProvenPaths(reviewItem.paths);
      scopedPathsFound = true;
    }
  }

  // Only fall back to task-level paths when no scoped part/review proof exists and the task has <= 1 part.
  if (!scopedPathsFound && ent.parts.length <= 1) {
    const fallbackPaths =
      ent.parts.length === 1 && (ent.parts[0].paths?.length ?? 0) > 0
        ? ent.parts[0].paths
        : ent.paths;
    addProvenPaths(fallbackPaths);
  }

  return provenCompIds;
}

function* componentEdges(
  ent: Entity,
  taskId: string,
  planId: string,
  diffId: string,
  edgeIntegrity: Integrity,
  { nodesById, c4Nodes }: WorkEdgeInputs,
  testTraces: ComponentTestTraces,
): Generator<WorkEdge> {
  // Paths -> C4 Components (longest-prefix match with pathShare!)
  const partPaths = ent.parts.flatMap((p) => p.paths ?? []);
  const basePaths =
    partPaths.length > 0
      ? Array.from(new Set([...ent.paths, ...partPaths]))
      : ent.paths;
  const taskPaths =
    ent.oobCommit?.files && ent.oobCommit.files.length > 0
      ? Array.from(new Set([...basePaths, ...ent.oobCommit.files]))
      : basePaths;
  const hasDiffNode = nodesById.has(diffId);
  const provenDiffCompIds = hasDiffNode
    ? collectProvenDiffComponentIds(ent, c4Nodes, testTraces)
    : null;
  for (const [compId, pathShare] of componentPathShares(
    taskPaths,
    c4Nodes,
    testTraces,
  )) {
    const c4Id = `c4:${compId}`;
    yield {
      from: taskId,
      to: c4Id,
      kind: "touches_component",
      forwardLabel: "затрагивает компонент",
      reverseLabel: "меняется в задаче",
      tier: "declared",
      weight: pathShare,
      provenance: { source: "postgres_state" },
      integrity: edgeIntegrity,
      confidentiality: "public",
    };
    if (hasDiffNode) {
      const isProven = Boolean(provenDiffCompIds?.has(compId));
      yield {
        from: diffId,
        to: c4Id,
        kind: "touches_component",
        forwardLabel: "меняет компонент",
        reverseLabel: "меняется в диффе",
        tier: isProven ? "verified" : "declared",
        weight: pathShare,
        provenance: { source: isProven ? "git_proof" : "postgres_state" },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }
  yield* componentTestEdges(
    taskId,
    [...taskPaths, ...partPaths],
    testTraces,
    edgeIntegrity,
  );

  if (!nodesById.has(planId)) return;
  const planPaths =
    partPaths.length > 0
      ? Array.from(new Set([...partPaths, ...ent.paths]))
      : ent.paths;
  for (const [compId, pathShare] of componentPathShares(
    planPaths,
    c4Nodes,
    testTraces,
  )) {
    yield {
      from: planId,
      to: `c4:${compId}`,
      kind: "touches_component",
      forwardLabel: "план затрагивает компонент",
      reverseLabel: "затронут в плане",
      tier: "declared",
      weight: pathShare,
      provenance: { source: "postgres_state" },
      integrity: "trusted",
      confidentiality: "public",
    };
  }
  yield* componentTestEdges(planId, planPaths, testTraces, edgeIntegrity);
}

function* componentPathShares(
  paths: string[],
  c4Nodes: GraphNodeIndex["c4Nodes"],
  testTraces: ComponentTestTraces,
): Generator<[string, number]> {
  if (c4Nodes.length === 0) return;
  const implementationPaths = paths.filter(
    (path) => !testTraces.has(componentTestPath(path)),
  );
  const counts = new Map<string, number>();
  for (const path of implementationPaths) {
    const matched = matchPathToC4Component(path, c4Nodes);
    if (matched) counts.set(matched.id, (counts.get(matched.id) ?? 0) + 1);
  }
  for (const [componentId, count] of counts) {
    yield [
      componentId,
      Math.max(0.25, Math.min(1, count / implementationPaths.length)),
    ];
  }
}
