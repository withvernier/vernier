import { extractEntityLinks, normalizeSpecSlug } from "@/lib/nav-graph";
import {
  findMediatingAdrsForEntitySpec,
  getSpecGoverningAdrs,
  makeUnmediatedWorkSpecEdge,
  recordMediationFinding,
  type AdrMediationTracker,
} from "./adr-mediation";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import { extractProposalADRs, isEntityArchived } from "./rules";

export type WorkSpecEdgeInputs = Pick<GraphWriter, "nodesById"> & {
  mediation: AdrMediationTracker;
};
type Entity = GraphBuildInputs["entities"][number];
type WorkEdge = Parameters<GraphWriter["addEdge"]>[0];
type Integrity = WorkEdge["integrity"];

export function* oobEdges(
  ent: Entity,
  taskId: string,
  code: string,
  edgeIntegrity: Integrity,
  touchedC4Ids: ReadonlySet<string>,
  { nodesById, mediation }: WorkSpecEdgeInputs,
): Generator<WorkEdge> {
  if (!ent.oobCommit) return;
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
  for (const rawSpec of oob.affectedSpecs ?? []) {
    const slug = normalizeSpecSlug(rawSpec);
    if (!slug) continue;
    const specId = `spec:${slug}`;
    if (!nodesById.has(specId)) continue;
    const mediating = findMediatingAdrsForEntitySpec(
      mediation,
      code,
      specId,
      touchedC4Ids,
    );
    if (mediating.length > 0) continue;
    recordMediationFinding(mediation, {
      from: taskId,
      to: specId,
      kind: "work_unmediated",
    });
    yield makeUnmediatedWorkSpecEdge(taskId, specId, {
      kind: "modifies_capability",
      forwardLabel: "Обход ADR: прямой коммит в спеку без ADR",
      provenance: { source: "git_oob_watcher", locator: oobLocator },
      integrity: edgeIntegrity,
      weight: 0.9,
    });
  }
}

