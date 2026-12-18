import { type EpistemicTier } from "./types";
import { isStaleClaimState } from "./rules";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import type { GraphNodeIndex } from "./graph-nodes";

export function addClaimEdges({
  claims,
  addEdge,
  resolveClaimTargets,
  resolvedClaimTargetsById,
}: Pick<GraphBuildInputs, "claims"> & Pick<GraphWriter, "addEdge"> & Pick<GraphNodeIndex, "resolveClaimTargets" | "resolvedClaimTargetsById">) {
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
      addClaimTarget(`spec:${slug}`);
    }
  }
}
