import { Plus, Search, X } from "lucide-react";
import * as React from "react";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { formatShortDate, formatTime, plural, t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { CoordinatorSessionView } from "./types";

const SUMMARY_PREFIX_RE = /^(?:last\s+turn|последний\s+ход)\s*:\s*/i;
const LEADING_MD_RE = /^(?:[#>*•\-–—]+\s*)+/;

export function formatSessionTurns(count: number): string {
  const safe = Number.isFinite(count) ? Math.max(0, Math.floor(count)) : 0;
  return plural(safe, {
    one: t("coordinator.chatTurnOne"),
    few: t("coordinator.chatTurnFew"),
    many: t("coordinator.chatTurnMany"),
    other: t("coordinator.chatTurnOther"),
  });
}

function cleanSingleLine(raw: string): string {
  return raw.replace(/\s+/g, " ").trim();
}

export function deriveSessionTitle(
  session: CoordinatorSessionView,
  promptBySessionId?: ReadonlyMap<number, string>,
): string {
  const prompt = promptBySessionId?.get(session.id);
  if (prompt) {
    const cleaned = cleanSingleLine(prompt);
    if (cleaned) return cleaned;
  }

  const rawSummary = session.compaction_summary?.trim();
  if (rawSummary) {
    const withoutPrefix = rawSummary.replace(SUMMARY_PREFIX_RE, "");
    const firstLine = withoutPrefix
      .split(/\r?\n/)
      .map((line) => cleanSingleLine(line).replace(LEADING_MD_RE, "").trim())
      .find(Boolean);
    if (firstLine) return firstLine;
  }

  return t("coordinator.chatSessionFallbackTitle", { id: session.id });
}

function sessionTimestamp(session: CoordinatorSessionView): string {
  return session.last_turn_at || session.updated_at || session.created_at || "";
}

function calendarDayKey(date: Date): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, "0");
  const d = String(date.getDate()).padStart(2, "0");
  return `${y}-${m}-${d}`;
}

function formatDayGroupLabel(date: Date, now: Date): string {
  const key = calendarDayKey(date);
  if (key === calendarDayKey(now)) return t("coordinator.chatDayToday");
  const yesterday = new Date(now.getFullYear(), now.getMonth(), now.getDate() - 1);
  if (key === calendarDayKey(yesterday)) return t("coordinator.chatDayYesterday");
  return formatShortDate(date);
}

interface SessionDayGroup {
  key: string;
  label: string;
  items: Array<{
    session: CoordinatorSessionView;
    title: string;
    timeLabel: string;
  }>;
}

function groupSessionsByDay(
  sessions: CoordinatorSessionView[],
  promptBySessionId?: ReadonlyMap<number, string>,
  now = new Date(),
): SessionDayGroup[] {
  const groups = new Map<string, SessionDayGroup>();
  for (const session of sessions) {
    const iso = sessionTimestamp(session);
    const parsed = iso ? new Date(iso) : null;
    const validDate = parsed && !Number.isNaN(parsed.getTime()) ? parsed : null;
    const key = validDate ? calendarDayKey(validDate) : "unknown";
    const label = validDate ? formatDayGroupLabel(validDate, now) : "";
    const timeLabel = validDate ? formatTime(validDate) : "";
    const title = deriveSessionTitle(session, promptBySessionId);

    let group = groups.get(key);
    if (!group) {
      group = { key, label, items: [] };
      groups.set(key, group);
    }
    group.items.push({ session, title, timeLabel });
  }
  return Array.from(groups.values());
}

export interface ChatSessionsRailProps {
  sessions: CoordinatorSessionView[];
  activeSessionId: number | null;
  selectedSessionId: number | null;
  sessionTitles?: ReadonlyMap<number, string>;
  onSelectSession: (id: number | null) => void;
  onNewSession?: () => void;
  newSessionDisabled?: boolean;
}

function SessionRailHeader({
  totalCount,
  showSearch,
  search,
  onSearchChange,
  onNewSession,
  newSessionDisabled,
}: {
  totalCount: number;
  showSearch: boolean;
  search: string;
  onSearchChange: (next: string) => void;
  onNewSession?: () => void;
  newSessionDisabled: boolean;
}) {
  const tr = useT();
  return (
    <div className="shrink-0 space-y-2 border-b border-border-subtle px-3 py-2.5">
      <div className="flex items-center justify-between gap-2">
        <div className="flex min-w-0 items-center gap-1.5">
          <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
            {tr("coordinator.chatSessionsTitle")}
          </span>
          <span className="inline-flex h-5 items-center rounded-md bg-surface-subtle px-1.5 font-mono text-[10px] font-medium text-muted-foreground tabular-nums">
            {totalCount}
          </span>
        </div>
        {onNewSession && (
          <Button
            type="button"
            variant="outline"
            size="xs"
            disabled={newSessionDisabled}
            aria-label={tr("coordinator.chatNewSession")}
            data-agent-chat-new-session="true"
            onClick={onNewSession}
            className="h-7 rounded-lg px-2 text-[11px]"
          >
            <Plus className="size-3" />
            <span>{tr("coordinator.chatNewSessionShort")}</span>
          </Button>
        )}
      </div>

      {showSearch && (
        <div className="relative flex items-center">
          <Search className="pointer-events-none absolute left-2.5 size-3 text-muted-foreground/80" />
          <input
            type="text"
            value={search}
            onChange={(e) => onSearchChange(e.target.value)}
            placeholder={tr("coordinator.chatSessionsSearchPlaceholder")}
            aria-label={tr("coordinator.chatSessionsSearchPlaceholder")}
            data-agent-chat-sessions-search="true"
            className="h-7 w-full rounded-lg border border-border-subtle bg-surface-subtle/50 pl-7 pr-6 text-[11.5px] text-foreground placeholder:text-muted-foreground/75 outline-none transition-colors focus:border-border-strong focus:bg-surface"
          />
          {search && (
            <button
              type="button"
              aria-label={tr("common.reset")}
              onClick={() => onSearchChange("")}
              className="absolute right-1.5 inline-flex size-4 items-center justify-center rounded text-muted-foreground hover:text-foreground cursor-pointer"
            >
              <X className="size-3" />
            </button>
          )}
        </div>
      )}
    </div>
  );
}

const SessionRailItem = React.memo(function SessionRailItem({
  session,
  title,
  timeLabel,
  isAct,
  isSelected,
  onSelectSession,
}: {
  session: CoordinatorSessionView;
  title: string;
  timeLabel: string;
  isAct: boolean;
  isSelected: boolean;
  onSelectSession: (id: number | null) => void;
}) {
  const tr = useT();
  const metaParts = [
    session.profile_id || "auto",
    formatSessionTurns(session.turn_count),
    timeLabel,
  ].filter(Boolean);

  return (
    <button
      type="button"
      data-agent-chat-session={session.id}
      aria-current={isSelected ? "true" : undefined}
      onClick={() => onSelectSession(isAct ? null : session.id)}
      className={cn(
        "flex w-full flex-col gap-0.5 rounded-lg px-2.5 py-2 text-left transition-colors cursor-pointer",
        isSelected
          ? "bg-surface-hover/70 text-foreground"
          : "text-foreground-secondary hover:bg-surface-subtle/55 hover:text-foreground",
      )}
    >
      <div className="flex min-w-0 items-center gap-1.5">
        {isAct && (
          <span
            aria-hidden="true"
            className="size-1.5 shrink-0 rounded-full bg-success-fg"
          />
        )}
        <span
          title={title}
          className={cn(
            "min-w-0 flex-1 truncate text-[12.5px] font-medium leading-snug",
            isSelected ? "text-foreground" : "text-foreground-secondary",
          )}
        >
          {title}
        </span>
        {isAct && (
          <span className="inline-flex h-4 shrink-0 items-center rounded-md bg-success-bg px-1.5 text-[9.5px] font-medium text-success-fg">
            {tr("coordinator.chatSessionCurrentBadge")}
          </span>
        )}
      </div>
      <div className="flex min-w-0 items-center gap-1 truncate text-[11px] text-muted-foreground tabular-nums">
        <span className="truncate">{metaParts.join(" · ")}</span>
      </div>
    </button>
  );
});

export function ChatSessionsRail({
  sessions,
  activeSessionId,
  selectedSessionId,
  sessionTitles,
  onSelectSession,
  onNewSession,
  newSessionDisabled = false,
}: ChatSessionsRailProps) {
  const tr = useT();
  const [search, setSearch] = React.useState("");
  const eff = selectedSessionId ?? activeSessionId ?? sessions[0]?.id ?? null;
  const showSearch = sessions.length > 5;
  const normalizedQuery = search.trim().toLowerCase();

  const filteredSessions = React.useMemo(() => {
    if (!normalizedQuery) return sessions;
    return sessions.filter((s) => {
      const title = deriveSessionTitle(s, sessionTitles).toLowerCase();
      const profile = (s.profile_id || "auto").toLowerCase();
      return (
        title.includes(normalizedQuery) ||
        profile.includes(normalizedQuery) ||
        String(s.id).includes(normalizedQuery) ||
        `#${s.id}`.includes(normalizedQuery)
      );
    });
  }, [sessions, sessionTitles, normalizedQuery]);

  const groups = React.useMemo(
    () => groupSessionsByDay(filteredSessions, sessionTitles),
    [filteredSessions, sessionTitles],
  );

  return (
    <aside
      data-agent-chat-sessions-rail="true"
      aria-label={tr("coordinator.chatSessionsAria")}
      className="flex w-full shrink-0 flex-col overflow-hidden border-b border-border-subtle bg-surface-subtle/30 lg:w-[264px] lg:border-b-0 lg:border-r"
    >
      <SessionRailHeader
        totalCount={sessions.length}
        showSearch={showSearch}
        search={search}
        onSearchChange={setSearch}
        onNewSession={onNewSession}
        newSessionDisabled={newSessionDisabled}
      />

      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar p-1.5 max-h-[240px] lg:max-h-none">
        {sessions.length === 0 ? (
          <div className="px-2 py-5 text-center text-[11.5px] text-muted-foreground">
            {tr("coordinator.chatSessionsEmpty")}
          </div>
        ) : groups.length === 0 ? (
          <div className="px-2 py-5 text-center text-[11.5px] text-muted-foreground">
            {tr("coordinator.chatSessionsNoMatches")}
          </div>
        ) : (
          <div className="space-y-1">
            {groups.map((group, groupIdx) => (
              <div key={group.key} data-agent-chat-session-day={group.key}>
                {group.label && (
                  <div
                    className={cn(
                      "px-2 pb-1 text-[10px] font-semibold uppercase tracking-wider text-muted-foreground/80",
                      groupIdx === 0 ? "pt-1" : "pt-2.5",
                    )}
                  >
                    {group.label}
                  </div>
                )}
                <div className="space-y-0.5">
                  {group.items.map(({ session: s, title, timeLabel }) => (
                    <SessionRailItem
                      key={s.id}
                      session={s}
                      title={title}
                      timeLabel={timeLabel}
                      isAct={activeSessionId !== null && s.id === activeSessionId}
                      isSelected={s.id === eff}
                      onSelectSession={onSelectSession}
                    />
                  ))}
                </div>
              </div>
            ))}
          </div>
        )}
      </ScrollFade>
    </aside>
  );
}
