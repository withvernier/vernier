import { keepPreviousData } from "@tanstack/react-query";
import * as React from "react";
import {
  useCheckPreparedCommit,
  useGetGitDiff,
  useGetPlanDiff,
  useGetState,
} from "@/api/generated/desk";
import type { KnowledgeDoc, MockDiffFile, ScenarioCheck } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import { classifyAndSortDiffFiles } from "@/lib/vernier-insights";
import {
  buildDiffCommentsByFile,
  collectEntityDiffTargets,
  matchFocusTarget,
  resolveEntityGitDiffTarget,
  resolvePendingPlanCheckParams,
  type DiffFocusTarget,
  type EntityDiffTarget,
  type EntityGitDiffTarget,
  type PendingPlanCheckParams,
  type UnifiedRemark,
} from "./stream-diff-comments";
import {
  buildRawDiffFiles,
  computeEffectivePlanCheck,
  resolveActiveDiffPart,
  resolveActivePartNumber,
} from "./stream-diff-data";
import {
  StreamDiffFileList,
  useDiffFileKeyNav,
  useDiffFileListState,
  useDiffFocusScroll,
  useViewedCheckboxLabels,
} from "./stream-diff-file-list";
import { DiffOpenSpecTab, DiffScenariosTab } from "./stream-diff-file-ribbon";
import { StreamDiffToolbar, type DiffSubTab } from "./stream-diff-toolbar";

export {
  buildDiffCommentsByFile,
  collectEntityDiffTargets,
  matchFocusTarget,
  resolveEntityGitDiffTarget,
  resolvePendingPlanCheckParams,
  type DiffFocusTarget,
  type EntityDiffTarget,
  type EntityGitDiffTarget,
  type PendingPlanCheckParams,
  type UnifiedRemark,
};

interface DemoDiffFixtures {
  diffs: MockDiffFile[];
  diffsByCode: Record<string, MockDiffFile[]>;
  scenarios: ScenarioCheck[];
}

function useDemoDiffFixtures(isLive: boolean): DemoDiffFixtures | null {
  const [fixtures, setFixtures] = React.useState<DemoDiffFixtures | null>(null);
  React.useEffect(() => {
    if (isLive || fixtures) return;
    let cancelled = false;
    void import("@/data/mock-desk").then((mod) => {
      if (cancelled) return;
      setFixtures({
        diffs: mod.MOCK_DIFFS,
        diffsByCode: mod.MOCK_DIFFS_BY_CODE,
        scenarios: mod.MOCK_SCENARIO_CHECKS,
      });
    });
    return () => {
      cancelled = true;
    };
  }, [isLive, fixtures]);
  return fixtures;
}

function buildDiffScenarios(
  entity: StreamEntity,
  isLive: boolean,
  demoDiffFixtures: DemoDiffFixtures | null,
) {
  const ev = entity.reviewItem?.evidence ?? entity.liveRef?.evidence ?? [];
  if (ev.length > 0) {
    return ev.map((s) => ({
      name: s.scenario,
      requirement: s.requirement,
      passed: s.status === "passed",
      testRef: s.test,
    }));
  }
  if (!isLive && demoDiffFixtures) {
    return demoDiffFixtures.scenarios.map((s) => ({
      name: s.scenario,
      requirement: s.req,
      passed: s.status === "passed",
      testRef: `${s.test} · ${s.duration}`,
    }));
  }
  return [];
}

