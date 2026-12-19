import {
  AlertTriangle,
  Archive,
  ArrowUpRight,
  BookOpen,
  Box,
  Code2,
  FileCode2,
  Layers,
  MessageSquare,
  PanelLeftClose,
  ShieldAlert,
  X,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { Tooltip } from "@/components/ui/tooltip";
import type { C4Node } from "@/data/mock-desk-types";
import { c4LayerIcon } from "@/features/desk/c4-map-view";
import type { C4NodeRelations } from "@/features/desk/c4-node-contracts";
import { useT } from "@/lib/i18n";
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
  const t = useT();
  if (conflicts.length === 0) return null;
  return (
    <DisclosureSection
      data-c4-conflicts="true"
      defaultOpen
      className="border-danger-border/80"
      bodyClassName="border-t border-danger-border/55 divide-danger-border/40"
      icon={<AlertTriangle className="size-3.5 text-danger-fg" />}
      title={
        <span className="text-danger-fg">
          {t("c4.conflictsTitle", { count: conflicts.length })}
        </span>
      }
    >
      {conflicts.map((c, idx) => (
        <button
          key={`${c.node.id}-${idx}`}
          type="button"
          data-c4-conflict-row={c.node.id}
          onClick={() => onOpenNode(c.node)}
          className="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left text-[12px] transition-colors hover:bg-danger-bg/20 cursor-pointer"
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
    </DisclosureSection>
  );
}

export function C4MissingContractsSection({
  missingContracts,
  onOpenNode,
}: {
  missingContracts: C4NodeRelations["missingContracts"];
  onOpenNode: (node: GraphNode) => void;
}) {
  const t = useT();
  if (missingContracts.length === 0) return null;
  return (
    <DisclosureSection
      data-c4-missing="true"
      defaultOpen
      tone="warning"
      icon={<AlertTriangle className="size-3.5 text-warning-fg" />}
      title={t("c4.missingContractsTitle", { count: missingContracts.length })}
    >
      {missingContracts.map((m, idx) => (
        <button
          key={`${m.node.id}-${m.direction}-${idx}`}
          type="button"
          data-c4-missing-row={`${m.node.id}-${m.direction}`}
          onClick={() => onOpenNode(m.node)}
          className="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left text-[12px] transition-colors hover:bg-warning-bg/20 cursor-pointer"
        >
          <div className="min-w-0">
            <div className="font-mono text-[11px] font-semibold text-warning-fg">
              {m.direction === "in" ? `← ${m.node.badge}` : `${m.node.badge} →`} · {m.label}
            </div>
          </div>
          <ArrowUpRight className="size-3.5 shrink-0 text-warning-fg" />
        </button>
      ))}
    </DisclosureSection>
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
  const t = useT();
  if (specs.length === 0 && adrs.length === 0) return null;
  return (
    <DisclosureSection
      data-c4-governance="true"
      defaultOpen
      icon={<BookOpen className="size-3.5" />}
      title={t("c4.governanceTitle")}
      count={specs.length + adrs.length}
    >
      {specs.map((s) => (
        <button
          key={s.node.id}
          type="button"
          data-flow-link={s.node.sheetId}
          data-c4-governance-row={s.node.id}
          onClick={() => onOpenNode(s.node)}
          className="group flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
        >
          <span className="flex min-w-0 items-center gap-2">
            <Layers className="size-3.5 shrink-0 text-l2-fg" />
            <span className="shrink-0 font-mono text-[11.5px] font-medium text-l2-fg">
              {s.node.badge}
            </span>
            {s.node.title && s.node.title !== s.node.badge && (
              <span className="truncate text-[12px] text-muted-foreground group-hover:text-foreground-secondary transition-colors">
                {s.node.title}
              </span>
            )}
          </span>
          <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground opacity-60 transition-opacity group-hover:opacity-100" />
        </button>
      ))}
      {adrs.map((a) => (
        <button
          key={a.node.id}
          type="button"
          data-flow-link={a.node.sheetId}
          data-c4-governance-row={a.node.id}
          onClick={() => onOpenNode(a.node)}
          className="group flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
        >
          <span className="flex min-w-0 items-center gap-2">
            <BookOpen className="size-3.5 shrink-0 text-l2-fg" />
            <span className="shrink-0 font-mono text-[11.5px] font-semibold text-foreground">
              {a.node.badge}
            </span>
            {a.node.title && a.node.title !== a.node.badge && (
              <span className="truncate text-[12px] text-muted-foreground group-hover:text-foreground-secondary transition-colors">
                {a.node.title}
              </span>
            )}
          </span>
          <ArrowUpRight className="size-3.5 shrink-0 text-muted-foreground opacity-60 transition-opacity group-hover:opacity-100" />
        </button>
      ))}
    </DisclosureSection>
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
  const t = useT();
  return (
    <div className="space-y-3">
      <DisclosureSection
        data-c4-work="true"
        defaultOpen
        icon={<MessageSquare className="size-3.5" />}
        title={t("c4.activeWorkTitle")}
        count={activeTasks.length}
        meta={
          archivedTasks.length > 0
            ? t("c4.archiveCountMeta", { count: archivedTasks.length })
            : undefined
        }
      >
        {activeTasks.length === 0 ? (
          <div className="px-3.5 py-3 text-[12px] text-muted-foreground">
            {t("c4.noActiveTasks")}
          </div>
        ) : (
          activeTasks.slice(0, 8).map((item) => (
            <button
              key={item.node.id}
              type="button"
              data-flow-link={item.node.sheetId}
              data-c4-work-row={item.node.id}
              onClick={() => onOpenNode(item.node)}
              className="flex w-full items-center justify-between gap-2 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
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
          ))
        )}
      </DisclosureSection>

      {archivedTasks.length > 0 && (
        <DisclosureSection
          data-c4-work-archive="true"
          open={showArchive}
          onOpenChange={() => onToggleArchive()}
          unmountOnCollapse
          icon={<Archive className="size-3.5" />}
          title={t("c4.archiveTasksTitle")}
          count={archivedTasks.length}
        >
          {archivedTasks.slice(0, 12).map((item) => (
            <button
              key={item.node.id}
              type="button"
              data-c4-archive-row={item.node.id}
              onClick={() => onOpenNode(item.node)}
              className="flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left text-[11.5px] text-muted-foreground transition-colors hover:bg-surface-subtle/45 hover:text-foreground cursor-pointer"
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
        </DisclosureSection>
      )}
    </div>
  );
}

export function C4TracesSection({ traces }: { traces?: C4Node["traces"] }) {
  const t = useT();
  if (!traces || traces.length === 0) return null;
  return (
    <DisclosureSection
      data-c4-traces="true"
      defaultOpen
      icon={<Code2 className="size-3.5" />}
      title={t("c4.tracesTitle")}
      count={traces.length}
    >
      {traces.map((tr, i) => (
        <div
          key={`${tr.file}-${tr.symbol}-${i}`}
          data-c4-trace-row={i}
          className="px-3.5 py-2.5 font-mono text-[10.5px] space-y-0.5 transition-colors hover:bg-surface-subtle/30"
        >
          <div className="text-foreground">
            {tr.file} · <span className="text-c4-fg">{tr.symbol}</span>
          </div>
          <div className="text-muted-foreground truncate">Test: {tr.test}</div>
        </div>
      ))}
    </DisclosureSection>
  );
}
