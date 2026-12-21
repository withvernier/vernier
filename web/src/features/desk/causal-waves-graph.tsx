import * as React from "react";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import {
  buildCausalWavesGraph,
  computeEntityBlastRadius,
  type CausalWaveEdge,
} from "@/lib/vernier-insights";
import { CausalWavesCanvas } from "./causal-waves-canvas";
import { CausalWavesInspector } from "./causal-waves-inspector";

function CausalWavesLegend({
  plannedTotal,
  showPlanned,
  onShowPlannedChange,
  nodeCount,
  activeEdgeCount,
}: {
  plannedTotal: number;
  showPlanned: boolean;
  onShowPlannedChange: (checked: boolean) => void;
  nodeCount: number;
  activeEdgeCount: number;
}) {
  return (
    <div className="flex shrink-0 flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-1.5 text-[11px] text-muted-foreground">
      <div className="flex flex-wrap items-center gap-3">
        <span className="inline-flex items-center gap-1.5">
          <span className="inline-block h-[1.5px] w-4 bg-l2-bar" />
          Зависимость / разблокирует
        </span>
        <span className="inline-flex items-center gap-1.5">
          <span className="inline-block h-0 w-4 border-t-[1.5px] border-dashed border-danger-fg" />
          Активная коллизия файлов
        </span>
      </div>
      <div className="flex items-center gap-3">
        {plannedTotal > 0 && (
          <label className="inline-flex items-center gap-1.5 cursor-pointer">
            <input
              type="checkbox"
              checked={showPlanned}
              onChange={(e) => onShowPlannedChange(e.target.checked)}
            />
            <span>Плановые пересечения ({plannedTotal})</span>
          </label>
        )}
        <span className="font-mono tabular-nums">
          узлов: {nodeCount} · активных связей: {activeEdgeCount}
        </span>
      </div>
    </div>
  );
}

/**
 * 3-lane Causal Execution Waves SVG Graph embedded natively into Sliding Desk's GraphOverlay:
 * Wave 1 (Drivers / Blockers) -> Wave 2 (Dependent / Contested) | Independent Parallel Lane
 */
export function CausalWavesGraph({
  entities,
  docs,
  onOpenEntity,
  onOpenComponent,
}: {
  entities: StreamEntity[];
  docs: KnowledgeDoc[];
  onOpenEntity: (code: string) => void;
  onOpenComponent?: (nodeId: string) => void;
}) {
  const [showPlanned, setShowPlanned] = React.useState(false);
  const [selectedCode, setSelectedCode] = React.useState<string | null>(null);
  const [hoveredCode, setHoveredCode] = React.useState<string | null>(null);

  const layout = React.useMemo(() => buildCausalWavesGraph(entities, docs), [entities, docs]);
  const nodeMap = React.useMemo(() => new Map(layout.nodes.map((n) => [n.code, n])), [layout.nodes]);

  const activeSelected = nodeMap.get(selectedCode ?? "") ?? layout.nodes[0] ?? null;
  const focusCode = hoveredCode ?? activeSelected?.code ?? null;

  const visibleEdges = React.useMemo(
    () => layout.edges.filter((e) => showPlanned || e.kind !== "planned_overlap"),
    [layout.edges, showPlanned],
  );

  const connectedCodes = React.useMemo(() => {
    if (!focusCode) return null;
    const s = new Set<string>([focusCode]);
    for (const ed of visibleEdges) {
      if (ed.fromCode === focusCode) s.add(ed.toCode);
      if (ed.toCode === focusCode) s.add(ed.fromCode);
    }
    return s;
  }, [focusCode, visibleEdges]);

  const selectedBreakdown = React.useMemo(() => {
    if (!activeSelected) return { outgoing: [] as CausalWaveEdge[], incoming: [] as CausalWaveEdge[], planned: [] as CausalWaveEdge[] };
    const code = activeSelected.code;
    return {
      outgoing: layout.edges.filter((e) => e.fromCode === code && e.kind !== "planned_overlap"),
      incoming: layout.edges.filter((e) => e.toCode === code && e.kind !== "planned_overlap"),
      planned: layout.edges.filter((e) => (e.fromCode === code || e.toCode === code) && e.kind === "planned_overlap"),
    };
  }, [layout.edges, activeSelected]);

  const selectedBlast = React.useMemo(
    () => (activeSelected ? computeEntityBlastRadius(activeSelected.entity, docs) : null),
    [activeSelected, docs],
  );

  const plannedTotal = layout.edges.filter((e) => e.kind === "planned_overlap").length;

  const handleOpenComponent = React.useCallback(
    (nodeId: string) => {
      if (onOpenComponent) {
        onOpenComponent(nodeId);
        return;
      }
      const peer = layout.nodes.find(
        (node) => node.code !== activeSelected?.code && node.c4Ids.includes(nodeId),
      );
      if (peer) {
        setSelectedCode(peer.code);
        return;
      }
      if (activeSelected) {
        onOpenEntity(activeSelected.code);
      }
    },
    [onOpenComponent, layout.nodes, activeSelected, onOpenEntity],
  );

  return (
    <div className="flex h-full min-h-0 flex-1 flex-col overflow-hidden rounded-2xl border border-border bg-surface/92 coss-panel">
      <CausalWavesLegend
        plannedTotal={plannedTotal}
        showPlanned={showPlanned}
        onShowPlannedChange={setShowPlanned}
        nodeCount={layout.nodes.length}
        activeEdgeCount={layout.edges.length - plannedTotal}
      />

      <div className="grid min-h-0 flex-1 xl:grid-cols-[minmax(0,1fr)_340px]">
        <CausalWavesCanvas
          layout={layout}
          nodeMap={nodeMap}
          visibleEdges={visibleEdges}
          activeSelectedCode={activeSelected?.code ?? null}
          focusCode={focusCode}
          connectedCodes={connectedCodes}
          onHover={setHoveredCode}
          onSelect={setSelectedCode}
          onOpenEntity={onOpenEntity}
        />
        <CausalWavesInspector
          activeSelected={activeSelected}
          selectedBlast={selectedBlast}
          selectedBreakdown={selectedBreakdown}
          nodeMap={nodeMap}
          onSelect={setSelectedCode}
          onOpenEntity={onOpenEntity}
          onOpenComponent={handleOpenComponent}
        />
      </div>
    </div>
  );
}
