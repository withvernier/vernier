import * as React from "react";
import {
  Calendar, ExternalLink, Pin, PinOff, Plus, RefreshCw, Search, ShieldCheck, Sparkles, X,
} from "lucide-react";
import { toast } from "sonner";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card } from "@/components/ui/card";
import { Input } from "@/components/ui/input";
import { MarkdownProse } from "@/components/ui/markdown";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { cn } from "@/lib/cn";
import {
  createCoordinatorJournalNote,
  extractJournalFactChips,
  extractJournalRefs,
  fetchCoordinatorJournal,
  filterJournalEntries,
  getJournalKindMeta,
  groupJournalEntriesByDate,
  toggleCoordinatorJournalPin,
  triggerCoordinatorJournalDigest,
  type CoordinatorJournalDigestRequest,
  type CoordinatorJournalEntry,
  type CoordinatorJournalKind,
  type CoordinatorJournalListResponse,
  type CoordinatorJournalNoteRequest,
  type JournalDayGroup,
} from "./coordinator-journal-api";

export {
  createCoordinatorJournalNote,
  extractJournalFactChips,
  extractJournalRefs,
  fetchCoordinatorJournal,
  filterJournalEntries,
  getJournalKindMeta,
  groupJournalEntriesByDate,
  toggleCoordinatorJournalPin,
  triggerCoordinatorJournalDigest,
  type CoordinatorJournalDigestRequest,
  type CoordinatorJournalEntry,
  type CoordinatorJournalKind,
  type CoordinatorJournalListResponse,
  type CoordinatorJournalNoteRequest,
  type JournalDayGroup,
};

export interface CoordinatorJournalPanelViewProps {
  entries: CoordinatorJournalEntry[];
  enabled: boolean;
  loading?: boolean;
  error?: string | null;
  busyAction?: string | null;
  initialPinnedOnly?: boolean;
  initialSearchQuery?: string;
  initialFormOpen?: boolean;
  onCreateNote?: (req: CoordinatorJournalNoteRequest) => Promise<unknown> | void;
  onTogglePin?: (entry: CoordinatorJournalEntry, pinned: boolean) => Promise<unknown> | void;
  onTriggerDigest?: (req?: CoordinatorJournalDigestRequest) => Promise<unknown> | void;
  onRefresh?: () => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}

export interface CoordinatorJournalPanelProps extends Omit<CoordinatorJournalPanelViewProps, "entries"> {
  entries?: CoordinatorJournalEntry[];
}

const TASK_KEY_RE = /^[A-Z][A-Z0-9]+-\d+$/;

function formatEntryTime(iso?: string): string {
  if (!iso) return "";
  const t = iso.indexOf("T");
  return t >= 0 && iso.length >= t + 6 ? iso.slice(t + 1, t + 6) : iso;
}

