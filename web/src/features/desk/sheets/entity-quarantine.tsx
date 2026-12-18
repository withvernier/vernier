import {
  AlertTriangle,
  ArrowRight,
  ArrowUpRight,
  ChevronDown,
  Link2,
  Plus,
  ShieldAlert,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";
import type { EntitySheetProps, EntitySheetState } from "./use-entity-sheet";

function SupersededBanner({
  supersededTarget,
  onOpenRelatedTask,
}: {
  supersededTarget: NonNullable<EntitySheetState["supersededTarget"]>;
  onOpenRelatedTask: EntitySheetProps["onOpenRelatedTask"];
}) {
  const t = useT();
  return (
    <div
      data-superseded-banner="true"
      className="flex flex-wrap items-center justify-between gap-2.5 rounded-xl border border-border bg-surface-subtle/60 px-3.5 py-2.5 text-[12px]"
    >
      <div className="flex items-center gap-2 min-w-0">
        <ArrowRight className="size-3.5 shrink-0 text-muted-foreground" />
        <span className="text-foreground-secondary">
          {t("sheet.supersededBy")}{" "}
          <span className="font-mono font-semibold text-foreground">
            {supersededTarget.code}
          </span>
          {supersededTarget.title ? ` — ${supersededTarget.title}` : ""}
        </span>
      </div>
      <Button
        variant="outline"
        size="xs"
        onClick={() => onOpenRelatedTask(supersededTarget.code)}
      >
        {t("today.openCode", { code: supersededTarget.code })}
        <ArrowUpRight className="size-3" />
      </Button>
    </div>
  );
}

export function EntityQuarantine({
  entity,
  isMutating,
  onOpenRelatedTask,
  quarantinePending,
  selectedLinkTask,
  setSelectedLinkTask,
  supersededTarget,
  isQuarantined,
  suggestedTaskTarget,
  activeOpenTasks,
  handleLinkSelectedTask,
  auditFindings,
  handleQuarantineClick,
}: Pick<EntitySheetProps, "entity" | "isMutating" | "onOpenRelatedTask"> &
  Pick<
    EntitySheetState,
    | "quarantinePending"
    | "selectedLinkTask"
    | "setSelectedLinkTask"
    | "supersededTarget"
    | "isQuarantined"
    | "suggestedTaskTarget"
    | "activeOpenTasks"
    | "handleLinkSelectedTask"
    | "auditFindings"
    | "handleQuarantineClick"
  >) {
  const t = useT();
  return (
    <>
      {supersededTarget && (
        <SupersededBanner
          supersededTarget={supersededTarget}
          onOpenRelatedTask={onOpenRelatedTask}
        />
      )}

      {/* Quarantine strip (ADR-0013 external untrusted / unlinked mail) */}
      {isQuarantined && (
        <section
          data-quarantine-banner="true"
          className="rounded-xl border border-warning-border/80 bg-warning-bg/30 px-3 py-2 space-y-1.5"
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex items-center gap-1.5 min-w-0">
              <ShieldAlert className="size-3.5 shrink-0 text-warning-fg" />
              <span className="text-[11.5px] font-semibold text-warning-fg">
                {t("sheet.quarantine")}
              </span>
              {entity.channelLabel && (
                <span className="inline-flex items-center rounded-full border border-warning-border/60 bg-surface/85 px-1.5 py-0 text-[10px] font-medium text-foreground-secondary">
                  {entity.channelLabel}
                </span>
              )}
            </div>

            <QuarantineActions
              isMutating={isMutating}
              quarantinePending={quarantinePending}
              selectedLinkTask={selectedLinkTask}
              setSelectedLinkTask={setSelectedLinkTask}
              suggestedTaskTarget={suggestedTaskTarget}
              activeOpenTasks={activeOpenTasks}
              handleLinkSelectedTask={handleLinkSelectedTask}
              handleQuarantineClick={handleQuarantineClick}
            />
          </div>

          {auditFindings.length > 0 && (
            <div
              data-quarantine-audit-findings="true"
              className="flex items-start gap-1.5 border-t border-warning-border/40 pt-1.5 text-[11.5px] leading-snug text-foreground-secondary"
            >
              <AlertTriangle className="mt-0.5 size-3 shrink-0 text-warning-fg" />
              <span className="min-w-0">{auditFindings.join(" · ")}</span>
            </div>
          )}
        </section>
      )}
    </>
  );
}

function QuarantineActions({
  isMutating,
  quarantinePending,
  selectedLinkTask,
  setSelectedLinkTask,
  suggestedTaskTarget,
  activeOpenTasks,
  handleLinkSelectedTask,
  handleQuarantineClick,
}: Pick<EntitySheetProps, "isMutating"> &
  Pick<
    EntitySheetState,
    | "quarantinePending"
    | "selectedLinkTask"
    | "setSelectedLinkTask"
    | "suggestedTaskTarget"
    | "activeOpenTasks"
    | "handleLinkSelectedTask"
    | "handleQuarantineClick"
  >) {
  const tr = useT();
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      {(activeOpenTasks.length > 0 || suggestedTaskTarget) && (
        <div className="flex flex-wrap items-center gap-1.5">
          <span className="relative inline-flex items-center">
            <select
              aria-label={tr("sheet.quarantineSelectTaskAria")}
              data-quarantine-task-picker="true"
              value={selectedLinkTask}
              disabled={isMutating || quarantinePending !== null}
              onChange={(e) => setSelectedLinkTask(e.target.value)}
              className="h-6 max-w-[200px] appearance-none rounded-lg border border-warning-border/70 bg-surface pl-2 pr-5 text-[11px] font-medium text-foreground outline-none transition-colors hover:border-border-strong focus:border-border-strong cursor-pointer disabled:cursor-not-allowed disabled:opacity-50"
            >
              <option value="">{tr("sheet.quarantineSelectPlaceholder")}</option>
              {suggestedTaskTarget &&
                !activeOpenTasks.some(
                  (t) =>
                    t.code.toUpperCase() ===
                    suggestedTaskTarget.label.toUpperCase(),
                ) && (
                  <option value={suggestedTaskTarget.label}>
                    {suggestedTaskTarget.label}
                    {suggestedTaskTarget.title
                      ? ` — ${suggestedTaskTarget.title.slice(0, 36)}`
                      : ""}
                  </option>
                )}
              {activeOpenTasks.map((t) => (
                <option key={t.code} value={t.code}>
                  {t.code} — {t.title.slice(0, 40)}
                </option>
              ))}
            </select>
            <ChevronDown className="pointer-events-none absolute right-1.5 size-3 text-muted-foreground" />
          </span>
          <Button
            variant={selectedLinkTask ? "secondary" : "outline"}
            size="xs"
            disabled={
              isMutating || quarantinePending !== null || !selectedLinkTask
            }
            onClick={() => void handleLinkSelectedTask()}
            className="h-6 px-2 text-[11px]"
          >
            <Link2 className="size-3" />
            {selectedLinkTask
              ? tr("sheet.quarantineLinkTo", { code: selectedLinkTask })
              : tr("sheet.quarantineLinkTask")}
          </Button>
        </div>
      )}
      <Button
        variant="outline"
        size="xs"
        disabled={isMutating || quarantinePending !== null}
        onClick={() => handleQuarantineClick("take")}
        className="h-6 px-2 text-[11px]"
      >
        <Plus className="size-3" />
        {tr("footer.createTask")}
      </Button>
      <Button
        variant="ghost"
        size="xs"
        disabled={isMutating || quarantinePending !== null}
        onClick={() => handleQuarantineClick("dismiss")}
        title={tr("sheet.quarantineDismissTitle")}
        aria-label={tr("sheet.quarantineDismissTitle")}
        className="h-6 px-2 text-[11px] text-warning-fg/85 hover:text-foreground"
      >
        {tr("footer.reject")}
      </Button>
    </div>
  );
}
