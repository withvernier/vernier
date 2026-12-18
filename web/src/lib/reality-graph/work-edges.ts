import { extractEntityLinks, normalizeSpecSlug } from "@/lib/nav-graph";
import { type EpistemicTier } from "./types";
import { matchPathToC4Component, extractProposalADRs } from "./rules";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import type { GraphNodeIndex } from "./graph-nodes";
import {
  componentTestEdges,
  componentTestPath,
  indexComponentTestTraces,
  type ComponentTestTraces,
} from "./component-test-edges";

type WorkEdgeInputs = Pick<GraphBuildInputs, "entities"> &
  Pick<GraphWriter, "nodesById" | "addEdge"> &
  Pick<GraphNodeIndex, "c4Nodes" | "entityById" | "entityByTaskUuid">;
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

    for (const edge of structuralEdges(ent, taskId, planId, diffId, inputs))
      addEdge(edge);
    for (const edge of dependencyEdges(ent, taskId, code)) addEdge(edge);
    for (const edge of componentEdges(
      ent,
      taskId,
      planId,
      diffId,
      edgeIntegrity,
      inputs,
      testTraces,
    ))
      addEdge(edge);
    for (const edge of oobEdges(ent, taskId, edgeIntegrity)) addEdge(edge);
    for (const edge of specificationEdges(ent, taskId, planId, inputs))
      addEdge(edge);
    for (const edge of scenarioEdges(ent, diffId, inputs)) addEdge(edge);
    for (const edge of evidenceCardEdges(ent, taskId, code, edgeIntegrity))
      addEdge(edge);
    for (const edge of mentionEdges(ent, taskId, edgeIntegrity)) addEdge(edge);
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
  for (const rawUnblock of ent.unblocks) {
    const m = rawUnblock.match(/\b(VRN-\d+)\b/i);
    if (!m) continue;
    const targetCode = m[1].toUpperCase();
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
  const basePaths = ent.paths.length > 0 ? ent.paths : partPaths;
  const taskPaths =
    ent.oobCommit?.files && ent.oobCommit.files.length > 0
      ? Array.from(new Set([...basePaths, ...ent.oobCommit.files]))
      : basePaths;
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
    if (nodesById.has(diffId)) {
      yield {
        from: diffId,
        to: c4Id,
        kind: "touches_component",
        forwardLabel: "меняет компонент",
        reverseLabel: "меняется в диффе",
        tier: "verified",
        weight: pathShare,
        provenance: { source: "git_proof" },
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

function* oobEdges(
  ent: Entity,
  taskId: string,
  edgeIntegrity: Integrity,
): Generator<WorkEdge> {
  // Out-of-Band git watcher structural edges (C4, OpenSpec, ADR)
  if (ent.oobCommit) {
    const oob = ent.oobCommit;
    const oobLocator = oob.commitSha ? oob.commitSha.slice(0, 8) : undefined;
    for (const rawCompId of oob.affectedC4 ?? []) {
      const compId = rawCompId.trim();
      if (!compId) continue;
      yield {
        from: taskId,
        to: `c4:${compId}`,
        kind: "touches_component",
        forwardLabel: "коммит мимо harness затрагивает",
        reverseLabel: "затронут прямым коммитом",
        tier: oob.reflexionOk === false ? "conflict" : "declared",
        tone: oob.reflexionOk === false ? "warning" : undefined,
        weight: 0.92,
        provenance: { source: "git_oob_watcher", locator: oobLocator },
        integrity: edgeIntegrity,
        confidentiality: "public",
      };
    }
    for (const rawSpec of oob.affectedSpecs ?? []) {
      const slug = normalizeSpecSlug(rawSpec);
      if (!slug) continue;
      yield {
        from: taskId,
        to: `spec:${slug}`,
        kind: "modifies_capability",
        forwardLabel: "прямой коммит затрагивает спеку",
        reverseLabel: "затронуто прямым коммитом",
        tier: "declared",
        weight: 0.9,
        provenance: { source: "git_oob_watcher", locator: oobLocator },
        integrity: edgeIntegrity,
        confidentiality: "public",
      };
    }
    for (const rawAdr of oob.affectedAdrs ?? []) {
      const adrCode = rawAdr.trim().toUpperCase();
      if (!adrCode) continue;
      yield {
        from: taskId,
        to: `adr:${adrCode}`,
        kind: "references_adr",
        forwardLabel: "прямой коммит затрагивает ADR",
        reverseLabel: "затронуто прямым коммитом",
        tier: "declared",
        weight: 0.88,
        provenance: { source: "git_oob_watcher", locator: oobLocator },
        integrity: edgeIntegrity,
        confidentiality: "public",
      };
    }
  }
}

function* specificationEdges(
  ent: Entity,
  taskId: string,
  planId: string,
  { nodesById }: WorkEdgeInputs,
): Generator<WorkEdge> {
  // OpenSpec files inside review/plan -> modifies_capability & references_adr
  for (const f of ent.openspecFiles) {
    const capMatch = f.path.match(
      /openspec\/(?:specs|changes\/[^/]+\/specs)\/([a-z0-9-]+)\/spec\.md$/i,
    );
    if (capMatch) {
      const specId = `spec:${capMatch[1].toLowerCase()}`;
      const src = nodesById.has(planId) ? planId : taskId;
      yield {
        from: src,
        to: specId,
        kind: "modifies_capability",
        forwardLabel: "меняет спецификацию",
        reverseLabel: "изменяется в плане",
        tier: "declared",
        weight: 0.94,
        provenance: { source: "proposal_frontmatter", locator: f.path },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
    if (f.path.endsWith("proposal.md")) {
      for (const adrCode of extractProposalADRs(f.body)) {
        const src = nodesById.has(planId) ? planId : taskId;
        yield {
          from: src,
          to: `adr:${adrCode}`,
          kind: "references_adr",
          forwardLabel: "опирается на ADR",
          reverseLabel: "применяется в задаче",
          tier: "declared",
          weight: 0.92,
          provenance: { source: "proposal_frontmatter", locator: f.path },
          integrity: "trusted",
          confidentiality: "public",
        };
      }
    }
  }
}

function* scenarioEdges(
  ent: Entity,
  diffId: string,
  { nodesById }: WorkEdgeInputs,
): Generator<WorkEdge> {
  // Scenario evidence from history -> verifies_scenario
  const allEvidence = [
    ...(ent.reviewItem?.evidence ?? []),
    ...ent.history.flatMap((h) => h.evidence ?? []),
  ];
  if (allEvidence.length > 0 && nodesById.has(diffId)) {
    const byCap = new Map<
      string,
      { passed: number; failed: number; total: number }
    >();
    for (const ev of allEvidence) {
      if (!ev.capability) continue;
      const slug = normalizeSpecSlug(ev.capability);
      const stat = byCap.get(slug) ?? { passed: 0, failed: 0, total: 0 };
      stat.total += 1;
      if (ev.status === "passed") stat.passed += 1;
      else if (ev.status === "failed" || ev.status === "missing")
        stat.failed += 1;
      byCap.set(slug, stat);
    }
    for (const [slug, stat] of byCap) {
      yield {
        from: diffId,
        to: `spec:${slug}`,
        kind: "verifies_scenario",
        forwardLabel:
          stat.failed > 0
            ? `≠ не пройдено ${stat.failed}/${stat.total}`
            : `✓ проверено ${stat.passed}/${stat.total}`,
        reverseLabel:
          stat.failed > 0
            ? "≠ провал проверки в диффе"
            : "✓ подтверждено в диффе",
        tier: stat.failed > 0 ? "conflict" : "verified",
        weight: 0.98,
        provenance: { source: "scenario_evidence" },
        integrity: "trusted",
        confidentiality: "public",
      };
    }
  }
}

function* evidenceCardEdges(
  ent: Entity,
  taskId: string,
  code: string,
  edgeIntegrity: Integrity,
): Generator<WorkEdge> {
  // Typed evidence cards & discrepancies (from demo or live)
  for (const ev of ent.typedEvidenceCards ?? []) {
    const targetId =
      ev.targetKind === "diff"
        ? `diff:${ev.targetId.toUpperCase()}`
        : ev.targetKind === "spec"
          ? `plan:${ev.targetId.toUpperCase()}`
          : ev.targetKind === "doc"
            ? /^ADR-\d{3,4}$/i.test(ev.targetId)
              ? `adr:${ev.targetId.toUpperCase()}`
              : `spec:${normalizeSpecSlug(ev.targetId)}`
            : `task:${ev.targetId.toUpperCase()}`;
    yield {
      from: taskId,
      to: targetId,
      kind: ev.relation === "contradicts" ? "contradicts" : "supports",
      forwardLabel:
        ev.relation === "contradicts"
          ? `≠ ${ev.title}`
          : ev.relation === "supports"
            ? `✓ ${ev.title}`
            : ev.title,
      reverseLabel:
        ev.relation === "contradicts"
          ? `≠ оспорено в ${code}`
          : `✓ основание для ${code}`,
      tier:
        ev.relation === "contradicts"
          ? "conflict"
          : ev.relation === "supports"
            ? "verified"
            : "declared",
      weight: 1.0,
      provenance: { source: "claim_evidence" },
      integrity: edgeIntegrity,
      confidentiality: "public",
    };
  }
}

function* mentionEdges(
  ent: Entity,
  taskId: string,
  edgeIntegrity: Integrity,
): Generator<WorkEdge> {
  // Text mentions (lowest priority — suppressed whenever structural edge exists!)
  const mentionCorpus = [
    ent.title,
    ent.markdownBody,
    ...ent.parts.map((p) => `${p.text}\n${p.body ?? ""}`),
    ...ent.letters.map((l) => l.body),
  ].join("\n");
  const links = extractEntityLinks(mentionCorpus);
  for (const tCode of links.tasks) {
    yield {
      from: taskId,
      to: `task:${tCode.toUpperCase()}`,
      kind: "mentions",
      forwardLabel: "упоминает задачу",
      reverseLabel: "упомянуто в задаче",
      tier: "inferred",
      weight: 0.35,
      provenance: { source: "text_mention" },
      integrity: edgeIntegrity,
      confidentiality: "public",
    };
  }
  for (const d of links.docs) {
    const targetId = /^ADR-\d{3,4}$/i.test(d.query)
      ? `adr:${d.query.toUpperCase()}`
      : `spec:${normalizeSpecSlug(d.query)}`;
    yield {
      from: taskId,
      to: targetId,
      kind: "mentions",
      forwardLabel: "упоминает документ",
      reverseLabel: "упомянуто в задаче",
      tier: "inferred",
      weight: 0.35,
      provenance: { source: "text_mention" },
      integrity: edgeIntegrity,
      confidentiality: "public",
    };
  }
}