function JournalNoteForm({
  disabled, submitting, onSubmit, onCancel,
}: {
  disabled: boolean; submitting: boolean;
  onSubmit: (req: CoordinatorJournalNoteRequest) => Promise<unknown> | void;
  onCancel?: () => void;
}) {
  const [title, setTitle] = React.useState("");
  const [body, setBody] = React.useState("");
  const [pinned, setPinned] = React.useState(false);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const trimmedBody = body.trim();
    if (!trimmedBody || disabled || submitting) return;
    await onSubmit({ kind: "operator_note", title: title.trim() || undefined, body_markdown: trimmedBody, pinned });
    setTitle("");
    setBody("");
    setPinned(false);
    onCancel?.();
  };

  return (
    <Card className="rounded-xl bg-surface p-3.5 coss-panel" data-journal-note-form="true">
      <form onSubmit={(e) => void handleSubmit(e)} className="space-y-2.5">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <span className="text-[12px] font-semibold text-foreground">Заметка оператора (operator_note)</span>
            <Badge variant="outline" mono className="text-[10px]">
              <ShieldCheck className="size-2.5" />public · IFC
            </Badge>
          </div>
          {onCancel && (
            <Button type="button" variant="ghost" size="icon-sm" aria-label="Скрыть форму заметки" onClick={onCancel} className="size-6">
              <X className="size-3.5" />
            </Button>
          )}
        </div>
        <Input
          type="text" value={title} onChange={(e) => setTitle(e.target.value)}
          disabled={disabled || submitting} placeholder="Заголовок заметки (необязательно)"
          aria-label="Заголовок заметки оператора" data-journal-note-title="true" className="h-8 text-[12px]"
        />
        <textarea
          rows={2} value={body} onChange={(e) => setBody(e.target.value)}
          disabled={disabled || submitting}
          placeholder="Зафиксируйте наблюдение, решение или урок для будущих смен Шеф-Координатора…"
          aria-label="Текст заметки оператора" data-journal-note-body="true"
          className="w-full resize-y rounded-xl border border-border-subtle bg-surface px-3 py-2 text-[12.5px] text-foreground placeholder:text-muted-foreground outline-none focus:border-border-strong"
        />
        <div className="flex flex-wrap items-center justify-between gap-2">
          <label className="inline-flex items-center gap-1.5 text-[11.5px] text-muted-foreground cursor-pointer select-none">
            <input
              type="checkbox" checked={pinned} onChange={(e) => setPinned(e.target.checked)}
              disabled={disabled || submitting} data-journal-note-pin="true"
              className="size-3.5 rounded border-border accent-info-fg"
            />
            Закрепить как урок для будущих сессий
          </label>
          <Button
            type="submit" size="xs" variant="primary"
            disabled={disabled || submitting || !body.trim()} data-journal-note-submit="true"
          >
            <Plus className="size-3" />{submitting ? "Сохранение…" : "Добавить заметку"}
          </Button>
        </div>
      </form>
    </Card>
  );
}

function JournalEntryCard({
  entry, disabled, pinning, onTogglePin, onOpenTask,
}: {
  entry: CoordinatorJournalEntry; disabled: boolean; pinning: boolean;
  onTogglePin?: (entry: CoordinatorJournalEntry, pinned: boolean) => Promise<unknown> | void;
  onOpenTask?: (taskKey: string) => void;
}) {
  const kindMeta = getJournalKindMeta(entry.kind);
  const refs = extractJournalRefs(entry.refs_json);
  const facts = extractJournalFactChips(entry.facts_json);
  const timeStr = formatEntryTime(entry.created_at);

  return (
    <Card
      data-journal-entry={entry.id} data-journal-kind={entry.kind}
      data-journal-pinned={entry.pinned ? "true" : "false"}
      className={cn("rounded-2xl bg-surface/92 p-3.5 space-y-2.5", entry.pinned && "border-info-border/80 bg-info-bg/15")}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <Badge variant={kindMeta.variant}>{kindMeta.label}</Badge>
            {entry.pinned && (
              <Badge variant="info" className="text-[10px]" data-journal-pinned-badge="true">
                <Pin className="size-2.5" />Урок
              </Badge>
            )}
            {entry.skill_sha && (
              <Badge variant="outline" mono className="text-[10px]">skill:{entry.skill_sha.slice(0, 7)}</Badge>
            )}
            {timeStr && <span className="font-mono text-[10.5px] text-muted-foreground">{timeStr}</span>}
          </div>
          {entry.title && <h4 className="text-[13px] font-semibold leading-snug text-foreground">{entry.title}</h4>}
        </div>
        {onTogglePin && (
          <Button
            type="button" variant={entry.pinned ? "secondary" : "ghost"} size="xs"
            disabled={disabled || pinning} aria-pressed={entry.pinned}
            aria-label={entry.pinned ? "Открепить запись" : "Закрепить запись как урок"}
            data-journal-pin-toggle={entry.id} onClick={() => void onTogglePin(entry, !entry.pinned)}
            className="shrink-0"
          >
            {entry.pinned ? <PinOff className="size-3" /> : <Pin className="size-3" />}
            {entry.pinned ? "Открепить" : "Закрепить"}
          </Button>
        )}
      </div>

      <div className="text-[12.5px] leading-relaxed text-foreground">
        <MarkdownProse content={entry.body_markdown} className="text-[12.5px] leading-relaxed" />
      </div>

      {(facts.length > 0 || refs.length > 0) && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5">
          {facts.map((fact) => (
            <Badge key={fact.label} variant="outline" mono className="text-[10px]">
              {fact.label}: {fact.value}
            </Badge>
          ))}
          {refs.map((ref) =>
            TASK_KEY_RE.test(ref) && onOpenTask ? (
              <button
                key={ref} type="button" data-journal-ref={ref} onClick={() => onOpenTask(ref)}
                className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface-subtle/60 px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-foreground hover:border-border hover:underline cursor-pointer"
              >
                {ref}<ExternalLink className="size-2.5 text-muted-foreground" />
              </button>
            ) : (
              <Badge key={ref} variant="neutral" mono className="text-[10px]" data-journal-ref={ref}>{ref}</Badge>
            ),
          )}
        </div>
      )}
    </Card>
  );
}

