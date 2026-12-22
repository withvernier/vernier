import * as React from "react";
import type { ClaimView } from "@/api/generated/model";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { postOobCheckDrift } from "@/api/generated/desk";
import type { DeskInboxItem } from "@/api/use-desk-data";
import { needsQuarantine } from "@/features/task-timeline/timeline";
import {
  type DiffFocusTarget,
  type UnifiedRemark,
} from "@/features/stream/stream-diff-pane";
import { type RealityGraph } from "@/lib/reality-graph";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import { LEVEL_COLOR } from "@/lib/color-coding";
import type { DeskNavigator } from "@/lib/nav-graph";
import { readScopedStorageItem, writeScopedStorageItem } from "@/lib/scoped-storage";
import {
  computeEntityProgress,
  entityStateMeta,
  type StreamEntity,
} from "@/lib/stream-items";
import type { LetterDiscrepancy } from "@/lib/thread-tree";
import {
  type OobDriftCheckResult,
  type ExtendedStreamEntity,
  claimStateMeta,
} from "./sheet-labels";

export interface EntitySheetProps {
  entity: StreamEntity;
  allEntities: StreamEntity[];
  docs?: KnowledgeDoc[];
  graph?: RealityGraph;
  claims?: ClaimView[];
  isMutating?: boolean;
  remarks: UnifiedRemark[];
  previousRemarks?: UnifiedRemark[];
  replyTargetId: number | null;
  diffOpen: boolean;
  specOpen: boolean;
  nav: DeskNavigator;
  canClose: boolean;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenSpecSheet: () => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
  onOpenRelatedTask: (code: string) => void;
  onSelectReplyTarget: (id: number | null) => void;
  onQuoteToReply: (quote: string, letterId?: number) => void;
  onAddTextRemark: (quote: string, note: string) => void;
  onUpdateRemark: (id: string, note: string) => void;
  onDeleteRemark: (id: string) => void;
  onPromoteRemarkToSpec?: (remark: UnifiedRemark) => void | Promise<void>;
  onOpenDiscrepancy?: (d: LetterDiscrepancy) => void;
  onVerifyQuote?: (quote: string, originMessageId?: number) => void;
  onUseInPlan?: (
    quote: string,
    dest: "plan" | "openspec" | "adr",
    originMessageId?: number,
  ) => void;
  onDisputeQuote?: (
    quote: string,
    reason: string,
    originMessageId?: number,
  ) => void;
  onAttestClaim?: (
    claimId: string,
    relation: "supports" | "contradicts" | "dismiss",
  ) => void | Promise<void>;
  onQuarantineAction?: (
    action: "link" | "take" | "dismiss",
    targetTaskId?: string,
  ) => void | Promise<void>;
  onLinkToTask?: (letterId: number, taskCode: string) => void | Promise<void>;
  onOpenC4Node?: (nodeId: string) => void;
  onOpenDoc?: (docQuery: string) => void;
  onAnswerQuestion: (item: DeskInboxItem, opt: string) => void;
  onDecideCritical: (
    item: DeskInboxItem,
    verdict: "approve" | "return",
  ) => void;
  onOpenReturnDialog: (prefillReason?: string) => void;
  onOpenCloseDialog: () => void;
  onHoverLinkSheet?: (sheetId: string | null) => void;
  cleanupWorktree?: boolean;
  onCleanupWorktreeChange?: (checked: boolean) => void;
  mergeError?: string;
  onRetryMerge?: () => void;
  onDismissMergeError?: () => void;
  onOpenPeerDiff?: (peerCode: string, filePath: string) => void;
  onRefresh?: () => void;
}

function readHiddenClaimsFromStorage(): Set<string> {
  try {
    const raw = readScopedStorageItem("vrn-hidden-claims-v1");
    if (!raw) return new Set();
    const parsed = JSON.parse(raw) as unknown;
    return Array.isArray(parsed)
      ? new Set(parsed.filter((x): x is string => typeof x === "string"))
      : new Set();
  } catch {
    return new Set();
  }
}

function useClaimVisibility() {
  const [attestingClaimId, setAttestingClaimId] = React.useState<string | null>(
    null,
  );
  const [hiddenClaimIds, setHiddenClaimIds] = React.useState<Set<string>>(
    readHiddenClaimsFromStorage,
  );
  const persistHiddenClaims = React.useCallback((next: Set<string>) => {
    writeScopedStorageItem(
      "vrn-hidden-claims-v1",
      JSON.stringify(Array.from(next)),
    );
  }, []);

  return {
    attestingClaimId,
    setAttestingClaimId,
    hiddenClaimIds,
    setHiddenClaimIds,
    persistHiddenClaims,
  };
}

