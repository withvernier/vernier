import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import * as React from "react";
import {
  resolveReviewDetailId,
  resolveTaskDetailId,
  useReviewDetail,
  useTaskDetail,
} from "@/api/desk/detail";
import { isDeskLiveMode } from "@/api/desk/sse";
import { useGetGitDiff } from "@/api/generated/desk";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { buildRawDiffFiles } from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  matchFocusTarget,
  type DiffFocusTarget,
} from "@/features/stream/stream-diff-comments";
import { currentProof, summarizeProof } from "@/features/task-timeline/review-proof";
import type { StreamEntity } from "@/lib/stream-items";
import { resolveTaskReviewContexts } from "./entity-provenance-footer";
import { ResultChecksCard } from "./result-checks-section";
import { ResultFilesCard } from "./result-files-section";
import { ResultOverviewCard } from "./result-overview-section";
import {
  buildUnifiedCheckSummary,
  formatHonestScopeCount,
  hasWorkResultContent,
  type LatestResultMeta,
  resolveLatestResultMeta,
} from "./result-summary-helpers";
import {
  fetchReviewArtifactsBatch,
  partitionAndOrderLogArtifacts,
  type ReviewArtifact,
} from "./review-artifacts-model";
import { extractEntityFactSheet, RunPassportStrip } from "./run-passport-strip";

export { formatHonestScopeCount, hasWorkResultContent, resolveLatestResultMeta };

const INERT_RESULT_QUERY_CLIENT = new QueryClient({
  defaultOptions: {
    queries: {
      enabled: false,
      retry: false,
      staleTime: Infinity,
    },
  },
});

function useHonestGitDiffData(
  entity: StreamEntity,
  enabled: boolean,
  selectedCommitSha?: string,
  selectedPartKey?: string,
  selectedRequestId?: number,
): { files: MockDiffFile[]; additions: number; deletions: number } {
  const contextClient = React.useContext(QueryClientContext);
  const isLive = isDeskLiveMode();
  const diffTargets = React.useMemo(
    () => (enabled ? collectEntityDiffTargets(entity) : []),
    [entity, enabled],
  );
  const primaryTarget = React.useMemo(() => {
    if (diffTargets.length === 0) {
      return selectedCommitSha ? { head: selectedCommitSha } : null;
    }
    const matched = matchFocusTarget(diffTargets, {
      requestId: selectedRequestId,
      commitSha: selectedCommitSha,
      partKey: selectedPartKey,
    });
    if (matched) return matched;
    if (selectedCommitSha) {
      const baseTarget = diffTargets[0];
      return {
        repo: baseTarget?.repo,
        base: baseTarget?.base,
        head: selectedCommitSha,
      };
    }
    if (selectedPartKey) {
      const first = diffTargets[0];
      if (
        first?.partKey &&
        first.partKey.trim().toLowerCase() !==
          selectedPartKey.trim().toLowerCase()
      ) {
        return null;
      }
    }
    return diffTargets[0] ?? null;
  }, [diffTargets, selectedCommitSha, selectedPartKey, selectedRequestId]);
  const shouldFetch =
    enabled && isLive && Boolean(contextClient) && Boolean(primaryTarget?.head);

  const gitDiffQuery = useGetGitDiff(
    {
      repo: primaryTarget?.repo,
      base: primaryTarget?.base,
      head: primaryTarget?.head ?? "",
    },
    {
      query: {
        enabled: shouldFetch,
        retry: false,
        staleTime: 60_000,
      },
    },
    contextClient ?? INERT_RESULT_QUERY_CLIENT,
  );

  return React.useMemo(() => {
    if (!gitDiffQuery.data) return { files: [], additions: 0, deletions: 0 };
    const files = buildRawDiffFiles({
      gitDiff: gitDiffQuery.data,
      planDiff: undefined,
      openspecFiles: [],
      entityCode: entity.code,
      isLive,
      demoDiffFixtures: null,
    });
    let additions = 0;
    let deletions = 0;
    for (const f of files) {
      additions += f.additions;
      deletions += f.deletions;
    }
    return { files, additions, deletions };
  }, [gitDiffQuery.data, entity.code, isLive]);
}

function useResultArtifacts(
  visible: boolean,
  requestIdsKey: string,
): ReviewArtifact[] {
  const [artifacts, setArtifacts] = React.useState<ReviewArtifact[]>([]);

  React.useEffect(() => {
    if (!visible || !requestIdsKey || !isDeskLiveMode()) {
      setArtifacts([]);
      return;
    }
    let cancelled = false;
    const ids = requestIdsKey
      .split(",")
      .map(Number)
      .filter((n) => n > 0);
    void fetchReviewArtifactsBatch(ids).then((loaded: ReviewArtifact[]) => {
      if (!cancelled) setArtifacts(loaded);
    });
    return () => {
      cancelled = true;
    };
  }, [visible, requestIdsKey]);

  return artifacts;
}

