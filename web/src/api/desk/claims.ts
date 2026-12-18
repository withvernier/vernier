import type { ClaimView } from "@/api/generated/model";

export interface ClaimAttestPayload {
  command_id: string;
  kind: "attestation";
  relation: "supports" | "contradicts" | "supersedes";
  supersedes_id?: string;
  source_ref: { note: string };
}

/**
 * Builds the sequence of append-only claim_evidence payloads needed for an operator
 * attestation. When confirming/clearing a contradicted claim (`relation === "supports"`),
 * each active (non-superseded) `contradicts` record is superseded first so the server
 * transitions `claim_state` cleanly from `contradicted` -> `verified`.
 */
export function buildClaimAttestPayloads(
  claim: ClaimView | undefined,
  relation: "supports" | "contradicts" | "dismiss",
  cmdBase: string,
): ClaimAttestPayload[] {
  const out: ClaimAttestPayload[] = [];
  if (relation === "dismiss") {
    const activeEvidence = (claim?.evidence ?? []).filter(
      (ev) =>
        !ev.superseded &&
        Boolean(ev.id) &&
        (ev.relation === "supports" || ev.relation === "contradicts"),
    );
    activeEvidence.forEach((ev, idx) => {
      out.push({
        command_id: `${cmdBase}-sup-${idx}`,
        kind: "attestation",
        relation: "supersedes",
        supersedes_id: ev.id,
        source_ref: { note: "Утверждение отозвано с рабочего стола" },
      });
    });
    return out;
  }
  if (relation === "supports") {
    const activeContradicts = (claim?.evidence ?? []).filter(
      (ev) => ev.relation === "contradicts" && !ev.superseded && Boolean(ev.id),
    );
    activeContradicts.forEach((ev, idx) => {
      out.push({
        command_id: `${cmdBase}-sup-${idx}`,
        kind: "attestation",
        relation: "supersedes",
        supersedes_id: ev.id,
        source_ref: { note: "Противоречие снято с рабочего стола" },
      });
    });
  }
  out.push({
    command_id: cmdBase,
    kind: "attestation",
    relation,
    source_ref: {
      note:
        relation === "supports"
          ? "Подтверждено с рабочего стола"
          : "Оспорено с рабочего стола",
    },
  });
  return out;
}