function useLinkTargets(entity: StreamEntity, allEntities: StreamEntity[]) {
  const extEntity = entity as ExtendedStreamEntity;
  const supersededTarget = React.useMemo(() => {
    const raw = (extEntity.supersededBy || "").trim();
    if (!raw) return null;
    const matched = allEntities.find(
      (e) =>
        e.code.toUpperCase() === raw.toUpperCase() ||
        e.taskItem?.id === raw ||
        e.id === raw,
    );
    return {
      code: matched?.code ?? raw,
      title: matched?.title,
    };
  }, [extEntity.supersededBy, allEntities]);

  const isQuarantined = needsQuarantine(entity);

  const suggestedTaskTarget = React.useMemo(() => {
    const raw = (extEntity.suggestedTaskId || "").trim();
    if (!raw) return null;
    const matched = allEntities.find(
      (e) =>
        e.code.toUpperCase() === raw.toUpperCase() ||
        e.taskItem?.id === raw ||
        e.id === raw,
    );
    return {
      id: raw,
      label: matched?.code ?? raw,
      title: matched?.title,
    };
  }, [extEntity.suggestedTaskId, allEntities]);

  const activeOpenTasks = React.useMemo(() => {
    return allEntities
      .filter(
        (e) =>
          !e.closedStatus &&
          e.kind !== "group" &&
          e.origin === "internal" &&
          /^VRN-\d+$/i.test(e.code) &&
          e.state !== "evidence_complete" &&
          e.state !== "done",
      )
      .sort((a, b) => b.number - a.number);
  }, [allEntities]);

  return {
    supersededTarget,
    isQuarantined,
    suggestedTaskTarget,
    activeOpenTasks,
  };
}

function useEntityIntake({
  entity,
  allEntities,
  onQuarantineAction,
  onLinkToTask,
  onRefresh,
}: Pick<
  EntitySheetProps,
  "entity" | "allEntities" | "onQuarantineAction" | "onLinkToTask" | "onRefresh"
>) {
  const [quarantinePending, setQuarantinePending] = React.useState<
    string | null
  >(null);
  const [selectedLinkTask, setSelectedLinkTask] = React.useState<string>("");
  const [oobFilesExpanded, setOobFilesExpanded] = React.useState(false);
  const [driftChecking, setDriftChecking] = React.useState(false);
  const [driftResult, setDriftResult] =
    React.useState<OobDriftCheckResult | null>(null);
  const [driftError, setDriftError] = React.useState<string | null>(null);
  const {
    supersededTarget,
    isQuarantined,
    suggestedTaskTarget,
    activeOpenTasks,
  } = useLinkTargets(entity, allEntities);

  React.useEffect(() => {
    setOobFilesExpanded(false);
    setDriftResult(null);
    setDriftError(null);
    setDriftChecking(false);
  }, [entity.code]);

  React.useEffect(() => {
    setSelectedLinkTask(suggestedTaskTarget?.label ?? "");
  }, [entity.code, suggestedTaskTarget?.label]);

  const primaryLetterId =
    entity.liveRef?.letterId ??
    entity.oobCommit?.letterId ??
    entity.letters[0]?.id ??
    0;

  const handleLinkSelectedTask = async () => {
    const targetCode = selectedLinkTask.trim();
    if (!targetCode || quarantinePending) return;
    setQuarantinePending("link");
    try {
      if (onLinkToTask && primaryLetterId > 0) {
        await onLinkToTask(primaryLetterId, targetCode);
      } else if (onQuarantineAction) {
        await onQuarantineAction("link", targetCode);
      }
    } finally {
      setQuarantinePending(null);
    }
  };

  const handleCheckOobDrift = async () => {
    const oob = entity.oobCommit;
    if (!oob || driftChecking) return;
    setDriftChecking(true);
    setDriftError(null);
    try {
      const res = await postOobCheckDrift(String(oob.id));
      setDriftResult({
        id: res.id,
        commit_sha: res.commit_sha,
        reflexion_ok: res.reflexion_ok,
        divergences: res.divergences ?? undefined,
        absences: res.absences ?? undefined,
        affected_c4: res.affected_c4 ?? undefined,
        affected_specs: res.affected_specs ?? undefined,
        affected_adrs: res.affected_adrs ?? undefined,
        stale_claims: res.stale_claims ?? undefined,
        active_task_overlaps: res.active_task_overlaps ?? undefined,
      });
      onRefresh?.();
    } catch (err) {
      setDriftError(
        err instanceof Error
          ? err.message
          : "Не удалось выполнить проверку дрифта",
      );
    } finally {
      setDriftChecking(false);
    }
  };

  return {
    quarantinePending,
    setQuarantinePending,
    selectedLinkTask,
    setSelectedLinkTask,
    supersededTarget,
    isQuarantined,
    suggestedTaskTarget,
    activeOpenTasks,
    handleLinkSelectedTask,
    oobFilesExpanded,
    setOobFilesExpanded,
    driftChecking,
    driftResult,
    driftError,
    handleCheckOobDrift,
  };
}

