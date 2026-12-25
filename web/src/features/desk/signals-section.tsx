import { useQuery } from "@tanstack/react-query";
import { useId, useState } from "react";
import { resolveDeskUrl } from "@/api/desk/auth-session";
import { listSignalRevisions, listSignals, type SignalRevision } from "@/api/desk/signals";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { formatDateTime, type MessageKey, useT } from "@/lib/i18n";

const AUTHOR_KEYS: Record<"human" | "external_ai" | "unknown", MessageKey> = {
  human: "signals.authorHuman",
  external_ai: "signals.authorExternalAi",
  unknown: "signals.authorUnknown",
};

const DELIVERY_KEYS: Record<"bound_connection" | "assistant_relay", MessageKey> = {
  bound_connection: "signals.deliveryBound",
  assistant_relay: "signals.deliveryRelay",
};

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
  const t = useT();
  const { envelope, delivered_by, recorded_at, stale_input } = revision;
  const { author } = envelope;
  return (
    <div className="min-w-0 space-y-2 break-words">
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
        <span>{t("signals.revision")} <code>{envelope.revision}</code></span>
        {envelope.replaces && <span>{t("signals.replaces")} <code>{envelope.replaces}</code></span>}
        <time dateTime={recorded_at} title={recorded_at}>{formatDateTime(recorded_at)}</time>
        {envelope.op === "withdraw" && <Badge variant="outline">{t("signals.withdrawn")}</Badge>}
        {stale_input && <Badge variant="warning" data-state="stale_input">{t("signals.stale")}</Badge>}
      </div>
      {envelope.text && <p className="whitespace-pre-wrap text-sm text-foreground-secondary">{envelope.text}</p>}
      <p className="text-xs text-muted-foreground">
        {author && <>{author.label} · {t(AUTHOR_KEYS[author.kind ?? "unknown"])} · </>}
        {t(DELIVERY_KEYS[delivered_by])}
      </p>
    </div>
  );
}

function SignalHistory({ connectionId, item, deskUrl }: { connectionId: string; item: string; deskUrl: string }) {
  const t = useT();
  const history = useQuery({
    queryKey: [deskUrl, "revisions", connectionId, item],
    queryFn: ({ signal }) => listSignalRevisions(connectionId, item, signal),
    retry: false,
  });
  if (history.isError) {
    return <SignalLoadError message={t("signals.historyError")} retry={() => void history.refetch()} />;
  }
  if (history.isPending) return <p role="status">{t("common.loading")}</p>;
  if (history.data.length === 0) return <p role="status">{t("signals.historyEmpty")}</p>;

  return (
    <ol aria-label={t("signals.history")} className="space-y-2 border-l border-border pl-3">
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
  const t = useT();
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
          {t("signals.history")}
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
        <SignalLoadError message={t("signals.loadError")} retry={() => void signals.refetch()} />
      ) : signals.isPending ? (
        <EmptyState size="sm" role="status">{t("common.loading")}</EmptyState>
      ) : signals.data.length === 0 ? (
        <EmptyState size="sm">{t("signals.empty")}</EmptyState>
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
