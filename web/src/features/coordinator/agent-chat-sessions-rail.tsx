import * as React from "react";
import { cn } from "@/lib/cn";
import { formatDateTime, t } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";
import type { CoordinatorSessionView } from "./types";

function fmtSessionDate(iso?: string): string {
  return iso ? formatDateTime(iso) : "";
}

export function ChatSessionsRail({
  sessions,
  activeSessionId,
  selectedSessionId,
  onSelectSession,
}: {
  sessions: CoordinatorSessionView[];
  activeSessionId: number | null;
  selectedSessionId: number | null;
  onSelectSession: (id: number | null) => void;
}) {
  const eff = selectedSessionId ?? activeSessionId;
  return (
    <aside
      data-agent-chat-sessions-rail="true"
      aria-label={t("coordinator.chatSessionsAria")}
      className="flex w-full shrink-0 flex-col overflow-hidden rounded-xl border border-border bg-surface/95 coss-panel lg:w-[230px]"
    >
      <div className="shrink-0 flex items-center justify-between border-b border-border-subtle px-3 py-2">
        <span className="text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          {t("coordinator.chatSessionsTitle")}
        </span>
        <span className="font-mono text-[10.5px] text-muted-foreground">
          {sessions.length}
        </span>
      </div>
      <ScrollFade className="min-h-0 flex-1 overflow-y-auto no-scrollbar p-1.5 space-y-1 max-h-[200px] lg:max-h-none">
        {sessions.length === 0 ? (
          <div className="px-2 py-4 text-center text-[11.5px] text-muted-foreground">
            {t("coordinator.chatSessionsEmpty")}
          </div>
        ) : (
          sessions.map((s) => {
            const isAct = s.id === activeSessionId;
            const cls = cn(
              "flex w-full flex-col gap-0.5 rounded-lg border px-2.5 py-2 text-left transition-colors cursor-pointer",
              s.id === eff
                ? "border-border-strong bg-surface-subtle/85 text-foreground"
                : "border-transparent hover:bg-surface-subtle/45 text-foreground-secondary",
            );
            return (
              <button
                key={s.id}
                type="button"
                data-agent-chat-session={s.id}
                onClick={() => onSelectSession(isAct ? null : s.id)}
                className={cls}
              >
                <div className="flex items-center justify-between gap-1.5">
                  <span className="font-mono text-[11px] font-semibold">
                    #{s.id}
                  </span>
                  <span className="font-mono text-[10px] text-muted-foreground">
                    {t("coordinator.chatTurnsShort", { count: s.turn_count })}
                  </span>
                </div>
                <div className="flex items-center justify-between gap-1 text-[10.5px] text-muted-foreground">
                  <span className="truncate font-mono">
                    {s.profile_id || "auto"}
                  </span>
                  <span className="shrink-0">
                    {isAct ? t("coordinator.chatSessionActiveShort") : fmtSessionDate(s.updated_at)}
                  </span>
                </div>
              </button>
            );
          })
        )}
      </ScrollFade>
    </aside>
  );
}