function useEntityClaims(
  {
    entity,
    claims,
    graph,
    onAttestClaim,
  }: Pick<EntitySheetProps, "entity" | "claims" | "graph" | "onAttestClaim">,
  {
    attestingClaimId,
    setAttestingClaimId,
    hiddenClaimIds,
    setHiddenClaimIds,
    persistHiddenClaims,
  }: ReturnType<typeof useClaimVisibility>,
) {
  const taskClaims = React.useMemo(() => {
    const map = new Map<string, ClaimView>();
    if (claims && claims.length > 0) {
      for (const cl of claims) {
        map.set(cl.id, cl);
      }
    }
    if (graph) {
      const taskNodeId = `task:${entity.code.toUpperCase()}`;
      const edges = graph.adjByNodeId.get(taskNodeId) ?? [];
      for (const e of edges) {
        const otherId = e.from === taskNodeId ? e.to : e.from;
        const other = graph.nodesById.get(otherId);
        if (other?.kind === "claim" && other.meta?.claim) {
          map.set(other.meta.claim.id, other.meta.claim);
        }
      }
    }
    return Array.from(map.values()).sort(
      (a, b) =>
        claimStateMeta(a.claim_state).rank - claimStateMeta(b.claim_state).rank,
    );
  }, [claims, graph, entity.code]);

  const handleClaimAttest = async (
    claimId: string,
    relation: "supports" | "contradicts" | "dismiss",
  ) => {
    if (attestingClaimId) return;
    if (relation === "dismiss") {
      setAttestingClaimId(claimId);
      try {
        if (onAttestClaim) {
          await onAttestClaim(claimId, "dismiss");
        }
        setHiddenClaimIds((prev) => {
          const next = new Set(prev);
          next.add(claimId);
          persistHiddenClaims(next);
          return next;
        });
      } finally {
        setAttestingClaimId(null);
      }
      return;
    }
    if (!onAttestClaim) return;
    setAttestingClaimId(claimId);
    try {
      await onAttestClaim(claimId, relation);
    } finally {
      setAttestingClaimId(null);
    }
  };

  const restoreHiddenClaims = React.useCallback(() => {
    const taskIds = new Set(taskClaims.map((c) => c.id));
    setHiddenClaimIds((prev) => {
      const next = new Set<string>();
      for (const id of prev) {
        if (!taskIds.has(id)) next.add(id);
      }
      persistHiddenClaims(next);
      return next;
    });
  }, [taskClaims, persistHiddenClaims, setHiddenClaimIds]);

  const visibleClaims = React.useMemo(
    () => taskClaims.filter((cl) => !hiddenClaimIds.has(cl.id)),
    [taskClaims, hiddenClaimIds],
  );
  const hiddenClaimsCount = taskClaims.length - visibleClaims.length;

  return {
    attestingClaimId,
    taskClaims,
    handleClaimAttest,
    restoreHiddenClaims,
    visibleClaims,
    hiddenClaimsCount,
  };
}