function JournalToolbar({
  totalCount, pinnedCount, pinnedOnly, searchQuery, formOpen, canCreate, enabled, loading, busyAction,
  onSetPinnedOnly, onChangeSearch, onToggleForm, onTriggerDigest, onRefresh,
}: {
  totalCount: number; pinnedCount: number; pinnedOnly: boolean; searchQuery: string;
  formOpen: boolean; canCreate: boolean; enabled: boolean; loading: boolean; busyAction: string | null;
  onSetPinnedOnly: (next: boolean) => void; onChangeSearch: (q: string) => void;
  onToggleForm: () => void;
  onTriggerDigest?: (req?: CoordinatorJournalDigestRequest) => Promise<unknown> | void;
  onRefresh?: () => Promise<unknown> | void;
}) {
  const isBusy = Boolean(busyAction);
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
      <div className="flex flex-wrap items-center gap-2">
        <SegmentedTrack role="tablist" aria-label="Фильтр дневника">
          <SegmentedItem active={!pinnedOnly} role="tab" aria-selected={!pinnedOnly} onClick={() => onSetPinnedOnly(false)}>
            Все
            <span className="font-mono text-[10px] text-muted-foreground">{totalCount}</span>
          </SegmentedItem>
          <SegmentedItem active={pinnedOnly} role="tab" aria-selected={pinnedOnly} data-journal-filter-pinned="true" onClick={() => onSetPinnedOnly(true)}>
            <Pin className="size-2.5" />
            Закреплённые уроки
            <span className="font-mono text-[10px] text-muted-foreground">{pinnedCount}</span>
          </SegmentedItem>
        </SegmentedTrack>
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-2.5 size-3 text-muted-foreground" />
          <Input
            type="search" value={searchQuery} onChange={(e) => onChangeSearch(e.target.value)}
            placeholder="Поиск по дневнику…" aria-label="Поиск по дневнику"
            data-journal-search="true" className="h-7 w-44 rounded-lg pl-7 text-[11.5px]"
          />
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-1.5">
        {onTriggerDigest && (
          <Button
            type="button" size="xs" variant="outline" disabled={!enabled || isBusy}
            data-journal-digest-btn="true" onClick={() => void onTriggerDigest({ kind: "daily_digest" })}
          >
            <Sparkles className={cn("size-3", busyAction === "journal-digest" && "animate-pulse")} />
            {busyAction === "journal-digest" ? "Итог дня…" : "Подвести итог дня"}
          </Button>
        )}
        {onRefresh && (
          <Button
            type="button" size="icon-sm" variant="ghost" disabled={!enabled || loading}
            aria-label="Обновить дневник" data-journal-refresh-btn="true" onClick={() => void onRefresh()}
          >
            <RefreshCw className={cn("size-3", loading && "animate-spin")} />
          </Button>
        )}
        {canCreate && (
          <Button
            type="button" size="xs" variant={formOpen ? "secondary" : "primary"}
            disabled={!enabled || isBusy} data-journal-note-toggle="true" aria-expanded={formOpen}
            onClick={onToggleForm}
          >
            <Plus className="size-3" />
            Заметка
          </Button>
        )}
      </div>
    </div>
  );
}

