import { humanStateLabel, parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";
import type {
  CausalWaveEdge,
  CausalWaveLayout,
  CausalWaveNode,
} from "@/lib/vernier-insights";

function accentFor(e: StreamEntity): string {
  if (e.oobCommit || e.discrepancy) return "var(--danger-fg)";
  if (e.level === "L4") return "var(--l4-bar)";
  if (e.level === "L1") return "var(--l1-bar)";
  if (e.level === "L3") return "var(--l3-bar)";
  if (e.level === "L2") return "var(--l2-bar)";
  return "var(--border-strong)";
}

interface CausalWavesEdgesProps {
  visibleEdges: CausalWaveEdge[];
  nodeMap: Map<string, CausalWaveNode>;
  focusCode: string | null;
}

function CausalWavesEdges({ visibleEdges, nodeMap, focusCode }: CausalWavesEdgesProps) {
  return (
    <>
      {visibleEdges.map((ed) => {
        const from = nodeMap.get(ed.fromCode);
        const to = nodeMap.get(ed.toCode);
        if (!from || !to) return null;
        const sameCol = Math.abs(from.x - to.x) < 10;
        const x1 = from.x + from.w;
        const y1 = from.y + from.h / 2;
        const x2 = sameCol ? to.x + to.w : to.x;
        const y2 = to.y + to.h / 2;
        const d = sameCol
          ? `M ${x1} ${y1} C ${x1 + 42} ${y1}, ${x2 + 42} ${y2}, ${x2} ${y2}`
          : `M ${x1} ${y1} C ${(x1 + x2) / 2} ${y1}, ${(x1 + x2) / 2} ${y2}, ${x2} ${y2}`;

        const touchesFocus = !focusCode || ed.fromCode === focusCode || ed.toCode === focusCode;
        const stroke =
          ed.kind === "active_collision"
            ? "var(--danger-fg)"
            : ed.kind === "unblocks"
              ? "var(--l2-bar)"
              : "var(--border-strong)";
        const marker =
          ed.kind === "active_collision"
            ? "url(#sd-wave-col)"
            : ed.kind === "unblocks"
              ? "url(#sd-wave-unblock)"
              : "url(#sd-wave-plan)";

        return (
          <path
            key={ed.id}
            d={d}
            fill="none"
            stroke={stroke}
            opacity={touchesFocus ? (ed.kind === "planned_overlap" ? 0.65 : 0.92) : 0.14}
            strokeWidth={touchesFocus ? 1.75 : 1.15}
            strokeDasharray={ed.kind === "active_collision" ? "5 3" : ed.kind === "planned_overlap" ? "2 3" : undefined}
            markerEnd={marker}
          />
        );
      })}

      {visibleEdges.map((ed) => {
        const from = nodeMap.get(ed.fromCode);
        const to = nodeMap.get(ed.toCode);
        if (!from || !to) return null;
        const touchesFocus = !focusCode || ed.fromCode === focusCode || ed.toCode === focusCode;
        if (!touchesFocus || !focusCode || ed.kind === "planned_overlap") return null;
        const sameCol = Math.abs(from.x - to.x) < 10;
        const x1 = from.x + from.w;
        const y1 = from.y + from.h / 2;
        const x2 = sameCol ? to.x + to.w : to.x;
        const y2 = to.y + to.h / 2;
        const stroke = ed.kind === "active_collision" ? "var(--danger-fg)" : "var(--l2-bar)";
        const pillX = sameCol ? x1 + 42 : x2 - 62;
        const pillY = sameCol ? (y1 + y2) / 2 : y2 - 12;

        return (
          <g key={`lbl-${ed.id}`} transform={`translate(${pillX}, ${pillY})`}>
            <rect
              x={-52}
              y={-8.5}
              width={104}
              height={16}
              rx={4}
              fill="var(--surface)"
              stroke="var(--border-subtle)"
              strokeWidth={0.8}
            />
            <text x={0} y={2.5} textAnchor="middle" fontSize="9" fill={stroke} fontFamily="var(--font-mono)">
              {ed.label.length > 16 ? `${ed.label.slice(0, 15)}…` : ed.label}
            </text>
          </g>
        );
      })}
    </>
  );
}

interface CausalWavesNodeCardProps {
  node: CausalWaveNode;
  isSelected: boolean;
  isDimmed: boolean;
  onHover: (code: string | null) => void;
  onSelect: (code: string) => void;
  onOpenEntity: (code: string) => void;
}

function CausalWavesNodeCard({
  node,
  isSelected,
  isDimmed,
  onHover,
  onSelect,
  onOpenEntity,
}: CausalWavesNodeCardProps) {
  const e = node.entity;
  const accent = accentFor(e);
  const displayTitle = parsePriorityPrefix(e.taskItem?.title || e.title).cleanTitle;

  return (
    <g
      transform={`translate(${node.x}, ${node.y})`}
      role="button"
      tabIndex={0}
      aria-label={`${e.code}: ${displayTitle}`}
      aria-pressed={isSelected}
      opacity={isDimmed ? 0.46 : 1}
      style={{ cursor: "pointer", transition: "opacity 150ms ease" }}
      className="outline-none focus-visible:outline-2 focus-visible:outline-info-fg"
      onMouseEnter={() => onHover(node.code)}
      onMouseLeave={() => onHover(null)}
      onFocus={() => onHover(node.code)}
      onBlur={() => onHover(null)}
      onClick={() => onSelect(node.code)}
      onDoubleClick={() => onOpenEntity(node.code)}
      onKeyDown={(ev) => {
        if (ev.key === " ") {
          ev.preventDefault();
          onSelect(node.code);
        } else if (ev.key === "Enter") {
          ev.preventDefault();
          if (isSelected) onOpenEntity(node.code);
          else onSelect(node.code);
        }
      }}
    >
      <rect
        width={node.w}
        height={node.h}
        rx={10}
        fill="var(--surface)"
        stroke={isSelected ? "var(--foreground)" : "var(--border-strong)"}
        strokeWidth={isSelected ? 1.7 : 1}
      />
      <rect x={0} y={10} width={3} height={node.h - 20} rx={1.5} fill={accent} />
      <text x={14} y={22} fontSize="11.5" fontWeight="700" fill="var(--foreground)" fontFamily="var(--font-mono)">
        {e.code}
      </text>
      {e.isPending && (
        <text x={78} y={22} fontSize="10" fontWeight="600" fill={accent} fontFamily="var(--font-mono)">
          {e.level}
        </text>
      )}
      <text x={node.w - 12} y={22} textAnchor="end" fontSize="9.5" fill="var(--muted-foreground)">
        {e.runs[0]?.branch?.split("/").pop()?.slice(0, 16) || humanStateLabel(e.state)}
      </text>
      <text x={14} y={42} fontSize="11" fill="var(--foreground-secondary)">
        {displayTitle.length > 31 ? `${displayTitle.slice(0, 30)}…` : displayTitle}
      </text>
      <text x={14} y={61} fontSize="9.5" fill="var(--c4-fg)" fontFamily="var(--font-mono)">
        {node.c4Ids.length > 0 ? node.c4Ids.join(" · ") : "без путей"}
      </text>
      {(node.outCount > 0 || node.inCount > 0) && (
        <text x={node.w - 12} y={61} textAnchor="end" fontSize="9.5" fill="var(--muted-foreground)" fontFamily="var(--font-mono)">
          {node.outCount > 0 ? `→ ${node.outCount}` : ""}
          {node.outCount > 0 && node.inCount > 0 ? "  " : ""}
          {node.inCount > 0 ? `← ${node.inCount}` : ""}
        </text>
      )}
    </g>
  );
}

interface CausalWavesCanvasProps {
  layout: CausalWaveLayout;
  nodeMap: Map<string, CausalWaveNode>;
  visibleEdges: CausalWaveEdge[];
  activeSelectedCode: string | null;
  focusCode: string | null;
  connectedCodes: Set<string> | null;
  onHover: (code: string | null) => void;
  onSelect: (code: string) => void;
  onOpenEntity: (code: string) => void;
}

export function CausalWavesCanvas({
  layout,
  nodeMap,
  visibleEdges,
  activeSelectedCode,
  focusCode,
  connectedCodes,
  onHover,
  onSelect,
  onOpenEntity,
}: CausalWavesCanvasProps) {
  return (
    <div className="min-h-0 overflow-auto p-3">
      {layout.nodes.length === 0 ? (
        <div className="flex h-full items-center justify-center p-8 text-[13px] text-muted-foreground">
          Нет открытых задач — флот свободен.
        </div>
      ) : (
        <svg
          width="100%"
          height={layout.height}
          viewBox={`0 0 ${layout.width} ${layout.height}`}
          preserveAspectRatio="xMidYMin meet"
          className="block min-w-[820px]"
        >
          <defs>
            <marker id="sd-wave-unblock" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6" markerHeight="6" orient="auto">
              <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="var(--l2-bar)" />
            </marker>
            <marker id="sd-wave-col" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="6" markerHeight="6" orient="auto">
              <path d="M 0 1.5 L 8.5 5 L 0 8.5 z" fill="var(--danger-fg)" />
            </marker>
            <marker id="sd-wave-plan" viewBox="0 0 10 10" refX="8.5" refY="5" markerWidth="5" markerHeight="5" orient="auto">
              <path d="M 0 2 L 8 5 L 0 8 z" fill="var(--border-strong)" />
            </marker>
          </defs>

          {[
            { x: layout.laneX.drivers, title: "ВОЛНА 1 · РЕШИТЬ / АКТИВНЫЕ", sub: "разблокируют остальных" },
            { x: layout.laneX.blocked, title: "ВОЛНА 2 · ЗАВИСЯТ / ПЕРЕСЕКАЮТСЯ", sub: "ждут освобождения путей" },
            { x: layout.laneX.independent, title: "ПАРАЛЛЕЛЬНЫЙ ПОТОК", sub: "можно вести независимо" },
          ].map((col) => (
            <g key={col.title}>
              <text x={col.x} y={19} fontSize="10" fontWeight="600" fill="var(--foreground-secondary)" fontFamily="var(--font-mono)">
                {col.title}
              </text>
              <text x={col.x} y={32} fontSize="10" fill="var(--muted-foreground)">
                {col.sub}
              </text>
            </g>
          ))}

          <line
            x1={layout.laneX.independent - 26}
            y1={14}
            x2={layout.laneX.independent - 26}
            y2={layout.height - 14}
            stroke="var(--border-subtle)"
            strokeDasharray="3 4"
          />

          <CausalWavesEdges visibleEdges={visibleEdges} nodeMap={nodeMap} focusCode={focusCode} />

          {layout.nodes.map((node) => (
            <CausalWavesNodeCard
              key={node.code}
              node={node}
              isSelected={activeSelectedCode === node.code}
              isDimmed={Boolean(connectedCodes && !connectedCodes.has(node.code))}
              onHover={onHover}
              onSelect={onSelect}
              onOpenEntity={onOpenEntity}
            />
          ))}
        </svg>
      )}
    </div>
  );
}
