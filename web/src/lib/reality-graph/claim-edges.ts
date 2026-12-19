import {
  getSpecGoverningAdrs,
  makeUnmediatedWorkSpecEdge,
  recordMediationFinding,
  type AdrMediationTracker,
} from "./adr-mediation";
import { type EpistemicTier } from "./types";
import { isStaleClaimState } from "./rules";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import type { GraphNodeIndex } from "./graph-nodes";

export function addClaimEdges({
  claims,
  nodesById,
  addEdge,
  resolveClaimTargets,
  resolvedClaimTargetsById,
  mediation,
}: Pick<GraphBuildInputs, "claims"> &
  Pick<GraphWriter, "nodesById" | "addEdge"> &
  Pick<GraphNodeIndex, "resolveClaimTargets" | "resolvedClaimTargetsById"> & {
    mediation: AdrMediationTracker;
  }) {
  // 9. Claims scope & evidence edges (with Graph Firewall!)
  for (const cl of claims) {
    const claimId = `claim:${cl.id}`;
    const isStale = isStaleClaimState(cl.claim_state);
    const tier: EpistemicTier =
      cl.claim_state === "contradicted"
        ? "conflict"
        : cl.claim_state === "verified"
          ? "verified"
          : "inferred";
    const integrity: "trusted" | "untrusted" =
      cl.integrity === "trusted" ? "trusted" : "untrusted";
    const confidentiality: "public" | "private" =
      cl.confidentiality === "private" ? "private" : "public";

    const addClaimTarget = (targetId: string) => {
      addEdge({
        from: claimId,
        to: targetId,
        kind: tier === "conflict" ? "contradicts" : tier === "verified" ? "supports" : "applies_to",
        forwardLabel:
          tier === "conflict"
            ? "≠ противоречит"
            : tier === "verified"
              ? "✓ подтверждено"
              : isStale
                ? "◌ устаревший вход"
                : "? утверждение о",
        reverseLabel:
          tier === "conflict"
            ? "≠ конфликтное утверждение"
            : tier === "verified"
              ? "✓ подтверждённое утверждение"
              : isStale
                ? "◌ устаревшее утверждение"
                : "? внешнее утверждение",
        tier,
        weight: tier === "conflict" ? 1.0 : isStale ? 0.32 : 0.7,
        provenance: { source: "claim_evidence", stale: isStale },
        integrity,
        confidentiality,
      });
    };

    const targets = resolvedClaimTargetsById.get(cl.id) ?? resolveClaimTargets(cl);
    const linkedAdrIds = new Set(targets.adrCodes.map((adr) => `adr:${adr}`));
    for (const code of targets.taskCodes) {
      addClaimTarget(`task:${code}`);
    }
    for (const comp of targets.c4Ids) {
      addClaimTarget(`c4:${comp}`);
    }
    for (const adr of targets.adrCodes) {
      addClaimTarget(`adr:${adr}`);
    }
    for (const slug of targets.capSlugs) {
      const specId = `spec:${slug}`;
      if (!nodesById.has(specId)) continue;
      const governingAdrs = getSpecGoverningAdrs(mediation, specId);
      if (governingAdrs.some((adrId) => linkedAdrIds.has(adrId))) {
        continue;
      }
      if (governingAdrs.length > 0) {
        for (const adrId of governingAdrs) addClaimTarget(adrId);
        continue;
      }
      recordMediationFinding(mediation, {
        from: claimId,
        to: specId,
        kind: "work_unmediated",
      });
      addEdge(
        makeUnmediatedWorkSpecEdge(claimId, specId, {
          kind:
            tier === "conflict"
              ? "contradicts"
              : tier === "verified"
                ? "supports"
                : "applies_to",
          provenance: { source: "claim_evidence", stale: isStale },
          integrity,
          confidentiality,
          weight: tier === "conflict" ? 1.0 : isStale ? 0.32 : 0.7,
        }),
      );
    }
  }
}