export function* specificationEdges(
  ent: Entity,
  taskId: string,
  planId: string,
  code: string,
  touchedC4Ids: ReadonlySet<string>,
  { nodesById, mediation }: WorkSpecEdgeInputs,
): Generator<WorkEdge> {
  const src = nodesById.has(planId) ? planId : taskId;
  const isHistorical = !ent.oobCommit && isEntityArchived(ent);
  for (const f of ent.openspecFiles) {
    if (f.path.endsWith("proposal.md")) {
      for (const adrCode of extractProposalADRs(f.body)) {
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
    const capMatch = f.path.match(
      /openspec\/(?:specs|changes\/[^/]+\/specs)\/([a-z0-9-]+)\/spec\.md$/i,
    );
    if (!capMatch) continue;
    const specId = `spec:${capMatch[1].toLowerCase()}`;
    if (!nodesById.has(src) || !nodesById.has(specId)) continue;
    if (
      findMediatingAdrsForEntitySpec(mediation, code, specId, touchedC4Ids)
        .length > 0
    ) {
      continue;
    }
    if (isHistorical) {
      const governing = getSpecGoverningAdrs(mediation, specId);
      if (governing.length > 0) {
        for (const adrId of governing) {
          yield {
            from: src,
            to: adrId,
            kind: "references_adr",
            forwardLabel: "связано с ADR через спеку",
            reverseLabel: "историческая задача по спеке",
            tier: "inferred",
            weight: 0.42,
            provenance: { source: "proposal_frontmatter", locator: f.path },
            integrity: "trusted",
            confidentiality: "public",
          };
        }
        continue;
      }
    }
    recordMediationFinding(mediation, {
      from: src,
      to: specId,
      kind: "work_unmediated",
    });
    yield makeUnmediatedWorkSpecEdge(src, specId, {
      kind: "modifies_capability",
      forwardLabel: "Обход ADR: меняет спеку без ADR",
      provenance: { source: "proposal_frontmatter", locator: f.path },
    });
  }
}

export function* scenarioEdges(
  ent: Entity,
  diffId: string,
  code: string,
  touchedC4Ids: ReadonlySet<string>,
  { nodesById, mediation }: WorkSpecEdgeInputs,
): Generator<WorkEdge> {
  const allEvidence = [
    ...(ent.reviewItem?.evidence ?? []),
    ...ent.history.flatMap((h) => h.evidence ?? []),
  ];
  if (allEvidence.length === 0 || !nodesById.has(diffId)) return;
  const isHistorical = !ent.oobCommit && isEntityArchived(ent);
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
    else if (ev.status === "failed" || ev.status === "missing") stat.failed += 1;
    byCap.set(slug, stat);
  }
  for (const [slug, stat] of byCap) {
    const specId = `spec:${slug}`;
    if (!nodesById.has(specId)) continue;
    const mediating = findMediatingAdrsForEntitySpec(
      mediation,
      code,
      specId,
      touchedC4Ids,
    );
    if (mediating.length > 0) {
      for (const adrId of mediating) {
        yield {
          from: diffId,
          to: adrId,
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
      continue;
    }
    if (isHistorical) {
      const governing = getSpecGoverningAdrs(mediation, specId);
      if (governing.length > 0) {
        for (const adrId of governing) {
          yield {
            from: diffId,
            to: adrId,
            kind: "verifies_scenario",
            forwardLabel:
              stat.failed > 0
                ? `не пройдено ${stat.failed}/${stat.total} (архив)`
                : `проверено ${stat.passed}/${stat.total} (архив)`,
            reverseLabel: "историческая проверка спеки",
            tier: "inferred",
            weight: 0.42,
            provenance: { source: "scenario_evidence" },
            integrity: "trusted",
            confidentiality: "public",
          };
        }
        continue;
      }
    }
    recordMediationFinding(mediation, {
      from: diffId,
      to: specId,
      kind: "work_unmediated",
    });
    yield makeUnmediatedWorkSpecEdge(diffId, specId, {
      kind: "verifies_scenario",
      forwardLabel:
        stat.failed > 0
          ? `Обход ADR: не пройдено ${stat.failed}/${stat.total}`
          : "Обход ADR: проверка спеки без ADR",
      provenance: { source: "scenario_evidence" },
      weight: 0.98,
    });
  }
}

export function* evidenceCardEdges(
  ent: Entity,
  taskId: string,
  code: string,
  edgeIntegrity: Integrity,
  touchedC4Ids: ReadonlySet<string>,
  { nodesById, mediation }: WorkSpecEdgeInputs,
): Generator<WorkEdge> {
  for (const ev of ent.typedEvidenceCards ?? []) {
    const targetId =
      ev.targetKind === "diff"
        ? `diff:${ev.targetId.toUpperCase()}`
        : ev.targetKind === "spec"
          ? nodesById.has(`plan:${ev.targetId.toUpperCase()}`)
            ? `plan:${ev.targetId.toUpperCase()}`
            : `task:${ev.targetId.toUpperCase()}`
          : ev.targetKind === "doc"
            ? /^ADR-\d{3,4}$/i.test(ev.targetId)
              ? `adr:${ev.targetId.toUpperCase()}`
              : `spec:${normalizeSpecSlug(ev.targetId)}`
            : `task:${ev.targetId.toUpperCase()}`;
    const baseEdge = {
      from: taskId,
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
      provenance: { source: "claim_evidence" as const },
      integrity: edgeIntegrity,
      confidentiality: "public" as const,
    } as const;
    if (targetId.startsWith("spec:")) {
      if (!nodesById.has(targetId)) continue;
      const mediating = findMediatingAdrsForEntitySpec(
        mediation,
        code,
        targetId,
        touchedC4Ids,
      );
      const targets =
        mediating.length > 0
          ? mediating
          : getSpecGoverningAdrs(mediation, targetId);
      if (targets.length > 0) {
        for (const adrId of targets) yield { ...baseEdge, to: adrId };
        continue;
      }
      recordMediationFinding(mediation, {
        from: taskId,
        to: targetId,
        kind: "work_unmediated",
      });
      yield makeUnmediatedWorkSpecEdge(taskId, targetId, {
        kind: baseEdge.kind,
        provenance: { source: "claim_evidence" },
        integrity: edgeIntegrity,
        weight: 1.0,
      });
      continue;
    }
    yield { ...baseEdge, to: targetId };
  }
}

export function* mentionEdges(
  ent: Entity,
  taskId: string,
  edgeIntegrity: Integrity,
  { nodesById, mediation }: WorkSpecEdgeInputs,
): Generator<WorkEdge> {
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
    const isAdr = /^ADR-\d{3,4}$/i.test(d.query);
    if (isAdr) {
      yield {
        from: taskId,
        to: `adr:${d.query.toUpperCase()}`,
        kind: "mentions",
        forwardLabel: "упоминает документ",
        reverseLabel: "упомянуто в задаче",
        tier: "inferred",
        weight: 0.35,
        provenance: { source: "text_mention" },
        integrity: edgeIntegrity,
        confidentiality: "public",
      };
      continue;
    }
    const specId = `spec:${normalizeSpecSlug(d.query)}`;
    if (!nodesById.has(specId)) continue;
    for (const adrId of getSpecGoverningAdrs(mediation, specId)) {
      yield {
        from: taskId,
        to: adrId,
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
}
