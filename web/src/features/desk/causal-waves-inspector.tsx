import { ArrowLeft, ArrowRight, ArrowUpRight, GitBranch } from "lucide-react";
import { Button } from "@/components/ui/button";
import { humanStateLabel, parsePriorityPrefix } from "@/lib/stream-items";
import type {
  CausalWaveEdge,
  CausalWaveNode,
  EntityBlastRadius,
} from "@/lib/vernier-insights";
import { LEVEL_COLOR } from "@/lib/color-coding";
import { cn } from "@/lib/cn";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";

interface EdgeListProps {
  edges: CausalWaveEdge[];
  nodeMap: Map<string, CausalWaveNode>;
  onSelect: (code: string) => void;
}

function CausalOutgoingSection({ edges, nodeMap, onSelect }: EdgeListProps) {
  if (edges.length === 0) return null;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-1 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
        <ArrowRight className="size-3" /> Кого держит ({edges.length})
      </div>
      {edges.map((ed) => {
        const target = nodeMap.get(ed.toCode)?.entity;
        if (!target) return null;
        return (
          <button
            key={ed.id}
            type="button"
            onClick={() => onSelect(target.code)}
            className={cn(
              "w-full space-y-1 rounded-xl border bg-surface p-2.5 text-left transition-colors cursor-pointer",
              ed.kind === "active_collision"
                ? "border-danger-border/70 hover:border-danger-fg/60"
                : "border-border-subtle hover:border-border-strong",
            )}
          >
            <div className="flex items-center justify-between text-[11.5px]">
              <span className="font-mono font-semibold text-foreground">{target.code}</span>
              <span className={ed.kind === "active_collision" ? "font-mono text-[10px] text-danger-fg" : "font-mono text-[10px] text-l2-fg"}>
                {ed.kind === "active_collision" ? "≠ общие файлы" : "→ зависимость"}
              </span>
            </div>
            <div className="line-clamp-1 text-[11.5px] text-foreground-secondary">
              {parsePriorityPrefix(target.taskItem?.title || target.title).cleanTitle}
            </div>
            {ed.sharedPaths.length > 0 && (
              <div className="break-all font-mono text-[10px] text-muted-foreground/80">
                {ed.sharedPaths.join(", ")}
              </div>
            )}
          </button>
        );
      })}
    </div>
  );
}

function CausalIncomingSection({ edges, nodeMap, onSelect }: EdgeListProps) {
  if (edges.length === 0) return null;
  return (
    <div className="space-y-1.5">
      <div className="flex items-center gap-1 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
        <ArrowLeft className="size-3" /> От чего зависит ({edges.length})
      </div>
      {edges.map((ed) => {
        const src = nodeMap.get(ed.fromCode)?.entity;
        if (!src) return null;
        return (
          <button
            key={ed.id}
            type="button"
            onClick={() => onSelect(src.code)}
            className={cn(
              "w-full space-y-1 rounded-xl border bg-surface p-2.5 text-left transition-colors cursor-pointer",
              ed.kind === "active_collision"
                ? "border-danger-border/70 hover:border-danger-fg/60"
                : "border-border-subtle hover:border-border-strong",
            )}
          >
            <div className="flex items-center justify-between text-[11.5px]">
              <span className="font-mono font-semibold text-foreground">{src.code}</span>
              <span className="text-[10px] text-muted-foreground">
                {humanStateLabel(src.state)}
              </span>
            </div>
            <div className="line-clamp-1 text-[11.5px] text-foreground-secondary">
              {parsePriorityPrefix(src.taskItem?.title || src.title).cleanTitle}
            </div>
            {ed.sharedPaths.length > 0 && (
              <div className="break-all font-mono text-[10px] text-muted-foreground/80">
                {ed.sharedPaths.join(", ")}
              </div>
            )}
          </button>
        );
      })}
    </div>
  );
}

function CausalPlannedDetails({
  planned,
  selectedCode,
  onSelect,
}: {
  planned: CausalWaveEdge[];
  selectedCode: string;
  onSelect: (code: string) => void;
}) {
  if (planned.length === 0) return null;
  return (
    <details className="border-t border-border-subtle pt-2 text-[11px] text-muted-foreground">
      <summary className="flex cursor-pointer list-none items-center justify-between font-mono">
        <span className="inline-flex items-center gap-1">
          <GitBranch className="size-3" /> Плановые пересечения
        </span>
        <span>{planned.length}</span>
      </summary>
      <div className="mt-1.5 space-y-1">
        {planned.map((ed) => {
          const other = ed.fromCode === selectedCode ? ed.toCode : ed.fromCode;
          return (
            <button
              key={ed.id}
              type="button"
              onClick={() => onSelect(other)}
              className="w-full rounded bg-surface-subtle/60 p-1.5 text-left cursor-pointer hover:bg-surface-subtle"
            >
              <div className="font-mono font-semibold text-foreground">{other}</div>
              <div className="truncate font-mono text-[10px]">{ed.sharedPaths.join(", ")}</div>
            </button>
          );
        })}
      </div>
    </details>
  );
}

