import * as React from "react";
import { SelectionToolbar } from "@/components/dice/selection-toolbar";
import { C4DriftReportForm } from "@/features/desk/c4-drift-report-form";
import {
  C4ContractsSection,
  computeC4NodeRelations,
} from "@/features/desk/c4-node-contracts";
import {
  C4ConflictsSection,
  C4GovernanceSection,
  C4MissingContractsSection,
  C4NodeHeader,
  C4NodeIntro,
  C4TracesSection,
  C4WorkSection,
} from "@/features/desk/c4-node-sections";
import type { GraphNode, RealityGraph } from "@/lib/reality-graph";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import { usePreserveSheetScroll } from "@/lib/use-sheet-scroll";

export { InteractiveC4Map } from "@/features/desk/c4-map-view";

export interface C4NodeSheetProps {
  nodeId: string;
  graph: RealityGraph;
  onOpenC4Node: (id: string) => void;
  onOpenDoc: (docQuery: string) => void;
  onOpenTask: (code: string) => void;
  onOpenDiff: (code: string) => void;
  onOpenSpec?: (code: string) => void;
  onReportDrift?: (statement: string, reason: string) => void | Promise<void>;
  onUseInPlan?: (quote: string, dest: "plan" | "openspec" | "adr") => void | Promise<void>;
  onDisputeQuote?: (quote: string, reason: string) => void | Promise<void>;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}

function useC4DriftForm(
  nodeId: string,
  onReportDrift?: (statement: string, reason: string) => void | Promise<void>,
) {
  const [driftOpen, setDriftOpen] = React.useState(false);
  const [driftStatement, setDriftStatement] = React.useState("");
  const [driftReason, setDriftReason] = React.useState("");
  const [submittingDrift, setSubmittingDrift] = React.useState(false);

  const handleDriftSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const stmt = driftStatement.trim();
    if (!stmt || submittingDrift) return;
    const reason = driftReason.trim() || `Дрейф архитектуры компонента C4 · ${nodeId}`;
    setSubmittingDrift(true);
    try {
      await onReportDrift?.(stmt, reason);
      setDriftStatement("");
      setDriftReason("");
      setDriftOpen(false);
    } finally {
      setSubmittingDrift(false);
    }
  };

  return {
    driftOpen,
    setDriftOpen,
    driftStatement,
    setDriftStatement,
    driftReason,
    setDriftReason,
    submittingDrift,
    handleDriftSubmit,
  };
}

/**
 * First-Class C4 Component Sheet (ADR-0015):
 * Lets an Architect or Developer inspect a single C4 component (incoming/outgoing contracts,
 * governing ADRs & OpenSpec capabilities, active tasks/diffs + collapsed archive, code traces).
 */
export const C4NodeSheet = React.memo(function C4NodeSheet({
  nodeId,
  graph,
  onOpenC4Node,
  onOpenDoc,
  onOpenTask,
  onOpenDiff,
  onOpenSpec,
  onReportDrift,
  onUseInPlan,
  onDisputeQuote,
  onFoldSheet,
  onCloseSheet,
}: C4NodeSheetProps) {
  const [showArchive, setShowArchive] = React.useState(false);
  const contentRef = React.useRef<HTMLDivElement>(null);
  const scrollElRef = React.useRef<HTMLDivElement | null>(null);
  const scrollRef = useScrollFadeCallback<HTMLDivElement>("y", { fadeSize: 26 }, scrollElRef);
  usePreserveSheetScroll(`c4:${nodeId}`, scrollElRef);
  const c4 = graph.nodesById.get(`c4:${nodeId}`)?.meta?.c4Node;
  const drift = useC4DriftForm(nodeId, onReportDrift);

  const relations = React.useMemo(
    () => computeC4NodeRelations(graph, nodeId),
    [graph, nodeId],
  );

  const openGraphNode = (n: GraphNode) => {
    const t = n.sheetTarget;
    if (!t) return;
    if (t.kind === "c4") onOpenC4Node(t.nodeId);
    else if (t.kind === "doc") onOpenDoc(t.docQuery);
    else if (t.kind === "diff") onOpenDiff(t.code);
    else if (t.kind === "spec") (onOpenSpec ?? onOpenTask)(t.code);
    else if (t.kind === "entity") onOpenTask(t.code);
  };

  return (
    <div className="flex h-full min-h-0 flex-col overflow-hidden">
      <C4NodeHeader
        nodeId={nodeId}
        c4={c4}
        driftOpen={drift.driftOpen}
        canReportDrift={Boolean(onReportDrift)}
        onToggleDrift={() => drift.setDriftOpen((v) => !v)}
        onFoldSheet={onFoldSheet}
        onCloseSheet={onCloseSheet}
      />

      <div
        ref={scrollRef}
        className="@container min-h-0 flex-1 overflow-y-auto px-6 py-5"
      >
        {!c4 ? (
          <div className="rounded-2xl border border-dashed border-border p-6 text-center space-y-2">
            <div className="text-[13.5px] font-semibold text-foreground">
              Компонент C4 «{nodeId}» не найден в манифесте
            </div>
            <p className="text-[12px] text-muted-foreground">
              Проверьте <span className="font-mono">openspec/architecture.yaml</span> или откройте общую карту C4.
            </p>
          </div>
        ) : (
          <div ref={contentRef} className="space-y-4">
            {drift.driftOpen && onReportDrift && (
              <C4DriftReportForm
                nodeId={nodeId}
                driftStatement={drift.driftStatement}
                driftReason={drift.driftReason}
                submittingDrift={drift.submittingDrift}
                onStatementChange={drift.setDriftStatement}
                onReasonChange={drift.setDriftReason}
                onClose={() => drift.setDriftOpen(false)}
                onSubmit={drift.handleDriftSubmit}
              />
            )}
            <C4NodeIntro c4={c4} />
            <C4ConflictsSection conflicts={relations.conflicts} onOpenNode={openGraphNode} />
            <C4MissingContractsSection
              missingContracts={relations.missingContracts}
              onOpenNode={openGraphNode}
            />
            <C4ContractsSection
              contracts={relations.contracts}
              declaredInCount={relations.declaredInCount}
              declaredOutCount={relations.declaredOutCount}
              onOpenNode={openGraphNode}
            />
            <C4GovernanceSection
              specs={relations.specs}
              adrs={relations.adrs}
              onOpenNode={openGraphNode}
            />
            <C4WorkSection
              activeTasks={relations.activeTasks}
              archivedTasks={relations.archivedTasks}
              showArchive={showArchive}
              onToggleArchive={() => setShowArchive((v) => !v)}
              onOpenNode={openGraphNode}
            />
            <C4TracesSection traces={c4.traces} />
          </div>
        )}
        <SelectionToolbar
          containerRef={contentRef}
          sourceLabel={`C4 · ${nodeId}`}
          onUseInPlan={onUseInPlan}
          onDisputeQuote={
            onDisputeQuote ??
            (onReportDrift ? (quote, reason) => onReportDrift(quote, reason) : undefined)
          }
        />
      </div>
    </div>
  );
});
