import { Bot, Lock, ShieldCheck, X } from "lucide-react";
import * as React from "react";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";

export type DiffContextPocketTab = "notes" | "advisor";

export interface DiffContextPocketLabels {
  pocketAriaLabel: string;
  tabsAriaLabel: string;
  notesTab: string;
  advisorTab: string;
  privateWallMarker: string;
  privateWallHint: string;
  advisorReadOnlyMarker: string;
  advisorReadOnlyHint: string;
  closeAction: string;
  notesEmpty: string;
  advisorEmpty: string;
}

export const DIFF_CONTEXT_POCKET_LABELS: Partial<Record<Locale, DiffContextPocketLabels>> = {
  en: {
    pocketAriaLabel: "Diff review context pocket",
    tabsAriaLabel: "Context pocket sections",
    notesTab: "Team notes",
    advisorTab: "Advisor",
    privateWallMarker: "Private · team only",
    privateWallHint: "Visible only to project operators and maintainers; never sent to agents unless explicitly promoted.",
    advisorReadOnlyMarker: "Read-only · no private notes",
    advisorReadOnlyHint: "Ephemeral advisor grounded on verified server facts; private team notes are excluded.",
    closeAction: "Close context pocket",
    notesEmpty: "No team notes attached.",
    advisorEmpty: "No advisor session attached.",
  },
  ru: {
    pocketAriaLabel: "Боковой карман контекста ревью",
    tabsAriaLabel: "Разделы бокового кармана",
    notesTab: "Заметки команды",
    advisorTab: "Советник",
    privateWallMarker: "Приватно · только команда",
    privateWallHint: "Видны только операторам и мейнтейнерам; скрыты от агентов до явной отправки.",
    advisorReadOnlyMarker: "Только чтение · без приватных заметок",
    advisorReadOnlyHint: "Эфемерный советник опирается на проверенные факты сервера; приватные заметки команды изолированы.",
    closeAction: "Закрыть боковой карман",
    notesEmpty: "Заметки команды не подключены.",
    advisorEmpty: "Советник не подключён.",
  },
};

export function getDiffContextPocketLabels(locale: Locale): DiffContextPocketLabels {
  return DIFF_CONTEXT_POCKET_LABELS[locale] ?? DIFF_CONTEXT_POCKET_LABELS.en!;
}

export interface DiffContextPocketProps {
  open?: boolean;
  defaultOpen?: boolean;
  onOpenChange?: (open: boolean) => void;
  activeTab?: DiffContextPocketTab;
  defaultTab?: DiffContextPocketTab;
  onTabChange?: (tab: DiffContextPocketTab) => void;
  notesCount?: number;
  advisorCount?: number;
  notesContent?: React.ReactNode;
  advisorContent?: React.ReactNode;
  locale?: Locale;
  className?: string;
}

function PocketTabHeader({
  currentTab,
  notesCount,
  advisorCount,
  labels,
  onSelectTab,
  onClose,
}: {
  currentTab: DiffContextPocketTab;
  notesCount: number;
  advisorCount: number;
  labels: DiffContextPocketLabels;
  onSelectTab: (tab: DiffContextPocketTab) => void;
  onClose: () => void;
}) {
  return (
    <div className="shrink-0 flex items-center justify-between gap-2 border-b border-border-subtle px-3 py-1.5">
      <div
        role="tablist"
        aria-label={labels.tabsAriaLabel}
        className="flex min-w-0 items-center gap-1"
      >
        <button
          type="button"
          role="tab"
          aria-selected={currentTab === "notes"}
          data-pocket-tab-trigger="notes"
          onClick={() => onSelectTab("notes")}
          className={cn(
            "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-[11.5px] font-medium transition-colors cursor-pointer outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            currentTab === "notes"
              ? "border-border-strong bg-surface text-foreground"
              : "border-transparent bg-transparent text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
          )}
        >
          <Lock className="size-3 shrink-0 text-info-fg" aria-hidden="true" />
          <span className="truncate">{labels.notesTab}</span>
          {notesCount > 0 && (
            <span
              data-pocket-notes-count={notesCount}
              className="rounded bg-surface-subtle px-1 font-mono text-[10px] tabular-nums text-foreground-secondary"
            >
              {notesCount}
            </span>
          )}
        </button>

        <button
          type="button"
          role="tab"
          aria-selected={currentTab === "advisor"}
          data-pocket-tab-trigger="advisor"
          onClick={() => onSelectTab("advisor")}
          className={cn(
            "inline-flex h-6 items-center gap-1.5 rounded-md border px-2 text-[11.5px] font-medium transition-colors cursor-pointer outline-none",
            "focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            currentTab === "advisor"
              ? "border-l2-border bg-l2-bg/60 text-l2-fg"
              : "border-transparent bg-transparent text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
          )}
        >
          <Bot className="size-3 shrink-0 text-l2-fg" aria-hidden="true" />
          <span className="truncate">{labels.advisorTab}</span>
          {advisorCount > 0 && (
            <span
              data-pocket-advisor-count={advisorCount}
              className="rounded bg-l2-bg px-1 font-mono text-[10px] tabular-nums text-l2-fg"
            >
              {advisorCount}
            </span>
          )}
        </button>
      </div>

      <button
        type="button"
        data-pocket-close="true"
        aria-label={labels.closeAction}
        title={labels.closeAction}
        onClick={onClose}
        className="inline-flex size-6 shrink-0 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-surface-subtle hover:text-foreground cursor-pointer outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]"
      >
        <X className="size-3.5" aria-hidden="true" />
      </button>
    </div>
  );
}

