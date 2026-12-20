import { QueryClient, QueryClientContext } from "@tanstack/react-query";
import { Check, Copy } from "lucide-react";
import * as React from "react";
import { isDeskLiveMode } from "@/api/desk/sse";
import { useGetGitDiff } from "@/api/generated/desk";
import { useClipboard } from "@/components/ui/use-clipboard";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { buildRawDiffFiles } from "@/features/stream/stream-diff-data";
import {
  collectEntityDiffTargets,
  type DiffFocusTarget,
} from "@/features/stream/stream-diff-pane";
import { currentProof, summarizeProof } from "@/features/task-timeline/review-proof";
import { cn } from "@/lib/cn";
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

export function InlineCopyMeta({
  value,
  display,
  icon,
  className,
}: {
  value: string;
  display?: string;
  icon?: React.ReactNode;
  className?: string;
}) {
  const { copied, copy } = useClipboard(value, 1600);
  return (
    <button
      type="button"
      onClick={(e) => {
        e.stopPropagation();
        e.preventDefault();
        void copy();
      }}
      title={copied ? "Скопировано" : `Скопировать: ${value}`}
      aria-label={copied ? "Скопировано" : `Скопировать ${value}`}
      data-slot="inline-copy-meta"
      data-copied={copied ? "true" : undefined}
      className={cn(
        "group/icopy inline-flex items-center gap-1 rounded px-1 -mx-1 py-0.5 font-mono text-[11.5px] leading-none tabular-nums transition-colors cursor-pointer outline-none",
        "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
        copied
          ? "bg-success-bg/60 text-success-fg"
          : "text-foreground-secondary hover:bg-surface-hover/80 hover:text-foreground",
        className,
      )}
    >
      {icon && (
        <span className="shrink-0 opacity-70 group-hover/icopy:opacity-100 [&_svg]:size-3">
          {icon}
        </span>
      )}
      <span>{display ?? value}</span>
      {copied ? (
        <Check className="size-2.5 shrink-0 text-success-fg" />
      ) : (
        <Copy className="size-2.5 shrink-0 opacity-0 transition-opacity group-hover/icopy:opacity-75" />
      )}
    </button>
  );
}

function useHonestGitDiffData(
  entity: StreamEntity,
  enabled: boolean,
): { files: MockDiffFile[]; additions: number; deletions: number } {
  const contextClient = React.useContext(QueryClientContext);
  const isLive = isDeskLiveMode();
  const diffTargets = React.useMemo(
    () => (enabled ? collectEntityDiffTargets(entity) : []),
    [entity, enabled],
  );
  const primaryTarget = diffTargets[0] ?? null;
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
    proof.evidence.length > 0
      ? proof.evidence
      : meta.latestReview?.evidence ?? [];
  const effectiveOutcomes =
    meta.latestReview?.checkOutcomes ?? proof.outcomes ?? [];

  const summarized = React.useMemo(
    () =>
      summarizeProof({
        evidence: effectiveEvidence,
        expectedSha: meta.commitSha || proof.expectedSha,
        partKey: meta.latestPart?.key ?? proof.partKey,
        requestId: reviewCtx.requestIds[0] ?? proof.requestId,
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
        reviewCtx.expectedTreeSha,
        reviewCtx.expectedTreeShaByRequest,
        reviewCtx.expectedTreeShaByPart,
      ),
    [
      artifacts,
      reviewCtx.expectedTreeSha,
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
        expectedTreeSha: reviewCtx.expectedTreeSha,
        guardPassed: meta.guardPassed,
      }),
    [
      summarized,
      logGroups.primary,
      effectiveOutcomes,
      meta.commitSha,
      reviewCtx.expectedTreeSha,
      meta.guardPassed,
    ],
  );

  return { screenshots, checkData };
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
  const diffData = useHonestGitDiffData(entity, visible);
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
  const meta = React.useMemo(() => resolveLatestResultMeta(entity), [entity]);
  const artifacts = useResultArtifacts(visible, reviewCtx.requestIds.join(","));
  const { screenshots, checkData } = useWorkResultProofData(
    entity,
    meta,
    reviewCtx,
    artifacts,
  );

  const defaultChecksOpen =
    checkData.hasExplicitFailure || meta.isMergeDue || meta.isInReview;
  const [checksOpen, setChecksOpen] = React.useState(defaultChecksOpen);
  const userToggledChecksRef = React.useRef(false);

  React.useEffect(() => {
    userToggledChecksRef.current = false;
    setChecksOpen(
      meta.isMergeDue || meta.isInReview || checkData.hasExplicitFailure,
    );
  }, [entity.code]);

  React.useEffect(() => {
    if (!userToggledChecksRef.current && checkData.hasExplicitFailure) {
      setChecksOpen(true);
    }
  }, [checkData.hasExplicitFailure]);

  if (!visible) return null;

  return (
    <div data-work-result-card={entity.code} className="space-y-3">
      <ResultOverviewCard
        entity={entity}
        meta={meta}
        diffFilesCount={diffData.files.length}
        hasA4Failure={checkData.hasA4Failure}
        activeCollisionsCount={activeCollisionsCount}
        onOpenDiffSheet={onOpenDiffSheet}
        onHoverLinkSheet={onHoverLinkSheet}
      />

      <ResultChecksCard
        checksOpen={checksOpen}
        onOpenChange={(next) => {
          userToggledChecksRef.current = true;
          setChecksOpen(next);
        }}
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
        onOpenDiffSheet={onOpenDiffSheet}
        onHoverLinkSheet={onHoverLinkSheet}
      />
    </div>
  );
}
