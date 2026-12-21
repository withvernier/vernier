import {
  type AdrMediationTracker,
  getSpecGoverningAdrs,
  makeUnmediatedWorkSpecEdge,
  recordMediationFinding,
} from "./adr-mediation";
import type { GraphNodeIndex } from "./graph-nodes";
import type { GraphBuildInputs, GraphWriter } from "./graph-writer";
import { isStaleClaimState } from "./rules";
import type { EpistemicTier } from "./types";

type ClaimItem = GraphBuildInputs["claims"][number];
type ClaimEdgeKind = "contradicts" | "supports" | "applies_to";

interface ClaimEdgeStyle {
  claimId: string;
  isStale: boolean;
  tier: EpistemicTier;
  kind: ClaimEdgeKind;
  forwardLabel: string;
  reverseLabel: string;
  weight: number;
  integrity: "trusted" | "untrusted";
  confidentiality: "public" | "private";
}

interface ClaimEdgeContext {
  nodesById: GraphWriter["nodesById"];
  addEdge: GraphWriter["addEdge"];
  resolveClaimTargets: GraphNodeIndex["resolveClaimTargets"];
  resolvedClaimTargetsById: GraphNodeIndex["resolvedClaimTargetsById"];
  mediation: AdrMediationTracker;
}

function resolveClaimTier(claimState: ClaimItem["claim_state"]): EpistemicTier {
  if (claimState === "contradicted") return "conflict";
  if (claimState === "verified") return "verified";
  return "inferred";
}

function resolveClaimEdgeKind(tier: EpistemicTier): ClaimEdgeKind {
  if (tier === "conflict") return "contradicts";
  if (tier === "verified") return "supports";
  return "applies_to";
}

function resolveClaimEdgeLabels(
  tier: EpistemicTier,
  isStale: boolean,
): { forwardLabel: string; reverseLabel: string } {
  if (tier === "conflict") {
    return {
      forwardLabel: "≠ противоречит",
      reverseLabel: "≠ конфликтное утверждение",
    };
  }
  if (tier === "verified") {
    return {
      forwardLabel: "✓ подтверждено",
      reverseLabel: "✓ подтверждённое утверждение",
    };
  }
  if (isStale) {
    return {
      forwardLabel: "◌ устаревший вход",
      reverseLabel: "◌ устаревшее утверждение",
    };
  }
  return {
    forwardLabel: "? утверждение о",
    reverseLabel: "? внешнее утверждение",
  };
}

function resolveClaimEdgeWeight(tier: EpistemicTier, isStale: boolean): number {
  if (tier === "conflict") return 1.0;
  return isStale ? 0.32 : 0.7;
}

function buildClaimEdgeStyle(cl: ClaimItem): ClaimEdgeStyle {
  const isStale = isStaleClaimState(cl.claim_state);
  const tier = resolveClaimTier(cl.claim_state);
  const { forwardLabel, reverseLabel } = resolveClaimEdgeLabels(tier, isStale);
  return {
    claimId: `claim:${cl.id}`,
    isStale,
    tier,
    kind: resolveClaimEdgeKind(tier),
    forwardLabel,
    reverseLabel,
    weight: resolveClaimEdgeWeight(tier, isStale),
    integrity: cl.integrity === "trusted" ? "trusted" : "untrusted",
    confidentiality: cl.confidentiality === "private" ? "private" : "public",
  };
}

function emitClaimTargetEdge(
  addEdge: GraphWriter["addEdge"],
  style: ClaimEdgeStyle,
  targetId: string,
): void {
  addEdge({
    from: style.claimId,
    to: targetId,
    kind: style.kind,
    forwardLabel: style.forwardLabel,
    reverseLabel: style.reverseLabel,
    tier: style.tier,
    weight: style.weight,
    provenance: { source: "claim_evidence", stale: style.isStale },
    integrity: style.integrity,
    confidentiality: style.confidentiality,
  });
}

function emitClaimCapSpecEdges(
  capSlugs: string[],
  linkedAdrIds: ReadonlySet<string>,
  style: ClaimEdgeStyle,
  ctx: Pick<ClaimEdgeContext, "nodesById" | "addEdge" | "mediation">,
): void {
  for (const slug of capSlugs) {
    const specId = `spec:${slug}`;
    if (!ctx.nodesById.has(specId)) continue;
    const governingAdrs = getSpecGoverningAdrs(ctx.mediation, specId);
    if (governingAdrs.some((adrId) => linkedAdrIds.has(adrId))) {
      continue;
    }
    if (governingAdrs.length > 0) {
      for (const adrId of governingAdrs) {
        emitClaimTargetEdge(ctx.addEdge, style, adrId);
      }
      continue;
    }
    recordMediationFinding(ctx.mediation, {
      from: style.claimId,
      to: specId,
      kind: "work_unmediated",
    });
    ctx.addEdge(
      makeUnmediatedWorkSpecEdge(style.claimId, specId, {
        kind: style.kind,
        provenance: { source: "claim_evidence", stale: style.isStale },
        integrity: style.integrity,
        confidentiality: style.confidentiality,
        weight: style.weight,
      }),
    );
  }
}

function emitSingleClaimEdges(cl: ClaimItem, ctx: ClaimEdgeContext): void {
  const style = buildClaimEdgeStyle(cl);
  const targets =
    ctx.resolvedClaimTargetsById.get(cl.id) ?? ctx.resolveClaimTargets(cl);
  const linkedAdrIds = new Set(targets.adrCodes.map((adr) => `adr:${adr}`));

  for (const code of targets.taskCodes) {
    emitClaimTargetEdge(ctx.addEdge, style, `task:${code}`);
  }
  for (const comp of targets.c4Ids) {
    emitClaimTargetEdge(ctx.addEdge, style, `c4:${comp}`);
  }
  for (const adr of targets.adrCodes) {
    emitClaimTargetEdge(ctx.addEdge, style, `adr:${adr}`);
  }
  emitClaimCapSpecEdges(targets.capSlugs, linkedAdrIds, style, ctx);
}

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
  const ctx: ClaimEdgeContext = {
    nodesById,
    addEdge,
    resolveClaimTargets,
    resolvedClaimTargetsById,
    mediation,
  };
  for (const cl of claims) {
    emitSingleClaimEdges(cl, ctx);
  }
}