function useConversationActions({
  entity,
  allEntities,
  onVerifyQuote,
  onUseInPlan,
  onDisputeQuote,
}: Pick<
  EntitySheetProps,
  "entity" | "allEntities" | "onVerifyQuote" | "onUseInPlan" | "onDisputeQuote"
>) {
  const handleVerifyMessage = React.useCallback(
    (msg: { id: number; body: string; title: string }) => {
      if (!onVerifyQuote) return;
      const text = (msg.body.trim() || msg.title.trim()).slice(0, 320);
      if (text) onVerifyQuote(text, msg.id);
    },
    [onVerifyQuote],
  );

  const handleUseMessageInPlan = React.useCallback(
    (msg: { id: number; body: string; title: string }) => {
      if (!onUseInPlan) return;
      const text = (msg.body.trim() || msg.title.trim()).slice(0, 320);
      if (text) onUseInPlan(text, "plan", msg.id);
    },
    [onUseInPlan],
  );

  const handleDisputeMessage = React.useCallback(
    (msg: { id: number; body: string; title: string }) => {
      if (!onDisputeQuote) return;
      const text = (msg.body.trim() || msg.title.trim()).slice(0, 320);
      if (text) onDisputeQuote(text, `Оспорено сообщение #${msg.id}`, msg.id);
    },
    [onDisputeQuote],
  );

  const parentEntity = React.useMemo(
    () =>
      entity.parentTaskId
        ? allEntities.find((e) => e.taskItem?.id === entity.parentTaskId)
        : undefined,
    [entity.parentTaskId, allEntities],
  );

  const childEntities = React.useMemo(
    () =>
      entity.taskItem
        ? allEntities.filter((e) => e.parentTaskId === entity.taskItem!.id)
        : [],
    [entity.taskItem, allEntities],
  );

  return {
    handleVerifyMessage,
    handleUseMessageInPlan,
    handleDisputeMessage,
    parentEntity,
    childEntities,
  };
}

export function useEntitySheet(props: EntitySheetProps) {
  const {
    entity,
    allEntities,
    nav,
    onOpenDoc,
    onOpenC4Node,
    onQuarantineAction,
  } = props;
  const readerRef = React.useRef<HTMLDivElement>(null);
  const bodyScrollElRef = React.useRef<HTMLDivElement | null>(null);
  const bodyScrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 26 }, bodyScrollElRef);
  usePreserveSheetScroll(`entity:${entity.code}`, bodyScrollElRef);
  const claimVisibility = useClaimVisibility();
  const intake = useEntityIntake(props);
  const extEntity = entity as ExtendedStreamEntity;
  const lc = LEVEL_COLOR[entity.level];
  const meta = entityStateMeta(entity);
  const progress = computeEntityProgress(entity, allEntities);
  const hasSpecOrPlan =
    entity.openspecFiles.length > 0 || entity.parts.length > 0;

  const openDocLink = (docQuery: string) => {
    if (onOpenDoc) onOpenDoc(docQuery);
    else nav.openKnowledge({ docQuery });
  };

  const openC4Link = (nodeId: string) => {
    if (onOpenC4Node) onOpenC4Node(nodeId);
    else nav.openKnowledge({ docQuery: nodeId });
  };

  const auditFindings = React.useMemo(
    () =>
      Array.isArray(extEntity.auditFindings)
        ? extEntity.auditFindings.filter(
            (f): f is string => typeof f === "string" && f.trim().length > 0,
          )
        : [],
    [extEntity.auditFindings],
  );

  const claims = useEntityClaims(props, claimVisibility);
  const { quarantinePending, setQuarantinePending } = intake;
  const handleQuarantineClick = async (
    action: "link" | "take" | "dismiss",
    targetTaskId?: string,
  ) => {
    if (!onQuarantineAction || quarantinePending) return;
    setQuarantinePending(action);
    try {
      await onQuarantineAction(action, targetTaskId);
    } finally {
      setQuarantinePending(null);
    }
  };

  const conversation = useConversationActions(props);
  const {
    selectedLinkTask,
    setSelectedLinkTask,
    supersededTarget,
    isQuarantined,
    suggestedTaskTarget,
    activeOpenTasks,
    handleLinkSelectedTask,
    oobFilesExpanded,
    setOobFilesExpanded,
    driftChecking,
    driftResult,
    driftError,
    handleCheckOobDrift,
  } = intake;
  return {
    lc,
    meta,
    hasSpecOrPlan,
    quarantinePending,
    selectedLinkTask,
    setSelectedLinkTask,
    supersededTarget,
    isQuarantined,
    suggestedTaskTarget,
    activeOpenTasks,
    handleLinkSelectedTask,
    auditFindings,
    handleQuarantineClick,
    oobFilesExpanded,
    setOobFilesExpanded,
    driftChecking,
    driftResult,
    driftError,
    handleCheckOobDrift,
    openDocLink,
    openC4Link,
    progress,
    ...claims,
    ...conversation,
    readerRef,
    bodyScrollRef,
  };
}

export type EntitySheetState = ReturnType<typeof useEntitySheet>;
