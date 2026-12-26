import type {
  ProvenanceCoverage,
  ProvenanceEpistemic,
  ProvenanceLabel,
  ProvenanceReason,
} from "@/api/desk/hunk-provenance";
import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";

export interface DiffProvenanceLabels {
  sectionTitle: string;
  summaryAriaLabel: string;
  labels: Record<ProvenanceLabel, string>;
  descriptions: Record<ProvenanceLabel, string>;
  coverage: Record<ProvenanceCoverage, string>;
  epistemic: Record<ProvenanceEpistemic, string>;
  reasons: Record<ProvenanceReason, string>;
  degradedNotice: string;
  unobservedAlert: string;
  unobservedCountNote: string;
  blindEditCountNote: string;
  unavailableNotice: string;
  hunksLabel: string;
}

function buildDiffProvenanceLabels(locale: Locale): DiffProvenanceLabels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    sectionTitle: tr("diffProvenance.sectionTitle"),
    summaryAriaLabel: tr("diffProvenance.summaryAriaLabel"),
    labels: {
      agent_observed: tr("diffProvenance.labels.agent_observed"),
      blind_edit: tr("diffProvenance.labels.blind_edit"),
      carried_over: tr("diffProvenance.labels.carried_over"),
      human_direct: tr("diffProvenance.labels.human_direct"),
      unobserved_diff: tr("diffProvenance.labels.unobserved_diff"),
      not_observed: tr("diffProvenance.labels.not_observed"),
    },
    descriptions: {
      agent_observed: tr("diffProvenance.descriptions.agent_observed"),
      blind_edit: tr("diffProvenance.descriptions.blind_edit"),
      carried_over: tr("diffProvenance.descriptions.carried_over"),
      human_direct: tr("diffProvenance.descriptions.human_direct"),
      unobserved_diff: tr("diffProvenance.descriptions.unobserved_diff"),
      not_observed: tr("diffProvenance.descriptions.not_observed"),
    },
    coverage: {
      full: tr("diffProvenance.coverage.full"),
      partial: tr("diffProvenance.coverage.partial"),
      none: tr("diffProvenance.coverage.none"),
      unknown: tr("diffProvenance.coverage.unknown"),
    },
    epistemic: {
      observed_fact: tr("diffProvenance.epistemic.observed_fact"),
      not_observed: tr("diffProvenance.epistemic.not_observed"),
    },
    reasons: {
      matched_prev_decision_blob: tr("diffProvenance.reasons.matched_prev_decision_blob"),
      confirmed_human_direct: tr("diffProvenance.reasons.confirmed_human_direct"),
      incomplete_trace_coverage: tr("diffProvenance.reasons.incomplete_trace_coverage"),
      blind_edit_tp: tr("diffProvenance.reasons.blind_edit_tp"),
      blob_snapshot_matched: tr("diffProvenance.reasons.blob_snapshot_matched"),
      read_and_written: tr("diffProvenance.reasons.read_and_written"),
      observed_write_event: tr("diffProvenance.reasons.observed_write_event"),
      no_observed_write_event: tr("diffProvenance.reasons.no_observed_write_event"),
      blob_mismatch_after_agent_write: tr("diffProvenance.reasons.blob_mismatch_after_agent_write"),
    },
    degradedNotice: tr("diffProvenance.degradedNotice"),
    unobservedAlert: tr("diffProvenance.unobservedAlert"),
    unobservedCountNote: tr("diffProvenance.unobservedCountNote"),
    blindEditCountNote: tr("diffProvenance.blindEditCountNote"),
    unavailableNotice: tr("diffProvenance.unavailableNotice"),
    hunksLabel: tr("diffProvenance.hunksLabel"),
  };
}

const diffProvenanceResolver = createLazyLocaleResolver(
  buildDiffProvenanceLabels,
);

export const DIFF_PROVENANCE_LABELS: Readonly<
  Record<Locale, DiffProvenanceLabels>
> = diffProvenanceResolver.map;

export function getDiffProvenanceLabels(locale: Locale): DiffProvenanceLabels {
  return diffProvenanceResolver.get(locale);
}

export function formatProvenanceReason(
  reason: string | undefined,
  labels: DiffProvenanceLabels,
): string | undefined {
  const clean = reason?.trim();
  if (!clean) return undefined;
  const known = labels.reasons[clean as ProvenanceReason];
  return known ?? clean;
}