export function CoordinatorJournalPanelView({
  entries, enabled, loading = false, error = null, busyAction = null,
  initialPinnedOnly = false, initialSearchQuery = "", initialFormOpen = false,
  onCreateNote, onTogglePin, onTriggerDigest, onRefresh, onOpenTask,
}: CoordinatorJournalPanelViewProps) {
  const [pinnedOnly, setPinnedOnly] = React.useState(initialPinnedOnly);
  const [searchQuery, setSearchQuery] = React.useState(initialSearchQuery);
  const [formOpen, setFormOpen] = React.useState(initialFormOpen);

  const pinnedCount = React.useMemo(() => entries.filter((e) => e.pinned).length, [entries]);
  const filtered = React.useMemo(
    () => filterJournalEntries(entries, { pinnedOnly, searchQuery }),
    [entries, pinnedOnly, searchQuery],
  );
  const groups = React.useMemo(() => groupJournalEntriesByDate(filtered), [filtered]);
  const isBusy = Boolean(busyAction);

  return (
    <div className="space-y-3 pb-6" data-coordinator-journal="true">
      <JournalToolbar
        totalCount={entries.length} pinnedCount={pinnedCount} pinnedOnly={pinnedOnly}
        searchQuery={searchQuery} formOpen={formOpen} canCreate={Boolean(onCreateNote)}
        enabled={enabled} loading={loading} busyAction={busyAction}
        onSetPinnedOnly={setPinnedOnly} onChangeSearch={setSearchQuery}
        onToggleForm={() => setFormOpen((v) => !v)}
        onTriggerDigest={onTriggerDigest} onRefresh={onRefresh}
      />
      {error && (
        <div role="alert" data-journal-error="true" className="rounded-xl border border-danger-border bg-danger-bg/75 px-3.5 py-2 text-[12px] text-danger-fg">
          {error}
        </div>
      )}
      {onCreateNote && (
        <SmoothCollapse open={formOpen}>
          {formOpen && (
            <JournalNoteForm
              disabled={!enabled || isBusy}
              submitting={busyAction === "journal-note"}
              onSubmit={onCreateNote}
              onCancel={() => setFormOpen(false)}
            />
          )}
        </SmoothCollapse>
      )}
      {!enabled && entries.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-border bg-surface/75 px-5 py-8 text-center text-[12.5px] text-muted-foreground">
          Дневник Координатора доступен в Live-режиме при подключении к локальному серверу vrn-desk.
        </div>
      ) : loading && entries.length === 0 ? (
        <div className="rounded-2xl border border-dashed border-border bg-surface/75 px-5 py-8 text-center text-[12.5px] text-muted-foreground">
          Загрузка записей дневника…
        </div>
      ) : groups.length === 0 ? (
        <div data-journal-empty="true" className="rounded-2xl border border-dashed border-border bg-surface/75 px-5 py-8 text-center text-[12.5px] text-muted-foreground">
          {pinnedOnly
            ? "Закреплённых уроков пока нет. Закрепите важную запись, чтобы Шеф-Координатор учитывал её в будущих сессиях."
            : "Записей в дневнике пока нет. Добавьте заметку оператора или нажмите «Подвести итог дня»."}
        </div>
      ) : (
        <div className="space-y-4">
          {groups.map((group) => (
            <section key={group.date} data-journal-day-group={group.date} className="space-y-2">
              <div className="flex items-center gap-2 px-1">
                <Calendar className="size-3.5 text-muted-foreground" />
                <h3 className="font-mono text-[11.5px] font-semibold tracking-tight text-muted-foreground">{group.date}</h3>
                <Badge variant="outline" mono className="h-4 px-1 py-0 text-[10px]">{group.entries.length}</Badge>
              </div>
              <div className="space-y-2">
                {group.entries.map((entry) => (
                  <JournalEntryCard
                    key={entry.id} entry={entry} disabled={!enabled || isBusy}
                    pinning={busyAction === `journal-pin-${entry.id}`}
                    onTogglePin={onTogglePin} onOpenTask={onOpenTask}
                  />
                ))}
              </div>
            </section>
          ))}
        </div>
      )}
    </div>
  );
}

