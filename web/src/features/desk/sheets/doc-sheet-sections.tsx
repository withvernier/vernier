import {
  ArrowUpRight,
  BookOpen,
  Box,
  Clock,
  Layers,
  ListTree,
  PanelLeftClose,
  ShieldAlert,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { Input, Textarea } from "@/components/ui/input";
import { MarkdownProse } from "@/components/ui/markdown";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { type RealityGraph } from "@/lib/reality-graph";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { DocPassport, DocSheetProps, useDocDrift } from "./doc-sheet";

export function DocSheetHeader({
  activeDoc,
  passport,
  drift: { driftOpen, setDriftOpen },
  onReportDrift,
  onFoldSheet,
  onCloseSheet,
}: {
  activeDoc: KnowledgeDoc;
  passport: DocPassport;
  drift: ReturnType<typeof useDocDrift>;
  onReportDrift?: DocSheetProps["onReportDrift"];
  onFoldSheet?: () => void;
  onCloseSheet: () => void;
}) {
  return (
    <header className="shrink-0 flex h-[48px] items-center justify-between gap-2 border-b border-border-subtle px-4 overflow-hidden">
      <div className="flex flex-1 items-center gap-2 min-w-0 overflow-hidden">
        <BookOpen className="size-3.5 text-l2-fg shrink-0" />
        <Badge
          variant="outline"
          mono
          title={activeDoc.code}
          className="min-w-0 max-w-full shrink overflow-hidden"
        >
          <span className="truncate">{activeDoc.code}</span>
        </Badge>
        <Tooltip content={passport.statusMeta.tooltip}>
          {passport.statusMeta.variant === "warning" ? (
            <Badge variant="warning" dot className="shrink-0">
              {passport.statusMeta.label}
            </Badge>
          ) : (
            <span className="inline-flex shrink-0 items-center gap-1.5 rounded-full border border-border-subtle bg-surface-subtle/80 px-2 py-0.5 text-[11px] font-medium text-muted-foreground">
              <span
                className={cn(
                  "size-1.5 rounded-full",
                  passport.statusMeta.variant === "success"
                    ? "bg-success-fg"
                    : "bg-muted-foreground/60",
                )}
                aria-hidden="true"
              />
              <span>{passport.statusMeta.label}</span>
            </span>
          )}
        </Tooltip>
      </div>
      <div className="flex items-center gap-1 shrink-0">
        {onReportDrift && (
          <Tooltip content="Зафиксировать расхождение документа с реальностью">
            <Button
              variant={driftOpen ? "secondary" : "ghost"}
              size="xs"
              aria-label="Сообщить о дрейфе"
              onClick={() => setDriftOpen((v) => !v)}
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
            onClick={onCloseSheet}
          >
            <X className="size-3.5" />
          </Button>
        </Tooltip>
      </div>
    </header>
  );
}

export function DocDriftForm({
  activeDoc,
  drift: {
    driftStatement,
    setDriftStatement,
    driftReason,
    setDriftReason,
    setDriftOpen,
    submittingDrift,
    submitDrift,
  },
}: {
  activeDoc: KnowledgeDoc;
  drift: ReturnType<typeof useDocDrift>;
}) {
  return (
    <form
      onSubmit={(e) => submitDrift(e, activeDoc)}
      className="rounded-2xl border border-warning-border bg-warning-bg/25 p-3.5 space-y-2.5"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-warning-fg">
          <ShieldAlert className="size-3.5" />
          Сообщить о дрейфе · {activeDoc.code}
        </span>
        <button
          type="button"
          onClick={() => setDriftOpen(false)}
          aria-label="Закрыть форму дрейфа"
          className="rounded p-0.5 text-muted-foreground hover:text-foreground cursor-pointer"
        >
          <X className="size-3.5" />
        </button>
      </div>
      <Input
        autoFocus
        value={driftStatement}
        onChange={(e) => setDriftStatement(e.target.value)}
        placeholder={`Что устарело или противоречит коду в ${activeDoc.code}…`}
        className="h-8.5 bg-surface text-[12.5px]"
      />
      <Textarea
        rows={2}
        value={driftReason}
        onChange={(e) => setDriftReason(e.target.value)}
        placeholder="Подтверждение, файл или задача (необязательно)…"
        className="min-h-[56px] bg-surface text-[12px]"
      />
      <div className="flex justify-end gap-1.5">
        <Button
          variant="ghost"
          size="xs"
          type="button"
          onClick={() => setDriftOpen(false)}
        >
          Отмена
        </Button>
        <Button
          variant="primary"
          size="xs"
          type="submit"
          disabled={submittingDrift || !driftStatement.trim()}
        >
          Зафиксировать дрейф
        </Button>
      </div>
    </form>
  );
}

export function DocTitle({
  activeDoc,
  passport,
  graph,
  isIndexedFallback,
}: {
  activeDoc: KnowledgeDoc;
  passport: DocPassport;
  graph?: RealityGraph;
  isIndexedFallback: boolean;
}) {
  return (
    <header data-doc-passport="true" className="space-y-2">
      <h2 className="break-words text-[20px] font-semibold leading-tight tracking-[-0.02em] text-foreground">
        {activeDoc.title}
      </h2>
      {(activeDoc.updated || (graph && !isIndexedFallback)) && (
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 font-mono text-[11px] text-muted-foreground">
          {activeDoc.updated && (
            <span className="inline-flex items-center gap-1">
              <Clock className="size-3 opacity-70" />
              {activeDoc.updated}
            </span>
          )}
          {graph && !isIndexedFallback && passport.activeTaskCount > 0 && (
            <span>· {passport.activeTaskCount} акт. задач</span>
          )}
        </div>
      )}
      {activeDoc.summary && (
        <p className="text-[13.5px] leading-relaxed text-foreground-secondary">
          {activeDoc.summary}
        </p>
      )}
    </header>
  );
}

export function DocRequirements({ activeDoc }: { activeDoc: KnowledgeDoc }) {
  const t = useT();
  if (!activeDoc.requirements || activeDoc.requirements.length === 0) return null;
  const totalScenarios = activeDoc.requirements.reduce(
    (s, r) => s + r.scenarios.length,
    0,
  );
  const scenariosMeta = t("doc.scenariosCount", { count: totalScenarios });

  if (activeDoc.sections && activeDoc.sections.length > 0) {
    return (
      <DisclosureSection
        data-doc-outline="true"
        defaultOpen={false}
        icon={<ListTree className="size-3.5" />}
        title={t("doc.outlineTitle")}
        count={activeDoc.requirements.length}
        meta={scenariosMeta}
      >
        {activeDoc.requirements.map((r) => (
          <div
            key={r.id}
            data-doc-outline-row={r.id}
            className="px-3.5 py-2.5 space-y-1 transition-colors hover:bg-surface-subtle/35"
          >
            <div className="text-[12.5px] font-medium text-foreground">
              <span className="mr-1.5 font-mono text-[10.5px] text-l2-fg">
                {r.id}
              </span>
              {r.title}
            </div>
            {r.scenarios.length > 0 && (
              <div className="text-[11.5px] text-muted-foreground">
                {r.scenarios.join(" · ")}
              </div>
            )}
          </div>
        ))}
      </DisclosureSection>
    );
  }

  return (
    <DisclosureSection
      data-doc-requirements="true"
      defaultOpen
      icon={<Layers className="size-3.5" />}
      title={t("doc.requirementsTitle")}
      count={activeDoc.requirements.length}
      meta={scenariosMeta}
    >
      {activeDoc.requirements.map((r) => (
        <article
          key={r.id}
          data-doc-requirement={r.id}
          className="px-3.5 py-3 space-y-2.5 transition-colors hover:bg-surface-subtle/25"
        >
          <div className="flex items-start gap-2">
            <Badge
              variant="outline"
              mono
              className="shrink-0 border-l2-border bg-l2-bg/60 text-l2-fg"
            >
              {r.id}
            </Badge>
            <h3 className="text-[13.5px] font-semibold leading-snug text-foreground">
              {r.title}
            </h3>
          </div>
          {r.scenarios.length > 0 && (
            <ul className="space-y-1.5">
              {r.scenarios.map((sc, sIdx) => (
                <li
                  key={sIdx}
                  data-doc-scenario={`${r.id}-${sIdx + 1}`}
                  className="rounded-lg bg-surface-subtle/40 px-2.5 py-1.5 text-[12.5px] leading-relaxed text-foreground-secondary"
                >
                  <span className="mr-1.5 font-mono text-[10.5px] text-muted-foreground">
                    S{sIdx + 1}
                  </span>
                  {sc}
                </li>
              ))}
            </ul>
          )}
        </article>
      ))}
    </DisclosureSection>
  );
}

export function DocSections({ activeDoc }: { activeDoc: KnowledgeDoc }) {
  return (
    <>
      {activeDoc.sections && activeDoc.sections.length > 0 && (
        <div className="border-t border-border-subtle pt-4 space-y-4">
          {activeDoc.sections.map((sec) => {
            const bodyStartsWithHeading = /^\s*#/.test(sec.body);
            return (
              <section key={sec.heading} className="space-y-1.5">
                {sec.heading && !bodyStartsWithHeading && (
                  <h3 className="text-[13.5px] font-semibold text-foreground">
                    {sec.heading}
                  </h3>
                )}
                <MarkdownProse content={sec.body} />
              </section>
            );
          })}
        </div>
      )}
    </>
  );
}

export function DocRelatedScope({
  passport,
  onOpenC4Node,
  handleOpenCapability,
}: {
  passport: DocPassport;
  onOpenC4Node?: (nodeId: string) => void;
  handleOpenCapability: (slug: string) => void;
}) {
  const t = useT();
  const total = passport.c4Ids.length + passport.capabilities.length;
  if (total === 0) return null;

  return (
    <DisclosureSection
      data-doc-affected="true"
      defaultOpen
      icon={<Box className="size-3.5" />}
      title={t("sheet.planAffectedLabel")}
      count={total}
    >
      {passport.c4Ids.map((id) => (
        <button
          key={`c4-${id}`}
          type="button"
          data-flow-link={`c4:${id}`}
          data-doc-affected-row={`c4:${id}`}
          onClick={() => onOpenC4Node?.(id)}
          className="group flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
        >
          <span className="flex min-w-0 items-center gap-2">
            <Box className="size-3.5 shrink-0 text-c4-fg" />
            <span className="truncate font-mono text-[12px] font-medium text-foreground group-hover:text-c4-fg transition-colors">
              C4 · {id}
            </span>
          </span>
          <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-[10.5px] text-muted-foreground">
            <span>C4</span>
            <ArrowUpRight className="size-3 opacity-60 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:opacity-100" />
          </span>
        </button>
      ))}
      {passport.capabilities.map((slug) => (
        <button
          key={`cap-${slug}`}
          type="button"
          data-flow-link={`doc:openspec/specs/${slug}`}
          data-doc-affected-row={`spec:${slug}`}
          onClick={() => handleOpenCapability(slug)}
          className="group flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer"
        >
          <span className="flex min-w-0 items-center gap-2">
            <Layers className="size-3.5 shrink-0 text-l2-fg" />
            <span className="truncate font-mono text-[12px] font-medium text-foreground group-hover:text-l2-fg transition-colors">
              {slug}
            </span>
          </span>
          <span className="inline-flex shrink-0 items-center gap-1.5 font-mono text-[10.5px] text-muted-foreground">
            <span>OpenSpec</span>
            <ArrowUpRight className="size-3 opacity-60 transition-transform group-hover:translate-x-0.5 group-hover:-translate-y-0.5 group-hover:opacity-100" />
          </span>
        </button>
      ))}
    </DisclosureSection>
  );
}