export function useEntityDiffQueries(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  selectedTargetId: string | null,
  activePartNumber: number,
  isLive: boolean,
) {
  const scopeKey = `${entity.code}:${selectedTargetId ?? ""}`;
  const prevScopeRef = React.useRef(scopeKey);
  const queryPlaceholder = prevScopeRef.current === scopeKey ? keepPreviousData : undefined;
  React.useEffect(() => {
    prevScopeRef.current = scopeKey;
  }, [scopeKey]);

  const requestId =
    activeTarget?.requestId ??
    entity.reviewItem?.requestId ??
    entity.liveRef?.requestId ??
    entity.history[0]?.id ??
    0;

  const gitDiffQuery = useGetGitDiff(
    { repo: activeTarget?.repo, base: activeTarget?.base, head: activeTarget?.head ?? "" },
    {
      query: {
        enabled: isLive && Boolean(activeTarget?.head),
        retry: false,
        staleTime: 60_000,
        placeholderData: queryPlaceholder,
      },
    },
  );
  const planDiffQuery = useGetPlanDiff(String(requestId), {
    query: {
      enabled: isLive && requestId > 0 && !activeTarget?.head,
      retry: false,
      staleTime: 60_000,
      placeholderData: queryPlaceholder,
    },
  });
  const stateQuery = useGetState(undefined, { query: { enabled: false } });
  const pendingPlanCheck = React.useMemo(
    () => resolvePendingPlanCheckParams(entity, stateQuery.data),
    [entity, stateQuery.data],
  );
  const planCheckQuery = useCheckPreparedCommit(
    pendingPlanCheck?.planRequestId ?? 0,
    {
      plan: pendingPlanCheck?.planRev ?? 1,
      part: activePartNumber,
      base: activeTarget?.base ?? "",
      sha: activeTarget?.head ?? "",
      ref: pendingPlanCheck?.artifactRef ?? "",
    },
    {
      query: {
        enabled:
          isLive && Boolean(pendingPlanCheck) && Boolean(activeTarget?.head && activeTarget?.base),
        retry: false,
        staleTime: 60_000,
        placeholderData: queryPlaceholder,
      },
    },
  );

  return { gitDiffQuery, planDiffQuery, planCheckQuery };
}

function useDiffPaneData(
  entity: StreamEntity,
  activeTarget: EntityDiffTarget | null,
  selectedTargetId: string | null,
  isLive: boolean,
  docs?: KnowledgeDoc[],
) {
  const activePart = React.useMemo(
    () => resolveActiveDiffPart(entity, activeTarget),
    [entity, activeTarget],
  );
  const activePartNumber = React.useMemo(() => resolveActivePartNumber(activePart), [activePart]);

  const { gitDiffQuery, planDiffQuery, planCheckQuery } = useEntityDiffQueries(
    entity,
    activeTarget,
    selectedTargetId,
    activePartNumber,
    isLive,
  );

  const demoDiffFixtures = useDemoDiffFixtures(isLive);
  const rawDiffFiles = React.useMemo(
    () =>
      buildRawDiffFiles({
        gitDiff: gitDiffQuery.data,
        planDiff: planDiffQuery.data,
        openspecFiles: entity.openspecFiles,
        entityCode: entity.code,
        isLive,
        demoDiffFixtures,
      }),
    [gitDiffQuery.data, planDiffQuery.data, entity.openspecFiles, entity.code, isLive, demoDiffFixtures],
  );
  const effectivePlanCheck = React.useMemo(
    () =>
      computeEffectivePlanCheck({
        serverPlanCheck: planCheckQuery.data,
        activeTarget,
        activePartPaths: activePart?.paths,
        entityPaths: entity.paths,
        rawDiffFiles,
      }),
    [planCheckQuery.data, activeTarget, activePart?.paths, entity.paths, rawDiffFiles],
  );
  const annotatedFiles = React.useMemo(
    () => classifyAndSortDiffFiles(rawDiffFiles, effectivePlanCheck, docs ?? []),
    [rawDiffFiles, effectivePlanCheck, docs],
  );
  const diffFiles = React.useMemo(() => annotatedFiles.map((a) => a.file), [annotatedFiles]);

  const scenarios = React.useMemo(
    () => buildDiffScenarios(entity, isLive, demoDiffFixtures),
    [entity, isLive, demoDiffFixtures],
  );

  return {
    activePart,
    annotatedFiles,
    diffFiles,
    effectivePlanCheck,
    planOutsideCount:
      (effectivePlanCheck?.outside?.length ?? 0) + (effectivePlanCheck?.mismatches?.length ?? 0),
    scenarios,
    isGitDiffLoading: gitDiffQuery.isLoading,
    isPlanDiffFetching: planDiffQuery.isFetching,
  };
}