export interface CausalSelectedBreakdown {
  outgoing: CausalWaveEdge[];
  incoming: CausalWaveEdge[];
  planned: CausalWaveEdge[];
}

interface CausalWavesInspectorProps {
  activeSelected: CausalWaveNode | null;
  selectedBlast: EntityBlastRadius | null;
  selectedBreakdown: CausalSelectedBreakdown;
  nodeMap: Map<string, CausalWaveNode>;
  onSelect: (code: string) => void;
  onOpenEntity: (code: string) => void;
  onOpenComponent?: (nodeId: string) => void;
}

export function CausalWavesInspector({
  activeSelected,
  selectedBlast,
  selectedBreakdown,
  nodeMap,
  onSelect,
  onOpenEntity,
  onOpenComponent,
}: CausalWavesInspectorProps) {
  const asideRef = useScrollFadeCallback<HTMLElement>("y", { fadeSize: 24 });
  return (
    <aside
      ref={asideRef}
      className="overflow-y-auto border-l border-border-subtle bg-surface/65 p-4 space-y-3.5"
    >
      {activeSelected && (
        <>
          <div className="space-y-1.5">
            <div className="flex items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="font-mono text-[12.5px] font-semibold text-foreground">
                  {activeSelected.code}
                </span>
                {activeSelected.entity.isPending && (
                  <span
                    className={cn(
                      "rounded px-1.5 py-0.5 font-mono text-[10px] font-semibold",
                      LEVEL_COLOR[activeSelected.entity.level].pill,
                    )}
                  >
                    {LEVEL_COLOR[activeSelected.entity.level].gateCode}
                  </span>
                )}
              </div>
              <Button
                variant="primary"
                size="xs"
                onClick={() => onOpenEntity(activeSelected.code)}
              >
                Открыть лист
                <ArrowUpRight className="size-3" />
              </Button>
            </div>
            <div className="text-[13px] font-medium leading-snug text-foreground">
              {parsePriorityPrefix(activeSelected.entity.taskItem?.title || activeSelected.entity.title).cleanTitle}
            </div>
            {selectedBlast && selectedBlast.c4Nodes.length > 0 && (
              <div className="flex flex-wrap gap-1 pt-0.5">
                {selectedBlast.c4Nodes.map((n) => (
                  <button
                    key={n.id}
                    type="button"
                    data-causal-c4-badge={n.id}
                    title={n.label ? `${n.label} (${n.id})` : n.id}
                    onClick={() => onOpenComponent?.(n.id)}
                    className="inline-flex items-center gap-1 rounded border border-c4-border/70 bg-c4-bg/70 px-1.5 py-0.5 font-mono text-[10px] text-c4-fg transition-colors hover:border-c4-border hover:bg-c4-bg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)] cursor-pointer"
                  >
                    <span>{n.id}</span>
                    <ArrowUpRight className="size-2.5 opacity-70" />
                  </button>
                ))}
              </div>
            )}
          </div>

          <div className="rounded-lg border border-border-subtle bg-surface-subtle/50 p-2.5 text-[12px] text-foreground-secondary">
            {selectedBreakdown.outgoing.length > 0 ? (
              <>
                Закрытие <strong className="font-mono text-foreground">{activeSelected.code}</strong> напрямую освободит{" "}
                <strong>{selectedBreakdown.outgoing.length}</strong>{" "}
                {selectedBreakdown.outgoing.length === 1 ? "задачу" : "задач(и)"} — приоритетная точка разблокировки.
              </>
            ) : selectedBreakdown.incoming.length > 0 ? (
              <>
                <strong className="font-mono text-foreground">{activeSelected.code}</strong> зависит от{" "}
                <strong>{selectedBreakdown.incoming.length}</strong> активных задач по общим путям.
              </>
            ) : (
              <>
                <strong className="font-mono text-foreground">{activeSelected.code}</strong> изолирована от активных веток — можно вести параллельно.
              </>
            )}
          </div>

          <CausalOutgoingSection edges={selectedBreakdown.outgoing} nodeMap={nodeMap} onSelect={onSelect} />
          <CausalIncomingSection edges={selectedBreakdown.incoming} nodeMap={nodeMap} onSelect={onSelect} />
          <CausalPlannedDetails
            planned={selectedBreakdown.planned}
            selectedCode={activeSelected.code}
            onSelect={onSelect}
          />
        </>
      )}
    </aside>
  );
}
