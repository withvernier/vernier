import {
  BookOpen,
  Box,
  Clock,
  Layers,
  PanelLeftClose,
  ShieldAlert,
  X,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input, Textarea } from "@/components/ui/input";
import { MarkdownProse } from "@/components/ui/markdown";
import { Tooltip } from "@/components/ui/tooltip";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { type RealityGraph } from "@/lib/reality-graph";
import { cn } from "@/lib/cn";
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
  return (
    <>
      {activeDoc.requirements &&
        activeDoc.requirements.length > 0 &&
        (activeDoc.sections && activeDoc.sections.length > 0 ? (
          <details className="rounded-xl border border-border bg-surface-subtle/35 px-4 py-2.5 text-[12.5px]">
            <summary className="flex items-center justify-between cursor-pointer select-none font-medium text-foreground">
              <span>
                Оглавление · Требований {activeDoc.requirements.length} ·
                Сценариев{" "}
                {activeDoc.requirements.reduce(
                  (s, r) => s + r.scenarios.length,
                  0,
                )}
              </span>
              <span className="text-[11px] text-muted-foreground">
                развернуть
              </span>
            </summary>
            <div className="mt-2.5 space-y-2 border-t border-border-subtle pt-2.5">
              {activeDoc.requirements.map((r) => (
                <div
                  key={r.id}
                  className="rounded-lg border border-border-subtle bg-surface px-3 py-2 space-y-1"
                >
                  <div className="font-medium text-foreground">
                    <span className="mr-1.5 font-mono text-[10.5px] text-l2-fg">
                      {r.id}
                    </span>
                    {r.title}
                  </div>
                  <div className="text-[11.5px] text-muted-foreground">
                    {r.scenarios.join(" · ")}
                  </div>
                </div>
              ))}
            </div>
          </details>
        ) : (
          <div className="space-y-3">
            <div className="flex items-center justify-between text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground/85">
              <span>Требования OpenSpec ({activeDoc.requirements.length})</span>
              <span className="font-mono">
                Сценариев:{" "}
                {activeDoc.requirements.reduce(
                  (s, r) => s + r.scenarios.length,
                  0,
                )}
              </span>
            </div>
            {activeDoc.requirements.map((r) => (
              <article
                key={r.id}
                className="rounded-xl border border-border bg-surface p-4 coss-panel space-y-3"
              >
                <div className="flex items-start gap-2">
                  <Badge
                    variant="outline"
                    mono
                    className="shrink-0 border-l2-border bg-l2-bg/60 text-l2-fg"
                  >
                    {r.id}
                  </Badge>
                  <h3 className="text-[14px] font-semibold leading-snug text-foreground">
                    {r.title}
                  </h3>
                </div>
                <div className="space-y-2">
                  {r.scenarios.map((sc, sIdx) => (
                    <div
                      key={sIdx}
                      className="rounded-xl border border-border-subtle bg-surface-subtle/45 px-3 py-2 text-[12.5px] leading-relaxed text-foreground-secondary"
                    >
                      <span className="mr-1.5 font-mono text-[10.5px] text-muted-foreground">
                        S{sIdx + 1}
                      </span>
                      {sc}
                    </div>
                  ))}
                </div>
              </article>
            ))}
          </div>
        ))}
    </>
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
  return (
    <>
      {(passport.c4Ids.length > 0 || passport.capabilities.length > 0) && (
        <footer className="flex flex-wrap items-center gap-1.5 border-t border-border-subtle pt-3">
          <span className="mr-1 text-[10.5px] font-medium uppercase tracking-wider text-muted-foreground">
            Затрагивает
          </span>
          {passport.c4Ids.map((id) => (
            <button
              key={`c4-${id}`}
              type="button"
              data-flow-link={`c4:${id}`}
              onClick={() => onOpenC4Node?.(id)}
              className="inline-flex items-center gap-1 rounded-lg border border-c4-border/75 bg-c4-bg/45 px-2 py-0.5 font-mono text-[10.5px] font-medium text-c4-fg hover:bg-c4-bg transition-colors cursor-pointer"
            >
              <Box className="size-2.5" />
              <span>C4 · {id}</span>
            </button>
          ))}
          {passport.capabilities.map((slug) => (
            <button
              key={`cap-${slug}`}
              type="button"
              data-flow-link={`doc:openspec/specs/${slug}`}
              onClick={() => handleOpenCapability(slug)}
              className="inline-flex items-center gap-1 rounded-lg border border-l2-border/75 bg-l2-bg/40 px-2 py-0.5 font-mono text-[10.5px] font-medium text-l2-fg hover:bg-l2-bg/80 transition-colors cursor-pointer"
            >
              <Layers className="size-2.5" />
              <span>{slug}</span>
            </button>
          ))}
        </footer>
      )}
    </>
  );
}
