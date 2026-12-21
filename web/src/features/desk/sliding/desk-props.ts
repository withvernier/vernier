import * as React from "react";
import type { DiffCommentInput } from "@/api/generated/model";
import { type DeskInboxItem, type DeskTaskItem } from "@/api/use-desk-data";
import type { KnowledgeDoc, RiskLevel } from "@/data/mock-desk-types";
import { type StreamScope } from "@/features/desk/stream-sheet";
import type { DecisionLevel } from "@/lib/color-coding";
import { type DeskNavigator } from "@/lib/nav-graph";
import { type GraphLens, type RealityGraph } from "@/lib/reality-graph";
import { type StreamEntity } from "@/lib/stream-items";
import { type DeskSheet } from "./desk-sheets";

export interface SlidingDeskProps {
  projectKey: string;
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  realityGraph: RealityGraph;
  graphLens?: GraphLens;
  onGraphLensChange?: (lens: GraphLens) => void;
  onOpenGraph?: () => void;
  sheets: DeskSheet[];
  focusedSheetId: string;
  focusSeq: number;
  activeTrailRoot?: string | null;
  savedTrailCounts?: Record<string, number>;
  overlayMode?: "expose" | "chat" | "knowledge" | "graph" | "search" | null;
  linkedSheetId: string | null;
  scope: StreamScope;
  query: string;
  levels: DecisionLevel[];
  risks: RiskLevel[];
  isLive: boolean;
  isInboxZero: boolean;
  isMutating?: boolean;
  isTaskMerging?: boolean;
  mergingTaskKeys?: ReadonlySet<string>;
  mergeErrorsByCode?: Record<string, string>;
  onClearMergeError?: (code: string) => void;
  nav: DeskNavigator;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onScopeChange: (s: StreamScope) => void;
  onQueryChange: (q: string) => void;
  onLevelsChange: (l: DecisionLevel[]) => void;
  onRisksChange: (r: RiskLevel[]) => void;
  onFocusSheet: (id: string) => void;
  onFocusSheetSilent?: (id: string) => void;
  onExposeChange: (open: boolean) => void;
  onHoverLinkSheet: (sheetId: string | null) => void;
  onReorderSheet: (fromIdx: number, toIdx: number) => void;
  onOpenEntitySheet: (code: string, afterSheetId?: string) => void;
  onStackEntitySheet: (code: string, afterSheetId?: string) => void;
  onStackDiffSheet: (code: string, afterSheetId?: string) => void;
  onStackSpecSheet: (code: string, afterSheetId?: string) => void;
  onStackDocSheet: (docQuery: string, afterSheetId?: string) => void;
  onStackC4Sheet: (nodeId: string, afterSheetId?: string) => void;
  onCloseSheet: (sheetId: string) => void;
  onSwitchToActive: () => void;
  onDecide: (
    items: DeskInboxItem[],
    decision: "approved" | "returned",
    reason?: string,
    options?: { cleanupWorktree?: boolean; diffComments?: DiffCommentInput[] },
  ) => void | boolean | Promise<boolean | void>;
  onDecideCritical: (item: DeskInboxItem, verdict: "approve" | "return") => void;
  onAnswerQuestion: (item: DeskInboxItem, option: string) => void;
  onReplyInbox: (item: DeskInboxItem, text: string, targetLetterId?: number) => void;
  onReplyTask: (task: DeskTaskItem, text: string, targetLetterId?: number) => void;
  onCloseTask: (item: DeskInboxItem, reason: string) => void;
  onBulkCloseTasks: (refs: string[], reason: string) => void;
  onRefresh: () => void;
  onOpenZones: (afterSheetId?: string) => void;
  onOpenNewTask?: () => void;
}