function PocketBoundaryMarker({
  currentTab,
  labels,
}: {
  currentTab: DiffContextPocketTab;
  labels: DiffContextPocketLabels;
}) {
  if (currentTab === "notes") {
    return (
      <div
        data-ifc-private-wall="true"
        title={labels.privateWallHint}
        className="shrink-0 flex items-center gap-1.5 border-b border-border-subtle bg-surface-subtle/40 px-3 py-1.5 text-[11px] text-foreground-secondary"
      >
        <Lock className="size-3 shrink-0 text-info-fg" aria-hidden="true" />
        <span className="font-medium text-foreground">{labels.privateWallMarker}</span>
      </div>
    );
  }
  return (
    <div
      data-advisor-readonly="true"
      title={labels.advisorReadOnlyHint}
      className="shrink-0 flex items-center gap-1.5 border-b border-l2-border/60 bg-l2-bg/25 px-3 py-1.5 text-[11px] text-l2-fg"
    >
      <ShieldCheck className="size-3 shrink-0" aria-hidden="true" />
      <span className="font-medium">{labels.advisorReadOnlyMarker}</span>
    </div>
  );
}

export function DiffContextPocket({
  open: openProp,
  defaultOpen = false,
  onOpenChange,
  activeTab: activeTabProp,
  defaultTab = "notes",
  onTabChange,
  notesCount = 0,
  advisorCount = 0,
  notesContent,
  advisorContent,
  locale: localeProp,
  className,
}: DiffContextPocketProps) {
  const [ctxLocale] = useLocale();
  const labels = getDiffContextPocketLabels(localeProp ?? ctxLocale);
  const [uncontrolledOpen, setUncontrolledOpen] = React.useState(defaultOpen);
  const [uncontrolledTab, setUncontrolledTab] = React.useState<DiffContextPocketTab>(defaultTab);

  const isOpen = openProp !== undefined ? openProp : uncontrolledOpen;
  const currentTab = activeTabProp !== undefined ? activeTabProp : uncontrolledTab;

  const setOpen = React.useCallback(
    (next: boolean) => {
      if (openProp === undefined) setUncontrolledOpen(next);
      onOpenChange?.(next);
    },
    [openProp, onOpenChange],
  );

  const setTab = React.useCallback(
    (next: DiffContextPocketTab) => {
      if (activeTabProp === undefined) setUncontrolledTab(next);
      onTabChange?.(next);
    },
    [activeTabProp, onTabChange],
  );

  React.useEffect(() => {
    if (!isOpen) return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.key !== "Escape") return;
      event.preventDefault();
      setOpen(false);
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [isOpen, setOpen]);

  if (!isOpen) {
    return (
      <aside
        data-diff-context-pocket="true"
        data-pocket-open="false"
        data-pocket-tab={currentTab}
        aria-hidden="true"
        hidden
        className="hidden"
      />
    );
  }

  return (
    <aside
      aria-label={labels.pocketAriaLabel}
      data-diff-context-pocket="true"
      data-pocket-open="true"
      data-pocket-tab={currentTab}
      className={cn(
        "flex h-full min-h-0 w-full shrink-0 flex-col overflow-hidden border-l border-border-subtle bg-surface sm:w-[360px] lg:w-[400px]",
        currentTab === "advisor" && "border-l-2 border-l-l2-bar",
        className,
      )}
    >
      <PocketTabHeader
        currentTab={currentTab}
        notesCount={Math.max(0, Math.floor(notesCount))}
        advisorCount={Math.max(0, Math.floor(advisorCount))}
        labels={labels}
        onSelectTab={setTab}
        onClose={() => setOpen(false)}
      />

      <PocketBoundaryMarker currentTab={currentTab} labels={labels} />

      <div
        role="tabpanel"
        data-pocket-panel={currentTab}
        className="flex-1 min-h-0 overflow-y-auto px-3 py-2.5"
      >
        {currentTab === "notes"
          ? (notesContent ?? <p className="text-xs text-muted-foreground">{labels.notesEmpty}</p>)
          : (advisorContent ?? <p className="text-xs text-muted-foreground">{labels.advisorEmpty}</p>)}
      </div>
    </aside>
  );
}
