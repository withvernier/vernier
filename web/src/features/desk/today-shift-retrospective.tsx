import type { ReactNode } from "react";
import { z } from "zod";
import { resolveDeskUrl } from "@/api/desk/auth-session";
import { getDeskApiError } from "@/api/desk/http-helpers";
import { useOnlineAndVisibility } from "@/api/desk/sse-resilience";
import { MAX_TASK_TITLE } from "@/api/desk/task-files";
import type { RetrospectiveTaskMutation } from "@/api/desk/use-desk-mutations";
import {
  getGetCoordinatorJournalByIdUrl,
  getGetCoordinatorJournalByIdQueryKey,
  getGetCoordinatorJournalQueryKey,
  getGetCoordinatorJournalUrl,
  useGetCoordinatorJournal,
  useGetCoordinatorJournalById,
} from "@/api/generated/desk";
import type { CoordinatorJournalEntryView } from "@/api/generated/model";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { retrospectiveCopy as copy, retrospectiveTypes } from "./today-shift-retrospective-copy";

const journalParams = { q: "retrospective:candidates", kind: "chronicle_note" };

export function retrospectiveJournalQueryKey() {
  return [...getGetCoordinatorJournalQueryKey(journalParams), resolveDeskUrl(getGetCoordinatorJournalUrl())];
}

export function retrospectiveEvidenceId() {
  if (typeof window === "undefined") return undefined;
  const raw = new URLSearchParams(window.location.search).get("journal");
  const id = Number(raw);
  return raw && /^\d+$/.test(raw) && Number.isSafeInteger(id) && id > 0 ? id : undefined;
}

const candidateFacts = z.object({
  freshness: z.literal("fresh"),
  follow_up: z.enum(["INV-*", "holdout", "ProtectedPaths"]),
  score: z.number().int().min(2),
  verification: z.string().trim().min(1),
  component: z.string().trim().optional(),
  paths: z.array(z.string().trim().min(1)).optional(),
  signature: z.object({ test: z.string().optional(), package: z.string().optional() }).optional(),
});

function candidateFromEntry(entry: CoordinatorJournalEntryView) {
  if (entry.kind !== "chronicle_note" || !Number.isSafeInteger(entry.id) || entry.id <= 0) return [];
  const parsed = candidateFacts.safeParse(entry.facts_json);
  if (!parsed.success) return [];
  const { component, paths, follow_up, score, verification, signature } = parsed.data;
  const scope = [component, ...(paths ?? [])].filter(Boolean).join(" · ");
  if (!scope) return [];
  const type = retrospectiveTypes[follow_up];
  const href = resolveDeskUrl(`/?mode=live&journal=${entry.id}#day`);
  const journalUrl = typeof window === "undefined" ? href : new URL(href, window.location.href).href;
  const refs = entry.refs_json?.filter((ref) => typeof ref === "string" && ref.trim()) ?? [];
  const test = [signature?.package, signature?.test].filter(Boolean).join(" / ");
  return [{ id: entry.id, title: entry.title, type, scope, score, verification, journalUrl, refs, test }];
}

type Candidate = ReturnType<typeof candidateFromEntry>[number];

function buildFollowUp(candidate: Candidate) {
  const { id, title, type, scope, score, verification, journalUrl, refs, test } = candidate;
  return {
    title: Array.from(`Review ${type} candidate — ${title}`).slice(0, MAX_TASK_TITLE).join(""),
    body: [
      `## Evidence\n\n[${copy.journal(id)}](${journalUrl}) · ${copy.recurrence(score)}`,
      refs.length ? `Related references\n\n${refs.join(", ")}` : "",
      `## Scope\n\n${scope}`,
      test ? `Observed test\n\n${test}` : "",
      `## Proposed verification\n\n${verification}`,
      "Bring any proposed invariant or merge policy change through regular review.",
    ].filter(Boolean).join("\n\n"),
  };
}