function useWorkResultProofData(
  entity: StreamEntity,
  meta: LatestResultMeta,
  reviewCtx: ReturnType<typeof resolveTaskReviewContexts>,
  artifacts: ReviewArtifact[],
) {
  const proof = React.useMemo(() => currentProof(entity), [entity]);
  const effectiveEvidence =
    meta.latestReview?.evidence?.length
      ? meta.latestReview.evidence
      : proof.evidence;
  const effectiveOutcomes =
    meta.latestReview?.checkOutcomes ?? proof.outcomes ?? [];
  const activeRequestId =
    meta.latestReview?.id ?? meta.latestPart?.requestId ?? undefined;
  const activePartKey =
    meta.latestPart?.key ?? meta.latestReview?.key ?? undefined;
  const activePartUpper = activePartKey?.trim().toUpperCase();
  const hasMultiplePartsInTreeMap =
    Object.keys(reviewCtx.expectedTreeShaByPart).length > 1;
  const activeExpectedTreeSha =
    (activeRequestId
      ? reviewCtx.expectedTreeShaByRequest[activeRequestId]
      : undefined) ??
    (activePartUpper
      ? reviewCtx.expectedTreeShaByPart[activePartUpper]
      : undefined) ??
    (hasMultiplePartsInTreeMap && activePartUpper
      ? undefined
      : reviewCtx.expectedTreeSha);

  const summarized = React.useMemo(
    () =>
      summarizeProof({
        evidence: effectiveEvidence,
        expectedSha: meta.commitSha || proof.expectedSha,
        partKey: meta.latestPart?.key ?? proof.partKey,
        requestId: activeRequestId ?? reviewCtx.requestIds[0] ?? proof.requestId,
        requiredChecks: meta.latestPart?.requiredChecks ?? proof.requiredChecks,
        outcomes: effectiveOutcomes,
        guardPassed: meta.guardPassed ?? proof.guardPassed,
      }),
    [
      effectiveEvidence,
      meta.commitSha,
      meta.latestPart?.key,
      meta.latestPart?.requiredChecks,
      meta.guardPassed,
      activeRequestId,
      proof.expectedSha,
      proof.partKey,
      proof.requestId,
      proof.requiredChecks,
      proof.guardPassed,
      reviewCtx.requestIds,
      effectiveOutcomes,
    ],
  );

  const screenshots = React.useMemo(
    () => artifacts.filter((a) => a.kind === "screenshot"),
    [artifacts],
  );
  const logGroups = React.useMemo(
    () =>
      partitionAndOrderLogArtifacts(
        artifacts.filter((a) => a.kind !== "screenshot"),
        activeExpectedTreeSha,
        reviewCtx.expectedTreeShaByRequest,
        reviewCtx.expectedTreeShaByPart,
      ),
    [
      artifacts,
      activeExpectedTreeSha,
      reviewCtx.expectedTreeShaByRequest,
      reviewCtx.expectedTreeShaByPart,
    ],
  );

  const checkData = React.useMemo(
    () =>
      buildUnifiedCheckSummary({
        summarized,
        primaryLogs: logGroups.primary,
        effectiveOutcomes,
        commitSha: meta.commitSha,
        expectedTreeSha: activeExpectedTreeSha,
        requestId: activeRequestId,
        partKey: activePartKey,
        guardPassed: meta.guardPassed,
      }),
    [
      summarized,
      logGroups.primary,
      effectiveOutcomes,
      meta.commitSha,
      activeExpectedTreeSha,
      activeRequestId,
      activePartKey,
      meta.guardPassed,
    ],
  );

  return { screenshots, checkData };
}

function useResultFactSheet(entity: StreamEntity, meta: LatestResultMeta, visible: boolean) {
  const taskDetailId = visible ? resolveTaskDetailId(entity) : null;
  const reviewDetailId = visible && !taskDetailId ? resolveReviewDetailId(entity) : null;
  const live = visible && isDeskLiveMode();
  const taskDetail = useTaskDetail(taskDetailId, { enabled: live && Boolean(taskDetailId) });
  const reviewDetail = useReviewDetail(reviewDetailId, { enabled: live && Boolean(reviewDetailId) });
  return React.useMemo(
    () =>
      extractEntityFactSheet(entity, {
        rawTask: taskDetail.rawTask,
        rawReview: reviewDetail.rawReview,
        requestId: meta.latestReview?.id ?? meta.latestPart?.requestId,
        partKey: meta.latestPart?.key,
        commitSha: meta.commitSha,
      }),
    [
      entity, taskDetail.rawTask, reviewDetail.rawReview,
      meta.latestReview?.id, meta.latestPart?.requestId, meta.latestPart?.key, meta.commitSha,
    ],
  );
}

function useSelectedResultPart(entityCode: string) {
  const [selectedPartState, setSelectedPartState] = React.useState<{
    entityCode: string;
    partKey?: string;
  }>({ entityCode });
  const selectedPartKey =
    selectedPartState.entityCode === entityCode
      ? selectedPartState.partKey
      : undefined;
  const selectPartKey = React.useCallback(
    (partKey: string) => {
      setSelectedPartState({ entityCode, partKey });
    },
    [entityCode],
  );
  return { selectedPartKey, selectPartKey };
}

