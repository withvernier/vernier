import * as React from "react";
import { resolveReviewDetailId, resolveTaskDetailId } from "@/api/desk/detail";
import {
  type FileProvenance,
  indexFileProvenanceByPath,
  type ProvenanceReport,
  useReviewProvenance,
  useTaskProvenance,
} from "@/api/desk/hunk-provenance";
import type { DiffLineAnnotationsByFile } from "@/components/ui/code-diff";
import type { EntityDiffTarget } from "@/features/stream/stream-diff-pane";
import type { Locale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { mergeDiffLineAnnotations } from "./diff-hunk-notes-model";
import { buildProvenanceLineAnnotations } from "./diff-provenance-badges";
import { getDiffProvenanceLabels } from "./diff-provenance-labels";

export interface DiffSheetProvenanceState {
  report: ProvenanceReport | null;
  byFile: ReadonlyMap<string, FileProvenance>;
  mergedAnnotations: DiffLineAnnotationsByFile | null;
}

export function mergeProvenanceAndMutationAnnotations(
  mutationAnnotations: DiffLineAnnotationsByFile | null | undefined,
  provenanceAnnotations: DiffLineAnnotationsByFile | null | undefined,
): DiffLineAnnotationsByFile | null {
  const merged = mergeDiffLineAnnotations(
    mutationAnnotations ?? undefined,
    provenanceAnnotations ?? undefined,
  );
  return merged && merged.size > 0 ? merged : null;
}

export function useDiffSheetProvenance({
  rawEntity,
  entity,
  activeTarget,
  isLive,
  locale,
  provenanceProp,
  mutationAnnotations,
}: {
  rawEntity: StreamEntity;
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  isLive: boolean;
  locale: Locale;
  provenanceProp?: ProvenanceReport | null;
  mutationAnnotations: DiffLineAnnotationsByFile;
}): DiffSheetProvenanceState {
  const directReviewId = activeTarget?.requestId ?? resolveReviewDetailId(rawEntity);
  const taskRef = resolveTaskDetailId(rawEntity) ?? (entity.code?.trim() || null);
  const shouldFetch = isLive && provenanceProp === undefined;

  const reviewQuery = useReviewProvenance(directReviewId, {
    enabled: shouldFetch && Boolean(directReviewId),
  });
  const taskQuery = useTaskProvenance(
    taskRef,
    { part: activeTarget?.partKey, requestId: activeTarget?.requestId },
    { enabled: shouldFetch && !directReviewId && Boolean(taskRef) },
  );

  const report = React.useMemo<ProvenanceReport | null>(() => {
    if (provenanceProp !== undefined) return provenanceProp;
    const response = reviewQuery.data ?? taskQuery.data;
    if (!response) return null;
    if (!response.has_snapshot && response.provenance.files.length === 0) return null;
    return response.provenance;
  }, [provenanceProp, reviewQuery.data, taskQuery.data]);

  const byFile = React.useMemo(() => indexFileProvenanceByPath(report), [report]);
  const provenanceAnnotations = React.useMemo(
    () => buildProvenanceLineAnnotations(report, getDiffProvenanceLabels(locale)),
    [report, locale],
  );
  const mergedAnnotations = React.useMemo(
    () => mergeProvenanceAndMutationAnnotations(mutationAnnotations, provenanceAnnotations),
    [mutationAnnotations, provenanceAnnotations],
  );

  return { report, byFile, mergedAnnotations };
}
