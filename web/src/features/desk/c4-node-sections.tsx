import {
  AlertTriangle,
  ArrowUpRight,
  BookOpen,
  Box,
  ChevronDown,
  ChevronRight,
  Code2,
  FileCode2,
  Layers,
  MessageSquare,
  PanelLeftClose,
  ShieldAlert,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { Tooltip } from "@/components/ui/tooltip";
import type { C4Node } from "@/data/mock-desk-types";
import { c4LayerIcon } from "@/features/desk/c4-map-view";
import type { C4NodeRelations } from "@/features/desk/c4-node-contracts";
import type { GraphNode } from "@/lib/reality-graph";

export function C4NodeHeader({
  nodeId,
  c4,
  driftOpen,
  canReportDrift,
  onToggleDrift,
  onFoldSheet,
  onCloseSheet,
}: {
  nodeId: string;
  c4?: C4Node;
  driftOpen: boolean;
  canReportDrift: boolean;
  onToggleDrift: () => void;
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  const Icon = c4 ? c4LayerIcon(c4.layer) : Box;
  return (
    <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4">
      <div className="flex items-center gap-2 min-w-0">
        <Icon className="size-3.5 text-c4-fg shrink-0" />
        <span className="truncate font-mono text-[12px] font-semibold text-c4-fg">
          C4 · {nodeId}
        </span>
        {c4 && (
          <span className="shrink-0 rounded-full border border-c4-border bg-c4-bg px-2 py-0.5 font-mono text-[10px] font-medium text-c4-fg">
            {c4.container || c4.layer}
          </span>
        )}
      </div>
      <div className="flex items-center gap-1 shrink-0">
        {c4 && canReportDrift && (
          <Tooltip content="Зафиксировать расхождение архитектуры с кодом">
            <Button
              variant={driftOpen ? "secondary" : "ghost"}
              size="xs"
              onClick={onToggleDrift}
              className="text-muted-foreground hover:text-foreground"
            >
              <ShieldAlert className="size-3 text-warning-fg" />
              <span className="hidden sm:inline">Сообщить о дрейфе</span>
            </Button>
          </Tooltip>
        )}
        {onFoldSheet && (
          <Tooltip content="Свернуть в корешок">
            <Button
              variant="ghost"
              size="icon-sm"
              data-fold-trigger="true"
              aria-label="Свернуть лист в корешок"
              onMouseDown={(e) => e.stopPropagation()}
              onClick={(e) => {
                e.stopPropagation();
                onFoldSheet();
              }}
            >
              <PanelLeftClose className="size-3.5" />
            </Button>
          </Tooltip>
        )}
        <Tooltip content="Закрыть лист (W)">
          <Button
            variant="ghost"
            size="icon-sm"
            data-sheet-close="true"
            aria-label="Закрыть лист"
            onMouseDown={(e) => e.stopPropagation()}
            onClick={(e) => {
              e.stopPropagation();
              onCloseSheet();
            }}
          >
            <X className="size-3.5" />
          </Button>
        </Tooltip>
      </div>
    </header>
  );
}

export function C4NodeIntro({ c4 }: { c4: C4Node }) {
  return (
    <div className="space-y-1.5">
      <h1 className="text-[20px] font-semibold leading-tight tracking-[-0.02em] text-foreground">
        {c4.label}
      </h1>
      {c4.tech &&
        !(c4.codePaths?.length === 1 && c4.codePaths[0].trim() === c4.tech.trim()) && (
          <p className="text-[13px] leading-relaxed text-foreground-secondary">
            {c4.tech}
          </p>
        )}
      {c4.codePaths && c4.codePaths.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          {c4.codePaths.map((p) => (
            <span
              key={p}
              className="rounded-md border border-border-subtle bg-surface-subtle/60 px-2 py-0.5 font-mono text-[10.5px] text-muted-foreground"
            >
              {p}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

export function C4ConflictsSection({
  conflicts,
  onOpenNode,
}: {
  conflicts: C4NodeRelations["conflicts"];
  onOpenNode: (node: GraphNode) => void;
}) {
  if (conflicts.length === 0) return null;
  return (
    <section className="rounded-xl border border-danger-border bg-danger-bg/35 p-3.5 space-y-2">
      <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-danger-fg">
        <AlertTriangle className="size-3.5" />
        <span>Нарушения архитектуры ({conflicts.length})</span>
      </div>
      <div className="space-y-1.5">
        {conflicts.map((c, idx) => (
          <button
            key={`${c.node.id}-${idx}`}
            type="button"
            onClick={() => onOpenNode(c.node)}
            className="flex w-full items-center justify-between gap-2 rounded-xl border border-danger-border/70 bg-surface/90 px-3 py-2 text-left text-[12px] hover:border-danger-fg transition-colors cursor-pointer"
          >
            <div className="min-w-0">
              <div className="font-mono text-[11px] font-semibold text-danger-fg">
                {c.node.badge} · {c.label}
              </div>
              {c.locator && (
                <div className="font-mono text-[10.5px] text-muted-foreground truncate">
                  {c.locator}
                </div>
              )}
            </div>
            <ArrowUpRight className="size-3.5 shrink-0 text-danger-fg" />
          </button>
        ))}
      </div>
    </section>
  );
}

export function C4MissingContractsSection({
  missingContracts,
  onOpenNode,
}: {
  missingContracts: C4NodeRelations["missingContracts"];
  onOpenNode: (node: GraphNode) => void;
}) {
  if (missingContracts.length === 0) return null;
  return (
    <section className="rounded-xl border border-warning-border bg-warning-bg/30 p-3.5 space-y-2">
      <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-warning-fg">
        <AlertTriangle className="size-3.5" />
        <span>Не найдено в коде ({missingContracts.length})</span>
      </div>
      <div className="space-y-1.5">
        {missingContracts.map((m, idx) => (
          <button
            key={`${m.node.id}-${m.direction}-${idx}`}
            type="button"
            onClick={() => onOpenNode(m.node)}
            className="flex w-full items-center justify-between gap-2 rounded-xl border border-warning-border/70 bg-surface/90 px-3 py-2 text-left text-[12px] hover:border-warning-fg transition-colors cursor-pointer"
          >
            <div className="min-w-0">
              <div className="font-mono text-[11px] font-semibold text-warning-fg">
                {m.direction === "in" ? `← ${m.node.badge}` : `${m.node.badge} →`} · {m.label}
              </div>
            </div>
            <ArrowUpRight className="size-3.5 shrink-0 text-warning-fg" />
          </button>
        ))}
      </div>
    </section>
  );
}

export function C4GovernanceSection({
  specs,
  adrs,
  onOpenNode,
}: {
  specs: C4NodeRelations["specs"];
  adrs: C4NodeRelations["adrs"];
  onOpenNode: (node: GraphNode) => void;
}) {
  if (specs.length === 0 && adrs.length === 0) return null;
  return (
    <section className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-2.5">
      <div className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
        Решения ADR и спецификации OpenSpec
      </div>
      <div className="flex flex-wrap gap-1.5">
        {specs.map((s) => (
          <button
            key={s.node.id}
            type="button"
            data-flow-link={s.node.sheetId}
            onClick={() => onOpenNode(s.node)}
            className="inline-flex items-center gap-1.5 rounded-lg border border-l2-border/80 bg-l2-bg/45 px-2.5 py-1 font-mono text-[11px] font-medium text-l2-fg hover:bg-l2-bg transition-colors cursor-pointer"
          >
            <Layers className="size-3" />
            {s.node.badge}
          </button>
        ))}
        {adrs.map((a) => (
          <button
            key={a.node.id}
            type="button"
            data-flow-link={a.node.sheetId}
            onClick={() => onOpenNode(a.node)}
            className="inline-flex items-center gap-1.5 rounded-lg border border-l2-border bg-surface px-2.5 py-1 font-mono text-[11px] font-semibold text-l2-fg hover:bg-l2-bg/60 transition-colors cursor-pointer"
          >
            <BookOpen className="size-3" />
            {a.node.badge}
          </button>
        ))}
      </div>
    </section>
  );
}

export function C4WorkSection({
  activeTasks,
  archivedTasks,
  showArchive,
  onToggleArchive,
  onOpenNode,
}: {
  activeTasks: C4NodeRelations["activeTasks"];
  archivedTasks: C4NodeRelations["archivedTasks"];
  showArchive: boolean;
  onToggleArchive: () => void;
  onOpenNode: (node: GraphNode) => void;
}) {
  return (
    <section className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-2.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
          Живая работа в контуре ({activeTasks.length})
        </span>
        {archivedTasks.length > 0 && (
          <span className="font-mono text-[10.5px] text-muted-foreground">
            в архиве: {archivedTasks.length}
          </span>
        )}
      </div>
      {activeTasks.length === 0 ? (
        <div className="rounded-xl border border-dashed border-border-subtle px-3 py-2.5 text-[12px] text-muted-foreground">
          Активных задач в этом компоненте сейчас нет.
        </div>
      ) : (
        <div className="space-y-1.5">
          {activeTasks.slice(0, 8).map((item) => (
            <button
              key={item.node.id}
              type="button"
              data-flow-link={item.node.sheetId}
              onClick={() => onOpenNode(item.node)}
              className="flex w-full items-center justify-between gap-2 rounded-xl border border-border-subtle bg-surface-subtle/35 px-3 py-2 text-left hover:border-border-strong hover:bg-surface transition-colors cursor-pointer"
            >
              <div className="min-w-0">
                <div className="flex items-center gap-1.5">
                  {item.isDiff ? (
                    <FileCode2 className="size-3 text-l1-fg shrink-0" />
                  ) : (
                    <MessageSquare className="size-3 text-muted-foreground shrink-0" />
                  )}
                  <span className="font-mono text-[11px] font-semibold text-foreground">
                    {item.node.badge}
                  </span>
                  <span className="text-[10.5px] text-muted-foreground">
                    · {item.node.subtitle}
                  </span>
                </div>
                <div className="truncate text-[12px] text-foreground-secondary">
                  {item.node.title}
                </div>
              </div>
              <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground" />
            </button>
          ))}
        </div>
      )}

      {archivedTasks.length > 0 && (
        <div className="pt-1">
          <button
            type="button"
            onClick={onToggleArchive}
            className="inline-flex items-center gap-1.5 text-[11.5px] font-medium text-muted-foreground hover:text-foreground cursor-pointer"
          >
            {showArchive ? (
              <ChevronDown className="size-3.5" />
            ) : (
              <ChevronRight className="size-3.5" />
            )}
            Архив: ещё {archivedTasks.length} завершённых задач
          </button>
          {showArchive && (
            <div className="mt-2 space-y-1">
              {archivedTasks.slice(0, 12).map((item) => (
                <button
                  key={item.node.id}
                  type="button"
                  onClick={() => onOpenNode(item.node)}
                  className="flex w-full items-center justify-between gap-2 rounded-lg border border-border-subtle/70 px-2.5 py-1.5 text-left text-[11.5px] text-muted-foreground hover:border-border hover:text-foreground transition-colors cursor-pointer"
                >
                  <span className="truncate">
                    <span className="font-mono font-medium text-foreground/80">
                      {item.node.badge}
                    </span>{" "}
                    · {item.node.title}
                  </span>
                  <ArrowUpRight className="size-3 shrink-0" />
                </button>
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  );
}

export function C4TracesSection({ traces }: { traces?: C4Node["traces"] }) {
  if (!traces || traces.length === 0) return null;
  return (
    <section className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-2">
      <div className="flex items-center gap-1.5 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
        <Code2 className="size-3.5" />
        <span>Трассы кода и тестов ({traces.length})</span>
      </div>
      <div className="space-y-1.5">
        {traces.map((tr, i) => (
          <div
            key={`${tr.file}-${tr.symbol}-${i}`}
            className="rounded-xl border border-border-subtle bg-surface-subtle/35 px-3 py-2 font-mono text-[10.5px] space-y-0.5"
          >
            <div className="text-foreground">
              {tr.file} · <span className="text-c4-fg">{tr.symbol}</span>
            </div>
            <div className="text-muted-foreground truncate">Test: {tr.test}</div>
          </div>
        ))}
      </div>
    </section>
  );
}