function useResultChecksOpen(
  entityCode: string,
  defaultChecksOpen: boolean,
  hasExplicitFailure: boolean,
) {
  const [checksOpen, setChecksOpen] = React.useState(defaultChecksOpen);
  const userToggledRef = React.useRef(false);
  const prevEntityCodeRef = React.useRef(entityCode);

  React.useEffect(() => {
    if (prevEntityCodeRef.current !== entityCode) {
      prevEntityCodeRef.current = entityCode;
      userToggledRef.current = false;
      setChecksOpen(defaultChecksOpen);
      return;
    }
    if (!userToggledRef.current && hasExplicitFailure) {
      setChecksOpen(true);
    }
  }, [entityCode, defaultChecksOpen, hasExplicitFailure]);

  const handleOpenChange = React.useCallback((next: boolean) => {
    userToggledRef.current = true;
    setChecksOpen(next);
  }, []);

  return { checksOpen, handleOpenChange };
}

export function WorkResultSummaryCard({
  entity,
  activeCollisionsCount = 0,
  onOpenDiffSheet,
  onHoverLinkSheet,
}: {
  entity: StreamEntity;
  diffOpen: boolean;
  activeCollisionsCount?: number;
  isMutating?: boolean;
  cleanupWorktree?: boolean;
  onCleanupWorktreeChange?: (checked: boolean) => void;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
}) {
  const visible = React.useMemo(() => hasWorkResultContent(entity), [entity]);
  const { selectedPartKey, selectPartKey } = useSelectedResultPart(entity.code);
  const meta = React.useMemo(
    () => resolveLatestResultMeta(entity, selectedPartKey),
    [entity, selectedPartKey],
  );
  const activeRequestId =
    meta.latestReview?.id ?? meta.latestPart?.requestId ?? undefined;
  const diffData = useHonestGitDiffData(
    entity,
    visible,
    meta.commitSha || undefined,
    meta.latestPart?.key,
    activeRequestId,
  );
  const reviewCtx = React.useMemo(
    () =>
      visible
        ? resolveTaskReviewContexts(entity)
        : {
            requestIds: [],
            expectedTreeSha: undefined,
            expectedTreeShaByRequest: {},
            expectedTreeShaByPart: {},
          },
    [entity, visible],
  );
  const factSheet = useResultFactSheet(entity, meta, visible);
  const artifacts = useResultArtifacts(visible, reviewCtx.requestIds.join(","));
  const { screenshots, checkData } = useWorkResultProofData(
    entity,
    meta,
    reviewCtx,
    artifacts,
  );
  const handleOpenDiffSheet = React.useCallback(
    (focusTarget?: DiffFocusTarget) => {
      onOpenDiffSheet({
        section: "diff",
        partKey: meta.latestPart?.key,
        commitSha: meta.commitSha || undefined,
        requestId: activeRequestId,
        ...focusTarget,
      });
    },
    [onOpenDiffSheet, meta.latestPart?.key, meta.commitSha, activeRequestId],
  );
  const defaultChecksOpen =
    checkData.hasExplicitFailure || meta.isMergeDue || meta.isInReview;
  const { checksOpen, handleOpenChange } = useResultChecksOpen(
    entity.code,
    defaultChecksOpen,
    checkData.hasExplicitFailure,
  );

  if (!visible) return null;

  return (
    <div data-work-result-card={entity.code} className="space-y-3">
      <ResultOverviewCard
        entity={entity}
        meta={meta}
        diffFilesCount={diffData.files.length}
        hasA4Failure={checkData.hasA4Failure}
        activeCollisionsCount={activeCollisionsCount}
        onSelectPartKey={selectPartKey}
        onOpenDiffSheet={handleOpenDiffSheet}
        onHoverLinkSheet={onHoverLinkSheet}
      />

      <RunPassportStrip
        factSheet={factSheet}
        testGuardPassed={meta.guardPassed}
        checkOutcomes={meta.latestReview?.checkOutcomes}
      />

      <ResultChecksCard
        checksOpen={checksOpen}
        onOpenChange={handleOpenChange}
        checkData={checkData}
        guardPassed={meta.guardPassed}
        screenshots={screenshots}
        expectedTreeSha={reviewCtx.expectedTreeSha}
        expectedTreeShaByRequest={reviewCtx.expectedTreeShaByRequest}
        expectedTreeShaByPart={reviewCtx.expectedTreeShaByPart}
      />

      <ResultFilesCard
        entityCode={entity.code}
        files={diffData.files}
        additions={diffData.additions}
        deletions={diffData.deletions}
        rawPaths={meta.rawPaths}
        onOpenDiffSheet={handleOpenDiffSheet}
        onHoverLinkSheet={onHoverLinkSheet}
      />
    </div>
  );
}