export function CoordinatorJournalPanel({
  entries: controlledEntries, enabled, loading: controlledLoading, error: controlledError,
  busyAction: externalBusyAction, initialPinnedOnly, initialSearchQuery,
  onCreateNote, onTogglePin, onTriggerDigest, onRefresh, onOpenTask,
}: CoordinatorJournalPanelProps) {
  const isControlled = controlledEntries !== undefined;
  const [localEntries, setLocalEntries] = React.useState<CoordinatorJournalEntry[]>([]);
  const [localLoading, setLocalLoading] = React.useState(false);
  const [localError, setLocalError] = React.useState<string | null>(null);
  const [localBusy, setLocalBusy] = React.useState<string | null>(null);

  const loadJournal = React.useCallback(async () => {
    if (!enabled) return;
    setLocalLoading(true);
    setLocalError(null);
    try {
      setLocalEntries(await fetchCoordinatorJournal({ limit: 100 }));
    } catch (err) {
      setLocalError(err instanceof Error ? err.message : "Не удалось загрузить дневник");
    } finally {
      setLocalLoading(false);
    }
  }, [enabled]);

  React.useEffect(() => {
    if (!isControlled && enabled) void loadJournal();
  }, [isControlled, enabled, loadJournal]);

  const handleCreateNote = React.useCallback(async (req: CoordinatorJournalNoteRequest) => {
    if (onCreateNote) return onCreateNote(req);
    setLocalBusy("journal-note");
    try {
      const created = await createCoordinatorJournalNote(req);
      setLocalEntries((prev) => [created, ...prev.filter((e) => e.id !== created.id)]);
      toast.success("Заметка добавлена в дневник");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не удалось сохранить заметку");
    } finally {
      setLocalBusy(null);
    }
  }, [onCreateNote]);

  const handleTogglePin = React.useCallback(async (entry: CoordinatorJournalEntry, pinned: boolean) => {
    if (onTogglePin) return onTogglePin(entry, pinned);
    setLocalBusy(`journal-pin-${entry.id}`);
    try {
      const updated = await toggleCoordinatorJournalPin(entry.id, pinned);
      setLocalEntries((prev) => prev.map((e) => (e.id === entry.id ? { ...e, ...updated, pinned } : e)));
      toast.success(pinned ? "Запись закреплена как урок" : "Запись откреплена");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не удалось обновить закрепление");
    } finally {
      setLocalBusy(null);
    }
  }, [onTogglePin]);

  const handleTriggerDigest = React.useCallback(async (req?: CoordinatorJournalDigestRequest) => {
    if (onTriggerDigest) return onTriggerDigest(req);
    setLocalBusy("journal-digest");
    try {
      const created = await triggerCoordinatorJournalDigest(req);
      setLocalEntries((prev) => [created, ...prev.filter((e) => e.id !== created.id)]);
      toast.success("Итог дня сформирован");
    } catch (err) {
      toast.error(err instanceof Error ? err.message : "Не удалось сформировать итог дня");
    } finally {
      setLocalBusy(null);
    }
  }, [onTriggerDigest]);

  return (
    <CoordinatorJournalPanelView
      entries={isControlled ? controlledEntries : localEntries}
      enabled={enabled}
      loading={controlledLoading ?? localLoading}
      error={controlledError ?? localError}
      busyAction={externalBusyAction || localBusy}
      initialPinnedOnly={initialPinnedOnly}
      initialSearchQuery={initialSearchQuery}
      onCreateNote={handleCreateNote}
      onTogglePin={handleTogglePin}
      onTriggerDigest={handleTriggerDigest}
      onRefresh={onRefresh ?? loadJournal}
      onOpenTask={onOpenTask}
    />
  );
}