export interface StreamDiffPaneProps {
  entity: StreamEntity;
  docs?: KnowledgeDoc[];
  isLive: boolean;
  remarks: UnifiedRemark[];
  focusTarget?: DiffFocusTarget;
  selectedTargetId?: string | null;
  onSelectTarget?: (targetId: string) => void;
  onAddCodeRemark: (filePath: string, lineKey: string, lineNum: number, note: string, commitSha?: string) => void;
  onDeleteRemark: (id: string) => void;
  onOpenC4Node?: (nodeId: string) => void;
}

function useDiffPaneTargetSelection(
  entity: StreamEntity,
  focusTarget: DiffFocusTarget | undefined,
  controlledTargetId: string | null | undefined,
  onSelectTarget: ((targetId: string) => void) | undefined,
  setSubTab: (tab: DiffSubTab) => void,
) {
  const diffTargets = React.useMemo(() => collectEntityDiffTargets(entity), [entity]);
  const isControlledTarget = controlledTargetId !== undefined;
  const [uncontrolledTargetId, setUncontrolledTargetId] = React.useState<string | null>(
    () => matchFocusTarget(diffTargets, focusTarget)?.id ?? diffTargets[0]?.id ?? null,
  );
  const prevEntityCodeRef = React.useRef(entity.code);
  React.useEffect(() => {
    if (isControlledTarget || prevEntityCodeRef.current === entity.code) return;
    prevEntityCodeRef.current = entity.code;
    setUncontrolledTargetId(
      matchFocusTarget(diffTargets, focusTarget)?.id ?? diffTargets[0]?.id ?? null,
    );
  }, [entity.code, diffTargets, focusTarget, isControlledTarget]);

  const selectedTargetId = isControlledTarget ? (controlledTargetId ?? null) : uncontrolledTargetId;
  const {
    seq: focusSeq,
    requestId: focusRequestId,
    commitSha: focusCommitSha,
    partKey: focusPartKey,
  } = focusTarget ?? {};
  React.useEffect(() => {
    if (focusSeq === undefined && focusRequestId === undefined && !focusCommitSha && !focusPartKey) {
      return;
    }
    const matched = matchFocusTarget(diffTargets, {
      seq: focusSeq,
      requestId: focusRequestId,
      commitSha: focusCommitSha,
      partKey: focusPartKey,
    });
    if (matched) {
      if (!isControlledTarget) setUncontrolledTargetId(matched.id);
      setSubTab("files");
    }
  }, [focusSeq, focusRequestId, focusCommitSha, focusPartKey, diffTargets, isControlledTarget, setSubTab]);

  const activeTarget = React.useMemo(
    () =>
      (selectedTargetId ? diffTargets.find((t) => t.id === selectedTargetId) : undefined) ??
      diffTargets[0] ??
      null,
    [diffTargets, selectedTargetId],
  );

  const selectTarget = React.useCallback(
    (targetId: string) => {
      if (!isControlledTarget) setUncontrolledTargetId(targetId);
      onSelectTarget?.(targetId);
    },
    [isControlledTarget, onSelectTarget],
  );

  return { diffTargets, selectedTargetId, activeTarget, selectTarget };
}

/**
 * Single-column stacked diff view for Sliding Panes with target switcher,
 * Risk-Spotlight file ordering, Unified/Split mode, and inline comments.
 */
