import * as React from "react";
import {
  resolveReviewDetailId,
  resolveTaskDetailId,
  useReviewDetail,
  useTaskDetail,
} from "@/api/desk/detail";
import { useTaskHunkNotes } from "@/api/desk/hunk-notes";
import { normalizeProvenancePath, type ProvenanceReport } from "@/api/desk/hunk-provenance";
import type { EntityDiffTarget } from "@/features/stream/stream-diff-pane";
import type { Locale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import type { DiffContextPocketTab } from "./diff-context-pocket";
import type { DiffFactSheetFilterSets } from "./diff-filter-bar";
import {
  type DiffFileLike,
  type IntentDriftReport,
  isGeneratedNoise,
  normalizeDiffPath,
  type OrderedDiffFile,
} from "./diff-flow-order";
import { getDiffMutationLabels, useDiffMutationSummary } from "./diff-mutation-banner";
import {
  buildMutationLineAnnotations,
  type DiffMutationSummary,
  getMutationFileSet,
} from "./diff-mutation-summary";
import {
  deriveDiffProofSummary,
  type DiffProofSummary,
  type DiffProofSummaryInput,
} from "./diff-proof-summary-bar";
import {
  type CommitFactSheet,
  extractEntityFactSheet,
  extractFactSheetDiffSets,
  summarizeFactSheet,
} from "./run-passport-strip";

const PASSED_CHECK_STATUSES = new Set(["passed", "pass", "ok", "verified", "green", "success"]);

export interface DiffProvenanceProofMetrics {
  isDegraded: boolean;
  blindEditCount: number;
  unobservedDiffCount: number;
  uncertaintyPaths: Set<string>;
}

export interface BuildDiffProofInputParams {
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  driftReport: IntentDriftReport;
  mutationSummary: DiffMutationSummary | null;
  factSheet: CommitFactSheet | null;
  provenanceReport: ProvenanceReport | null;
  staleFileSet: ReadonlySet<string>;
  notesCount?: number;
  subthreadCount?: number;
}

export interface CollectUncertaintyPathsParams {
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  mutantFileSet: ReadonlySet<string>;
  staleFileSet: ReadonlySet<string>;
  factFilterSets?: DiffFactSheetFilterSets;
  provenanceReport: ProvenanceReport | null;
}

export interface UseDiffSheetProofParams<T extends DiffFileLike> {
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  isLive: boolean;
  orderedFiles: readonly OrderedDiffFile<T>[];
  filteredOrderedFiles: OrderedDiffFile<T>[];
  visibleNavPaths: string[];
  hideGenerated: boolean;
  driftReport: IntentDriftReport;
  outOfPlanSet: ReadonlySet<string>;
  highRiskSet: ReadonlySet<string>;
  mutantFileSet: ReadonlySet<string>;
  mutationSummary: DiffMutationSummary | null;
  factSheet: CommitFactSheet | null;
  factFilterSets?: DiffFactSheetFilterSets;
  provenanceReport: ProvenanceReport | null;
  staleFileSet: ReadonlySet<string>;
  onResetQuickFilter: () => void;
}

export interface DiffSheetProofAndPocketState<T extends DiffFileLike> {
  summary: DiffProofSummary;
  detailsExpanded: boolean;
  toggleDetails: () => void;
  isUncertaintyFilterEffective: boolean;
  toggleUncertaintyFilter: () => void;
  clearUncertaintyFilter: () => void;
  displayedOrderedFiles: OrderedDiffFile<T>[];
  displayedVisibleNavPaths: string[];
  pocketOpen: boolean;
  setPocketOpen: React.Dispatch<React.SetStateAction<boolean>>;
  pocketTab: DiffContextPocketTab;
  setPocketTab: React.Dispatch<React.SetStateAction<DiffContextPocketTab>>;
  handleOpenPocket: (tab: DiffContextPocketTab) => void;
}

function normalizeOptionalKey(value?: string | null): string {
  return (value ?? "").trim().toLowerCase();
}

function shaPrefixMatch(a?: string | null, b?: string | null): boolean {
  const left = normalizeOptionalKey(a);
  const right = normalizeOptionalKey(b);
  return Boolean(left && right && (left === right || left.startsWith(right) || right.startsWith(left)));
}

function findMatchingHistoryItem(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
) {
  if (!entity.history || entity.history.length === 0) return null;
  if (activeTarget?.requestId) {
    const byReq = entity.history.find((item) => item.id === activeTarget.requestId);
    if (byReq) return byReq;
  }
  const targetPart = normalizeOptionalKey(activeTarget?.partKey);
  const targetSha = normalizeOptionalKey(activeTarget?.head);
  for (let i = entity.history.length - 1; i >= 0; i -= 1) {
    const item = entity.history[i];
    if (targetSha && shaPrefixMatch(item.commitSha, targetSha)) return item;
    if (!targetSha && targetPart && normalizeOptionalKey(item.key) === targetPart) return item;
  }
  return null;
}

export function extractDiffCheckCounts(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  factSheet: CommitFactSheet | null,
): { checksPassed: number; checksTotal: number } {
  const activeHistory = findMatchingHistoryItem(entity, activeTarget);
  if (activeHistory?.checkOutcomes && activeHistory.checkOutcomes.length > 0) {
    const outcomes = activeHistory.checkOutcomes;
    return {
      checksPassed: outcomes.filter((o) => o.passed).length,
      checksTotal: outcomes.length,
    };
  }

  const evidence =
    (activeHistory?.evidence && activeHistory.evidence.length > 0 ? activeHistory.evidence : null) ??
    (entity.reviewItem?.evidence && entity.reviewItem.evidence.length > 0
      ? entity.reviewItem.evidence
      : null) ??
    (entity.liveRef?.evidence && entity.liveRef.evidence.length > 0
      ? entity.liveRef.evidence
      : null);
  if (evidence) {
    return {
      checksPassed: evidence.filter((item) => item.status === "passed").length,
      checksTotal: evidence.length,
    };
  }

  if (factSheet) {
    const digest = summarizeFactSheet(factSheet);
    if (digest.impactTotalCount > 0 && digest.unevaluatedCount === 0) {
      return {
        checksPassed: digest.evaluatedCount,
        checksTotal: digest.impactTotalCount,
      };
    }
  }

  if (entity.inputChecks && entity.inputChecks.length > 0) {
    const targetPart = normalizeOptionalKey(activeTarget?.partKey);
    const scoped = targetPart
      ? entity.inputChecks.filter((c) => normalizeOptionalKey(c.part) === targetPart)
      : entity.inputChecks;
    const checks = scoped.length > 0 ? scoped : entity.inputChecks;
    return {
      checksPassed: checks.filter((c) => PASSED_CHECK_STATUSES.has(normalizeOptionalKey(c.status)))
        .length,
      checksTotal: checks.length,
    };
  }

  return { checksPassed: 0, checksTotal: 0 };
}

export function extractProvenanceProofMetrics(
  report: ProvenanceReport | null | undefined,
): DiffProvenanceProofMetrics {
  const uncertaintyPaths = new Set<string>();
  if (!report) {
    return { isDegraded: false, blindEditCount: 0, unobservedDiffCount: 0, uncertaintyPaths };
  }

  const isDegraded = report.coverage !== "full" || report.epistemic === "not_observed";
  let fileBlindCount = 0;
  let fileUnobservedCount = 0;

  for (const file of report.files) {
    const cleanPath = normalizeDiffPath(normalizeProvenancePath(file.path) || file.path);
    if (file.label === "blind_edit") {
      fileBlindCount += 1;
      if (cleanPath) uncertaintyPaths.add(cleanPath);
    } else if (!isDegraded && file.label === "unobserved_diff") {
      fileUnobservedCount += 1;
      if (cleanPath) uncertaintyPaths.add(cleanPath);
    }
  }

  if (!isDegraded) {
    for (const rawPath of report.unobserved_paths) {
      const cleanPath = normalizeDiffPath(normalizeProvenancePath(rawPath) || rawPath);
      if (cleanPath) uncertaintyPaths.add(cleanPath);
    }
  }

  const blindEditCount = Math.max(report.summary.blind_edit, fileBlindCount);
  const unobservedDiffCount = isDegraded
    ? 0
    : Math.max(report.summary.unobserved_diff, report.unobserved_paths.length, fileUnobservedCount);

  return { isDegraded, blindEditCount, unobservedDiffCount, uncertaintyPaths };
}

export function buildDiffProofSummaryInput({
  entity,
  activeTarget,
  driftReport,
  mutationSummary,
  factSheet,
  provenanceReport,
  staleFileSet,
  notesCount = 0,
  subthreadCount = 0,
}: BuildDiffProofInputParams): DiffProofSummaryInput {
  const { checksPassed, checksTotal } = extractDiffCheckCounts(entity, activeTarget, factSheet);
  const factDigest = factSheet ? summarizeFactSheet(factSheet) : null;
  const provMetrics = extractProvenanceProofMetrics(provenanceReport);
  const survivingMutantsCount = mutationSummary
    ? Math.max(
        mutationSummary.survived + mutationSummary.timedOut + mutationSummary.errored,
        mutationSummary.actionableFindings.length,
      )
    : 0;

  return {
    checksPassed,
    checksTotal,
    outOfPlanCount: driftReport.outOfPlan.length,
    highRiskOutOfPlanCount: driftReport.highRiskOutOfPlan.length,
    survivingMutantsCount,
    unwiredCount: factDigest?.unwiredTotal ?? 0,
    unevaluatedCount: factDigest?.unevaluatedCount ?? 0,
    claimMismatchCount: factDigest?.claimsCount ?? 0,
    blindEditCount: provMetrics.blindEditCount,
    unobservedDiffCount: provMetrics.unobservedDiffCount,
    staleFilesCount: staleFileSet.size,
    notesCount,
    subthreadCount,
  };
}

export function collectUncertaintyFileSet({
  outOfPlanSet,
  highRiskSet,
  mutantFileSet,
  staleFileSet,
  factFilterSets,
  provenanceReport,
}: CollectUncertaintyPathsParams): Set<string> {
  const result = new Set<string>();
  const addAll = (paths?: ReadonlySet<string>) => {
    if (!paths) return;
    for (const raw of paths) {
      const clean = normalizeDiffPath(raw);
      if (clean) result.add(clean);
    }
  };

  addAll(outOfPlanSet);
  addAll(highRiskSet);
  addAll(mutantFileSet);
  addAll(staleFileSet);
  addAll(factFilterSets?.unwiredFileSet);
  addAll(factFilterSets?.unevaluatedFileSet);
  addAll(factFilterSets?.claimFileSet);
  addAll(extractProvenanceProofMetrics(provenanceReport).uncertaintyPaths);
  return result;
}

export function filterOrderedFilesByUncertainty<T extends DiffFileLike>(
  orderedFiles: readonly OrderedDiffFile<T>[],
  uncertaintyFileSet: ReadonlySet<string>,
): OrderedDiffFile<T>[] {
  if (uncertaintyFileSet.size === 0) return [...orderedFiles];
  return orderedFiles.filter((item) => uncertaintyFileSet.has(item.path));
}

export function useDiffSheetMutationState(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  isLive: boolean,
  locale: Locale,
  overrideSummary: DiffMutationSummary | null | undefined,
  overrideOutput: string | null | undefined,
) {
  const mutationLabels = getDiffMutationLabels(locale);
  const mutationSummary = useDiffMutationSummary({
    entity,
    activeTarget,
    activeRequestId: activeTarget?.requestId ?? null,
    isLive,
    overrideSummary,
    overrideOutput,
  });
  const mutantFileSet = React.useMemo(() => getMutationFileSet(mutationSummary), [mutationSummary]);
  const mutationAnnotationsByFile = React.useMemo(
    () =>
      buildMutationLineAnnotations(mutationSummary, {
        survived: mutationLabels.badgeSurvived,
        timeout: mutationLabels.badgeTimeout,
        error: mutationLabels.badgeError,
      }),
    [mutationSummary, mutationLabels],
  );
  return { mutationSummary, mutantFileSet, mutationAnnotationsByFile };
}

export function useDiffSheetFactSheet(
  rawEntity: StreamEntity,
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  isLive: boolean,
  diffPaths: readonly string[],
  factSheetProp: CommitFactSheet | null | undefined,
) {
  const taskDetailId = resolveTaskDetailId(rawEntity);
  const reviewDetailId = !taskDetailId ? resolveReviewDetailId(rawEntity) : null;
  const taskDetail = useTaskDetail(taskDetailId, { enabled: isLive && Boolean(taskDetailId) });
  const reviewDetail = useReviewDetail(reviewDetailId, {
    enabled: isLive && Boolean(reviewDetailId),
  });
  const activeFactSheet = React.useMemo(
    () =>
      factSheetProp !== undefined
        ? factSheetProp
        : extractEntityFactSheet(entity, {
            rawTask: taskDetail.rawTask,
            rawReview: reviewDetail.rawReview,
            requestId: activeTarget?.requestId,
            partKey: activeTarget?.partKey,
            commitSha: activeTarget?.head,
          }),
    [
      factSheetProp,
      entity,
      taskDetail.rawTask,
      reviewDetail.rawReview,
      activeTarget?.requestId,
      activeTarget?.partKey,
      activeTarget?.head,
    ],
  );
  const factFilterSets = React.useMemo(() => {
    if (!activeFactSheet) return undefined;
    const sets = extractFactSheetDiffSets(activeFactSheet, diffPaths);
    return {
      unwiredFileSet: sets.unwiredFiles,
      unevaluatedFileSet: sets.unevaluatedFiles,
      claimFileSet: sets.claimFiles,
      claimMismatchCount: sets.claimMismatchCount,
    };
  }, [activeFactSheet, diffPaths]);
  return { activeFactSheet, factFilterSets };
}

function resolveNotesTaskRef(entity: StreamEntity): string | null {
  return (
    resolveTaskDetailId(entity) ??
    entity.liveRef?.taskId?.trim() ??
    entity.inboxItem?.liveRef?.taskId?.trim() ??
    null
  );
}

function useDiffSheetPocketUiState(entityCode: string) {
  const [userDetailsOpen, setUserDetailsOpen] = React.useState<boolean | null>(null);
  const [uncertaintyFilterActive, setUncertaintyFilterActive] = React.useState(false);
  const [pocketOpen, setPocketOpen] = React.useState(false);
  const [pocketTab, setPocketTab] = React.useState<DiffContextPocketTab>("notes");

  const prevEntityCodeRef = React.useRef(entityCode);
  React.useEffect(() => {
    if (prevEntityCodeRef.current !== entityCode) {
      prevEntityCodeRef.current = entityCode;
      setUserDetailsOpen(null);
      setUncertaintyFilterActive(false);
      setPocketOpen(false);
      setPocketTab("notes");
    }
  }, [entityCode]);

  const handleOpenPocket = React.useCallback(
    (tab: DiffContextPocketTab) => {
      if (pocketOpen && pocketTab === tab) {
        setPocketOpen(false);
        return;
      }
      setPocketTab(tab);
      setPocketOpen(true);
    },
    [pocketOpen, pocketTab],
  );

  return {
    userDetailsOpen,
    setUserDetailsOpen,
    uncertaintyFilterActive,
    setUncertaintyFilterActive,
    pocketOpen,
    setPocketOpen,
    pocketTab,
    setPocketTab,
    handleOpenPocket,
  };
}

export function useDiffSheetProofAndPocket<T extends DiffFileLike>(
  params: UseDiffSheetProofParams<T>,
): DiffSheetProofAndPocketState<T> {
  const {
    entity, activeTarget, isLive, orderedFiles, filteredOrderedFiles, visibleNavPaths,
    hideGenerated, driftReport, outOfPlanSet, highRiskSet, mutantFileSet, mutationSummary,
    factSheet, factFilterSets, provenanceReport, staleFileSet, onResetQuickFilter,
  } = params;
  const ui = useDiffSheetPocketUiState(entity.code);
  const notesTaskRef = resolveNotesTaskRef(entity);
  const notesQuery = useTaskHunkNotes(
    notesTaskRef,
    { part: activeTarget?.partKey },
    { enabled: isLive && Boolean(notesTaskRef) },
  );
  const notesCount = notesQuery.data?.notes.length ?? 0;

  const provMetrics = React.useMemo(
    () => extractProvenanceProofMetrics(provenanceReport),
    [provenanceReport],
  );
  const summary = React.useMemo(
    () =>
      deriveDiffProofSummary(
        buildDiffProofSummaryInput({
          entity, activeTarget, driftReport, mutationSummary,
          factSheet, provenanceReport, staleFileSet, notesCount,
        }),
      ),
    [entity, activeTarget, driftReport, mutationSummary, factSheet, provenanceReport, staleFileSet, notesCount],
  );
  const uncertaintyFileSet = React.useMemo(
    () =>
      collectUncertaintyFileSet({
        outOfPlanSet, highRiskSet, mutantFileSet, staleFileSet, factFilterSets, provenanceReport,
      }),
    [outOfPlanSet, highRiskSet, mutantFileSet, staleFileSet, factFilterSets, provenanceReport],
  );

  const defaultDetailsExpanded = summary.mode === "uncertainty" || provMetrics.isDegraded;
  const detailsExpanded = ui.userDetailsOpen !== null ? ui.userDetailsOpen : defaultDetailsExpanded;
  const isUncertaintyFilterEffective =
    ui.uncertaintyFilterActive && summary.mode === "uncertainty";

  const displayedOrderedFiles = React.useMemo(
    () =>
      isUncertaintyFilterEffective
        ? filterOrderedFilesByUncertainty(orderedFiles, uncertaintyFileSet)
        : filteredOrderedFiles,
    [isUncertaintyFilterEffective, orderedFiles, uncertaintyFileSet, filteredOrderedFiles],
  );
  const displayedVisibleNavPaths = React.useMemo(
    () =>
      isUncertaintyFilterEffective
        ? displayedOrderedFiles
            .filter((item) => !hideGenerated || !(item.isGenerated || isGeneratedNoise(item.path)))
            .map((item) => item.path)
        : visibleNavPaths,
    [isUncertaintyFilterEffective, displayedOrderedFiles, hideGenerated, visibleNavPaths],
  );

  const toggleDetails = React.useCallback(() => {
    ui.setUserDetailsOpen((prev) => !(prev !== null ? prev : defaultDetailsExpanded));
  }, [ui.setUserDetailsOpen, defaultDetailsExpanded]);

  const toggleUncertaintyFilter = React.useCallback(() => {
    ui.setUncertaintyFilterActive((prev) => {
      const next = !prev;
      if (next) onResetQuickFilter();
      return next;
    });
  }, [ui.setUncertaintyFilterActive, onResetQuickFilter]);

  const clearUncertaintyFilter = React.useCallback(
    () => ui.setUncertaintyFilterActive(false),
    [ui.setUncertaintyFilterActive],
  );

  return {
    summary, detailsExpanded, toggleDetails, isUncertaintyFilterEffective,
    toggleUncertaintyFilter, clearUncertaintyFilter, displayedOrderedFiles,
    displayedVisibleNavPaths, pocketOpen: ui.pocketOpen, setPocketOpen: ui.setPocketOpen,
    pocketTab: ui.pocketTab, setPocketTab: ui.setPocketTab, handleOpenPocket: ui.handleOpenPocket,
  };
}
