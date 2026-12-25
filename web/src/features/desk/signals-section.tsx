import { useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";
import { resolveDeskUrl } from "@/api/desk/auth-session";
import { listSignalRevisions, listSignals, type SignalRevision } from "@/api/desk/signals";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { formatDateTime, type Locale, useLocale, useT } from "@/lib/i18n";

const enSignalsCopy = {
  empty: "No external signals yet.",
  loadError: "Could not load external signals.",
  history: "Revision history",
  historyEmpty: "No revisions available.",
  historyError: "Could not load revision history.",
  revision: "Revision",
  replaces: "Replaces",
  withdrawn: "Withdrawn",
  stale: "Source changed. Review required.",
  author: { human: "Human", external_ai: "External AI", unknown: "Unknown author" },
  delivery: { bound_connection: "Bound connection", assistant_relay: "Relayed by assistant" },
};

type SignalsCopy = typeof enSignalsCopy;

const signalsCopy: Partial<Record<Locale, SignalsCopy>> = {
  en: enSignalsCopy,
  ru: {
    empty: "Внешних сигналов пока нет.",
    loadError: "Не удалось загрузить внешние сигналы.",
    history: "История ревизий",
    historyEmpty: "Нет доступных ревизий.",
    historyError: "Не удалось загрузить историю ревизий.",
    revision: "Ревизия",
    replaces: "Заменяет",
    withdrawn: "Отозвано",
    stale: "Источник изменён. Требуется пересмотр.",
    author: { human: "Человек", external_ai: "Внешний ИИ", unknown: "Неизвестный автор" },
    delivery: { bound_connection: "Привязанное подключение", assistant_relay: "Переслано ассистентом" },
  },
};

function useSignalsCopy(): SignalsCopy {
  const [locale] = useLocale();
  return signalsCopy[locale] ?? enSignalsCopy;
}

function SignalLoadError({ message, retry }: { message: string; retry: () => void }) {
  const t = useT();
  return (
    <div role="alert" className="flex flex-wrap items-center gap-2 text-sm text-danger-fg">
      {message}
      <Button size="xs" variant="outline" onClick={retry}>{t("common.retry")}</Button>
    </div>
  );
}

function SignalRevisionContent({ revision }: { revision: SignalRevision }) {
  const copy = useSignalsCopy();
  const { envelope, delivered_by, recorded_at, stale_input } = revision;
  const { author } = envelope;
  return (
    <div className="min-w-0 space-y-2 break-words">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span>{copy.revision} <code>{envelope.revision}</code></span>
        {envelope.replaces && <span>{copy.replaces} <code>{envelope.replaces}</code></span>}
        <time dateTime={recorded_at} title={recorded_at}>{formatDateTime(recorded_at)}</time>
        {envelope.op === "withdraw" && <Badge variant="outline">{copy.withdrawn}</Badge>}
        {stale_input && <Badge variant="warning" data-state="stale_input">{copy.stale}</Badge>}
      </div>
      {envelope.text && <p className="whitespace-pre-wrap text-sm text-foreground-secondary">{envelope.text}</p>}
      <p className="text-xs text-muted-foreground">
        {author && <>{author.label} · {copy.author[author.kind ?? "unknown"]} · </>}
        {copy.delivery[delivered_by]}
      </p>
    </div>
  );
}

function SignalHistory({ connectionId, item, deskUrl }: { connectionId: string; item: string; deskUrl: string }) {
  const t = useT();
  const copy = useSignalsCopy();
  const history = useQuery({
    queryKey: [deskUrl, "revisions", connectionId, item],
    queryFn: ({ signal }) => listSignalRevisions(connectionId, item, signal),
    retry: false,
  });
  if (history.isError) {
    return <SignalLoadError message={copy.historyError} retry={() => void history.refetch()} />;
  }
  if (history.isPending) return <p role="status">{t("common.loading")}</p>;
  if (history.data.length === 0) return <p role="status">{copy.historyEmpty}</p>;

  return (
    <ol aria-label={copy.history} className="space-y-2 border-l border-border pl-3">
      {history.data.map((revision) => (
        <li key={revision.envelope.revision} className="space-y-2 rounded-lg border border-border p-3">
          {revision.envelope.title && <p className="break-words text-sm font-medium">{revision.envelope.title}</p>}
          <SignalRevisionContent revision={revision} />
        </li>
      ))}
    </ol>
  );
}

function SignalRow({ revision, deskUrl }: { revision: SignalRevision; deskUrl: string }) {
  const copy = useSignalsCopy();
  const historyId = useId();
  const [expanded, setExpanded] = useState(false);
  const { connection_id, envelope } = revision;
  return (
    <li className="space-y-3 rounded-xl border border-border bg-surface p-3">
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 break-words">
          <h3 className="text-sm font-semibold">{envelope.title || envelope.item}</h3>
          <p className="text-xs text-muted-foreground">
            {connection_id}{envelope.title ? ` · ${envelope.item}` : ""}
          </p>
        </div>
        <Button size="xs" variant="outline" aria-expanded={expanded} aria-controls={historyId}
          onClick={() => setExpanded(!expanded)}>
          {copy.history}
        </Button>
      </div>
      <SignalRevisionContent revision={revision} />
      <div id={historyId} hidden={!expanded}>
        {expanded && <SignalHistory connectionId={connection_id} item={envelope.item} deskUrl={deskUrl} />}
      </div>
    </li>
  );
}

export function SignalsSection() {
  const t = useT();
  const copy = useSignalsCopy();
  const titleId = useId();
  const deskUrl = resolveDeskUrl("/api/signals");
  const signals = useQuery({
    queryKey: [deskUrl],
    queryFn: ({ signal }) => listSignals(signal),
    retry: false,
  });

  return (
    <section aria-labelledby={titleId} className="space-y-3">
      <h2 id={titleId} className="text-sm font-semibold">{t("stream.sectionExternal")}</h2>
      {signals.isError ? (
        <SignalLoadError message={copy.loadError} retry={() => void signals.refetch()} />
      ) : signals.isPending ? (
        <EmptyState size="sm" role="status">{t("common.loading")}</EmptyState>
      ) : signals.data.length === 0 ? (
        <EmptyState size="sm">{copy.empty}</EmptyState>
      ) : (
        <ul className="space-y-2">
          {signals.data.map((revision) => (
            <SignalRow key={JSON.stringify([deskUrl, revision.connection_id, revision.envelope.item])}
              revision={revision} deskUrl={deskUrl} />
          ))}
        </ul>
      )}
    </section>
  );
}
