import * as React from "react";
import { useHydratedSheetEntity } from "@/api/desk/detail";
import { SelectionToolbar } from "@/components/dice/selection-toolbar";
import { PlanMergeWarnings } from "@/features/desk/components/plan-merge-warnings";
import type { DiffFocusTarget } from "@/features/stream/stream-diff-pane";
import { useDeskNav } from "@/lib/nav-graph";
import {
  extractAffectedPlanContext,
  type RealityGraph,
} from "@/lib/reality-graph";
import { computeEntityProgress, type StreamEntity } from "@/lib/stream-items";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";
import {
  PlanAffectedScope,
  PlanCriteria,
  PlanHistory,
  PlanProposal,
  PlanSheetHeader,
} from "./plan-sheet-sections";

export type SpecSheetProps = {
  entity: StreamEntity;
  allEntities: StreamEntity[];
  graph?: RealityGraph;
  onAddTextRemark: (quote: string, note: string) => void;
  onQuoteToReply: (quote: string) => void;
  onOpenDiffSheet: (focusTarget?: DiffFocusTarget) => void;
  onOpenDoc?: (docQuery: string) => void;
  onOpenC4Node?: (nodeId: string) => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
};

export const SpecSheet = React.memo(function SpecSheet({
  entity: rawEntity,
  allEntities,
  graph,
  onAddTextRemark,
  onQuoteToReply,
  onOpenDiffSheet,
  onOpenDoc,
  onOpenC4Node,
  onFoldSheet,
  onCloseSheet,
}: SpecSheetProps) {
  const entity = useHydratedSheetEntity(rawEntity);
  const containerRef = React.useRef<HTMLDivElement>(null);
  const specScrollElRef = React.useRef<HTMLDivElement | null>(null);
  const specScrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 26 }, specScrollElRef);
  usePreserveSheetScroll(`spec:${entity.code}`, specScrollElRef);
  const deskNav = useDeskNav();
  const progress = computeEntityProgress(entity, allEntities);
  const proposalFile =
    entity.openspecFiles.find((f) => f.path.endsWith("proposal.md")) ??
    entity.openspecFiles[0];
  const affectedContext = React.useMemo(
    () => extractAffectedPlanContext(entity, graph),
    [entity, graph],
  );

  const openSpecDoc = (docQuery: string) => {
    if (onOpenDoc) onOpenDoc(docQuery);
    else deskNav?.openKnowledge({ docQuery });
  };

  const openSpecC4 = (nodeId: string) => {
    if (onOpenC4Node) onOpenC4Node(nodeId);
    else deskNav?.openKnowledge({ docQuery: nodeId });
  };

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <PlanSheetHeader
        entity={entity}
        progress={progress}
        onOpenDiffSheet={onOpenDiffSheet}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />

      <div
        ref={specScrollRef}
        className="@container min-h-0 flex-1 overflow-y-auto px-6 py-5 pb-6"
      >
        <div ref={containerRef} className="mx-auto max-w-[760px] space-y-5">
          <PlanMergeWarnings warnings={entity.taskItem?.mergeCheckWarnings} />

          <PlanCriteria entity={entity} progress={progress} />

          <PlanProposal proposalFile={proposalFile} />

          <PlanHistory entity={entity} onOpenDiffSheet={onOpenDiffSheet} />

          <PlanAffectedScope
            affectedContext={affectedContext}
            openSpecC4={openSpecC4}
            openSpecDoc={openSpecDoc}
          />
        </div>

        <SelectionToolbar
          containerRef={containerRef}
          sourceLabel={entity.code}
          onAnnotate={onAddTextRemark}
          onQuoteReply={(quote) => onQuoteToReply(`> ${quote}\n\n`)}
        />
      </div>
    </div>
  );
});