export function StreamDiffPane(props: StreamDiffPaneProps) {
  const { entity, docs, isLive, remarks, focusTarget } = props;
  const [subTab, setSubTab] = React.useState<DiffSubTab>("files");
  const [viewMode, setViewMode] = React.useState<"unified" | "split">("unified");
  const [wrapLines, setWrapLines] = React.useState(true);
  const paneRef = React.useRef<HTMLDivElement | null>(null);

  const { diffTargets, selectedTargetId, activeTarget, selectTarget } = useDiffPaneTargetSelection(
    entity,
    focusTarget,
    props.selectedTargetId,
    props.onSelectTarget,
    setSubTab,
  );

  const data = useDiffPaneData(entity, activeTarget, selectedTargetId, isLive, docs);
  const codeCommentsByFile = React.useMemo(
    () => buildDiffCommentsByFile(remarks, entity, activeTarget, data.diffFiles),
    [remarks, entity, activeTarget, data.diffFiles],
  );
  const fileList = useDiffFileListState(
    entity.code,
    activeTarget?.id,
    data.annotatedFiles,
    data.diffFiles,
  );

  useDiffFileKeyNav(
    paneRef,
    subTab,
    data.diffFiles,
    fileList.viewedFiles,
    fileList.activeFileIndexRef,
    fileList.scrollToFile,
  );
  useDiffFocusScroll(focusTarget, data.diffFiles, fileList.fileCardRefs, setSubTab, fileList.scrollToFile);
  useViewedCheckboxLabels(fileList.fileCardRefs, data.annotatedFiles, fileList.viewedFiles, subTab);

  return (
    <div
      ref={paneRef}
      tabIndex={-1}
      data-diff-pane="true"
      className="flex min-h-0 flex-1 flex-col overflow-hidden outline-none"
    >
      <StreamDiffToolbar
        subTab={subTab}
        onSubTabChange={setSubTab}
        hasMultipleSubTabs={data.scenarios.length > 0 || entity.openspecFiles.length > 0}
        diffFilesCount={data.diffFiles.length}
        scenariosPassedCount={data.scenarios.filter((s) => s.passed).length}
        scenariosTotalCount={data.scenarios.length}
        openspecFilesCount={entity.openspecFiles.length}
        diffTargets={diffTargets}
        activeTarget={activeTarget}
        onSelectTarget={(targetId) => {
          selectTarget(targetId);
          fileList.setCollapsedFiles(new Set());
        }}
        totalAdd={fileList.totalAdd}
        totalDel={fileList.totalDel}
        planCheckChanged={data.effectivePlanCheck?.changed}
        planCheckOutside={data.effectivePlanCheck?.outside}
        planOutsideCount={data.planOutsideCount}
        hasPlanCheck={Boolean(data.effectivePlanCheck)}
        allCollapsed={fileList.allCollapsed}
        viewMode={viewMode}
        wrapLines={wrapLines}
        onToggleCollapseAll={fileList.toggleCollapseAll}
        onViewModeChange={setViewMode}
        onToggleWrap={() => setWrapLines((v) => !v)}
      />

      {subTab === "files" && (
        <StreamDiffFileList
          scrollKey={`diff:${entity.code}`}
          activePart={data.activePart}
          annotatedFiles={data.annotatedFiles}
          viewedFiles={fileList.viewedFiles}
          viewedCount={fileList.viewedCount}
          collapsedFiles={fileList.collapsedFiles}
          showAllFileChips={fileList.showAllFileChips}
          codeCommentsByFile={codeCommentsByFile}
          fileCardRefs={fileList.fileCardRefs}
          viewMode={viewMode}
          wrapLines={wrapLines}
          isGitDiffLoading={data.isGitDiffLoading}
          isPlanDiffFetching={data.isPlanDiffFetching}
          entityPaths={entity.paths}
          activeTargetHead={activeTarget?.head}
          onToggleShowAll={() => fileList.setShowAllFileChips((v) => !v)}
          onScrollToFile={fileList.scrollToFile}
          onToggleViewed={fileList.toggleViewed}
          onToggleCollapsed={fileList.toggleCollapsed}
          onAddCodeRemark={props.onAddCodeRemark}
          onDeleteRemark={props.onDeleteRemark}
          onOpenC4Node={props.onOpenC4Node}
        />
      )}

      {subTab === "scenarios" && <DiffScenariosTab scenarios={data.scenarios} />}
      {subTab === "openspec" && <DiffOpenSpecTab openspecFiles={entity.openspecFiles} />}
    </div>
  );
}