export function TodayShiftRetrospectiveEvidence({ id, isLive }: { id: number; isLive: boolean }) {
  const { online } = useOnlineAndVisibility(isLive);
  const query = useGetCoordinatorJournalById(id, {
    query: {
      queryKey: [...getGetCoordinatorJournalByIdQueryKey(id), resolveDeskUrl(getGetCoordinatorJournalByIdUrl(id))],
      enabled: isLive && online,
      retry: false,
      refetchOnMount: "always",
    },
    request: { cache: "no-store" },
  });
  const status = getDeskApiError(query.error)?.status;
  const entry = query.data;
  const message = !isLive || !online || query.isPaused ? copy.offline
    : status === 401 || status === 403 ? copy.readForbidden
    : query.isError || (entry && entry.kind !== "chronicle_note") ? copy.evidenceUnavailable
    : !query.isFetchedAfterMount || !entry ? copy.evidenceLoading
    : undefined;
  return (
    <section className="mb-4 rounded-2xl border border-border-subtle bg-surface/90 p-4 text-[12px] text-muted-foreground">
      <h3 className="mb-2 text-[13.5px] font-semibold text-foreground">{copy.journal(id)}</h3>
      {message ? <p role="status">{message}</p> : (
        <>
          <h4 className="mb-1 font-medium text-foreground">{entry?.title}</h4>
          <p className="whitespace-pre-wrap break-words">{entry?.body_markdown}</p>
          {entry?.refs_json?.length ? <p className="mt-2">{entry.refs_json.join(" · ")}</p> : null}
        </>
      )}
    </section>
  );
}

function CandidateRow({ candidate, taskMutation }: { candidate: Candidate; taskMutation?: RetrospectiveTaskMutation }) {
  const { id, title, type, scope, score, journalUrl } = candidate;
  const status = taskMutation?.status(journalUrl);
  const label = status === "pending" ? copy.pending
    : status === "created" ? copy.created
    : status === "retry" ? copy.retry
    : copy.create;
  return (
    <li className="flex flex-wrap items-start justify-between gap-3 py-3">
      <div className="min-w-0 space-y-1">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="neutral" className="text-[10.5px]">{type}</Badge>
          <h4 className="text-[12.5px] font-medium text-foreground">{title}</h4>
        </div>
        <p className="break-all font-mono text-[11px] text-muted-foreground">{scope}</p>
        <p className="text-[11.5px] text-muted-foreground">
          {copy.recurrence(score)} <span aria-hidden="true">·</span>{" "}
          <a className="text-info-fg underline" href={journalUrl} target="_blank" rel="noreferrer">{copy.journal(id)}</a>
        </p>
        {status === "retry" && <p role="status" className="text-[11.5px] text-muted-foreground">{copy.saveUnconfirmed}</p>}
        {status === "forbidden" && <p role="status" className="text-[11.5px] text-muted-foreground">{copy.writeForbidden}</p>}
      </div>
      {taskMutation && status !== "forbidden" && (
        <Button type="button" size="xs" variant="outline" disabled={status === "pending" || status === "created"}
          onClick={() => {
            const draft = buildFollowUp(candidate);
            void taskMutation.create(journalUrl, draft.title, draft.body);
          }}>
          {label}
        </Button>
      )}
    </li>
  );
}

export function TodayShiftRetrospective({ isLive, taskMutation }: { isLive: boolean; taskMutation?: RetrospectiveTaskMutation }) {
  const { online } = useOnlineAndVisibility(isLive);
  const query = useGetCoordinatorJournal(journalParams, {
    query: {
      queryKey: retrospectiveJournalQueryKey(),
      enabled: isLive && online,
      retry: false,
      refetchOnMount: "always",
      refetchOnWindowFocus: "always",
      refetchInterval: 30_000,
    },
    request: { cache: "no-store" },
  });
  const status = getDeskApiError(query.error)?.status;
  const candidates = query.data?.entries?.flatMap(candidateFromEntry) ?? [];

  let content: ReactNode;
  if (!isLive || !online || query.isPaused) {
    content = <p role="status">{copy.offline}</p>;
  } else if (status === 401 || status === 403) {
    content = <p role="status">{copy.readForbidden}</p>;
  } else if (query.isError) {
    content = (
      <div className="flex items-center gap-3">
        <p role="status">{copy.loadFailed}</p>
        <Button type="button" size="xs" variant="outline" onClick={() => void query.refetch()}>{copy.refresh}</Button>
      </div>
    );
  } else if (!query.isFetchedAfterMount || query.isPending) {
    content = <p role="status">{copy.loading}</p>;
  } else if (!candidates.length) {
    content = <p>{copy.empty}</p>;
  } else {
    content = (
      <>
        {!taskMutation && <p>{copy.writeForbidden}</p>}
        <ol className="divide-y divide-border-subtle/60">
          {candidates.map((candidate) => <CandidateRow key={candidate.id} candidate={candidate} taskMutation={taskMutation} />)}
        </ol>
      </>
    );
  }
  return (
    <section className="mt-4 rounded-2xl border border-border-subtle bg-surface/90 p-4 text-[12px] text-muted-foreground">
      <h3 className="mb-2 text-[13.5px] font-semibold tracking-tight text-foreground">{copy.title}</h3>
      {content}
    </section>
  );
}
