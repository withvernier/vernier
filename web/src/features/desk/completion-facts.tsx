import * as React from "react";
import {
  AlertTriangle, CheckCircle2, Clock, FileCheck2, GitBranch,
  GitCommitHorizontal, HelpCircle, RefreshCw, Search, ShieldCheck, XCircle,
} from "lucide-react";
import { Badge, type BadgeProps } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { CopyChip } from "@/components/ui/copy-chip";
import { cn } from "@/lib/cn";

export type CodeFactStatus = "verified" | "pending" | "missing" | "failed" | "unknown";
export type SpecFactStatus =
  | "published" | "pending" | "unknown" | "failed" | "unpublished" | "not_required";
export type IndexFactStatus = "fresh" | "lagging" | "failed" | "indexing" | "missing" | "unknown";

export interface CodeCompletionFact {
  status: CodeFactStatus; sha: string | null; targetBranch: string | null; observedHead: string | null;
  isAncestor: boolean | null; verifiedAt: string | null; detail: string | null;
}

export interface SpecPublicationFact {
  status: SpecFactStatus; revision: string | null; sha: string | null; target: string | null;
  publishedAt: string | null; detail: string | null; autoRetryBlocked: boolean;
}

export interface SearchIndexFact {
  status: IndexFactStatus; targetSha: string | null; indexedSha: string | null;
  lagCommits: number | null; error: string | null; indexedAt: string | null; backend: string | null;
}

export interface CodeFactInput {
  status?: string | null;
  sha?: string | null; commitSha?: string | null; commit_sha?: string | null; reviewed_commit?: string | null;
  targetBranch?: string | null; target_branch?: string | null; branch?: string | null;
  observedHead?: string | null; observed_head?: string | null; targetHeadSha?: string | null; target_head_sha?: string | null;
  isAncestor?: boolean | null; is_ancestor?: boolean | null; included?: boolean | null; ancestor?: boolean | null;
  verifiedAt?: string | null; verified_at?: string | null; at?: string | null;
  detail?: string | null; reason?: string | null; error?: string | null;
}

export interface SpecFactInput {
  status?: string | null;
  revision?: string | number | null; specRevision?: string | number | null; spec_revision?: string | number | null; rev?: string | number | null;
  sha?: string | null; specSha?: string | null; spec_sha?: string | null; publishedSha?: string | null; published_sha?: string | null; commit_sha?: string | null;
  target?: string | null; change?: string | null; specRef?: string | null; spec_ref?: string | null; destination?: string | null;
  publishedAt?: string | null; published_at?: string | null; at?: string | null;
  detail?: string | null; reason?: string | null; error?: string | null; last_error?: string | null;
  autoRetryBlocked?: boolean | null; auto_retry_blocked?: boolean | null;
}

export interface IndexFactInput {
  status?: string | null;
  targetSha?: string | null; target_sha?: string | null; expectedSha?: string | null; expected_sha?: string | null;
  indexedSha?: string | null; indexed_sha?: string | null; actualSha?: string | null; actual_sha?: string | null; currentSha?: string | null; current_sha?: string | null;
  lagCommits?: number | null; lag_commits?: number | null; behindBy?: number | null; behind_by?: number | null;
  error?: string | null; lastError?: string | null; last_error?: string | null; detail?: string | null; reason?: string | null;
  indexedAt?: string | null; indexed_at?: string | null; updatedAt?: string | null; updated_at?: string | null;
  backend?: string | null; mode?: string | null;
}

export interface CompletionFactsInput {
  code?: CodeFactInput | null;
  spec?: SpecFactInput | null; specification?: SpecFactInput | null; publication?: SpecFactInput | null;
  index?: IndexFactInput | null; search?: IndexFactInput | null; search_index?: IndexFactInput | null; searchIndex?: IndexFactInput | null;
  verdict?: string | null; acceptanceVerdict?: string | null; acceptance_verdict?: string | null;
}

export interface CompletionFactsModel {
  code: CodeCompletionFact; spec: SpecPublicationFact; index: SearchIndexFact; verdict: string | null;
  acceptanceInForce: boolean; indexLagging: boolean; indexFailed: boolean;
  specOutcomeUnknown: boolean; canReindex: boolean; canRetrySpec: boolean;
}

export interface CompletionFactsProps {
  facts?: CompletionFactsInput | null; taskCode?: string; acceptanceVerdict?: string | null;
  onReindex?: () => void | Promise<void>; reindexing?: boolean; reindexError?: string | null;
  onRepublishSpec?: () => void | Promise<void>; republishingSpec?: boolean;
  compact?: boolean; className?: string;
}

const HEX_SHA_RE = /^[0-9a-f]{7,64}$/;

const CODE_STATUS_ALIAS: Record<string, CodeFactStatus> = {
  verified: "verified", included: "verified", merged: "verified", ancestor: "verified", accepted: "verified", ok: "verified",
  pending: "pending", awaiting: "pending", in_progress: "pending",
  missing: "missing", unsubmitted: "missing", none: "missing",
  failed: "failed", error: "failed", not_ancestor: "failed", not_included: "failed", rejected: "failed",
  unknown: "unknown",
};

const SPEC_STATUS_ALIAS: Record<string, SpecFactStatus> = {
  published: "published", sent: "published", synced: "published", done: "published", ok: "published",
  pending: "pending", queued: "pending", in_progress: "pending", publishing: "pending",
  unknown: "unknown", uncertain: "unknown", ambiguous: "unknown", claimed: "unknown",
  failed: "failed", error: "failed",
  unpublished: "unpublished", missing: "unpublished", draft: "unpublished",
  not_required: "not_required", skipped: "not_required", none: "not_required", "n/a": "not_required",
};

const INDEX_STATUS_ALIAS: Record<string, IndexFactStatus> = {
  fresh: "fresh", up_to_date: "fresh", synced: "fresh", ok: "fresh", current: "fresh",
  lagging: "lagging", stale: "lagging", outdated: "lagging", behind: "lagging",
  failed: "failed", error: "failed",
  indexing: "indexing", in_progress: "indexing", running: "indexing", warming: "indexing",
  missing: "missing", empty: "missing", not_indexed: "missing", pending: "missing",
  unknown: "unknown",
};

function cleanText(value?: string | number | null): string | null {
  if (value === null || value === undefined) return null;
  const s = String(value).trim();
  return s.length > 0 ? s : null;
}

function firstText(...values: Array<string | number | null | undefined>): string | null {
  for (const v of values) {
    const cleaned = cleanText(v);
    if (cleaned !== null) return cleaned;
  }
  return null;
}

function firstBool(...values: Array<boolean | null | undefined>): boolean | null {
  for (const v of values) {
    if (typeof v === "boolean") return v;
  }
  return null;
}

function firstNonNegativeInt(...values: Array<number | null | undefined>): number | null {
  for (const v of values) {
    if (typeof v === "number" && Number.isFinite(v) && v >= 0) return Math.trunc(v);
  }
  return null;
}

export function shortSha(sha?: string | null): string | null {
  const s = cleanText(sha);
  if (!s) return null;
  return s.length > 7 ? s.slice(0, 7) : s;
}

export function shasMatch(a?: string | null, b?: string | null): boolean {
  const left = cleanText(a)?.toLowerCase();
  const right = cleanText(b)?.toLowerCase();
  if (!left || !right) return false;
  if (left === right) return true;
  if (!HEX_SHA_RE.test(left) || !HEX_SHA_RE.test(right)) return false;
  return left.startsWith(right) || right.startsWith(left);
}

function lookupStatus<T extends string>(raw: string | null | undefined, aliases: Record<string, T>): T | null {
  const s = cleanText(raw);
  return s ? aliases[s.toLowerCase()] ?? null : null;
}

export function normalizeCodeFact(input?: CodeFactInput | null): CodeCompletionFact {
  const sha = firstText(input?.sha, input?.commitSha, input?.commit_sha, input?.reviewed_commit);
  const targetBranch = firstText(input?.targetBranch, input?.target_branch, input?.branch);
  const observedHead = firstText(input?.observedHead, input?.observed_head, input?.targetHeadSha, input?.target_head_sha);
  const explicitAncestor = firstBool(input?.isAncestor, input?.is_ancestor, input?.included, input?.ancestor);
  const parsed = lookupStatus(input?.status, CODE_STATUS_ALIAS);

  const status: CodeFactStatus = parsed
    ?? (explicitAncestor === true ? "verified"
      : explicitAncestor === false ? (sha ? "pending" : "missing")
        : (sha ? "unknown" : "missing"));
  const isAncestor = explicitAncestor !== null
    ? explicitAncestor
    : status === "verified" ? true : status === "failed" || status === "missing" ? false : null;

  return {
    status, sha, targetBranch, observedHead, isAncestor,
    verifiedAt: firstText(input?.verifiedAt, input?.verified_at, input?.at),
    detail: firstText(input?.detail, input?.reason, input?.error),
  };
}

export function normalizeSpecFact(input?: SpecFactInput | null): SpecPublicationFact {
  const revision = firstText(input?.revision, input?.specRevision, input?.spec_revision, input?.rev);
  const sha = firstText(input?.sha, input?.specSha, input?.spec_sha, input?.publishedSha, input?.published_sha, input?.commit_sha);
  const status: SpecFactStatus = lookupStatus(input?.status, SPEC_STATUS_ALIAS)
    ?? (revision && sha ? "published" : "unpublished");
  const explicitBlocked = firstBool(input?.autoRetryBlocked, input?.auto_retry_blocked);

  return {
    status, revision, sha,
    target: firstText(input?.target, input?.change, input?.specRef, input?.spec_ref, input?.destination),
    publishedAt: firstText(input?.publishedAt, input?.published_at, input?.at),
    detail: firstText(input?.detail, input?.reason, input?.error, input?.last_error),
    autoRetryBlocked: status === "unknown" || explicitBlocked === true,
  };
}

export function normalizeIndexFact(input?: IndexFactInput | null): SearchIndexFact {
  const targetSha = firstText(input?.targetSha, input?.target_sha, input?.expectedSha, input?.expected_sha);
  const indexedSha = firstText(
    input?.indexedSha, input?.indexed_sha, input?.actualSha, input?.actual_sha, input?.currentSha, input?.current_sha,
  );
  const error = firstText(input?.error, input?.lastError, input?.last_error);
  const parsed = lookupStatus(input?.status, INDEX_STATUS_ALIAS);

  let status: IndexFactStatus;
  if (parsed === "failed" || (error && parsed !== "fresh" && parsed !== "indexing")) status = "failed";
  else if (parsed === "indexing") status = "indexing";
  else if (targetSha && indexedSha) status = shasMatch(targetSha, indexedSha) ? "fresh" : "lagging";
  else if (targetSha && !indexedSha) status = parsed === "lagging" ? "lagging" : "missing";
  else status = parsed ?? "unknown";

  return {
    status, targetSha, indexedSha,
    lagCommits: firstNonNegativeInt(input?.lagCommits, input?.lag_commits, input?.behindBy, input?.behind_by),
    error: error ?? firstText(input?.detail, input?.reason),
    indexedAt: firstText(input?.indexedAt, input?.indexed_at, input?.updatedAt, input?.updated_at),
    backend: firstText(input?.backend, input?.mode),
  };
}

export function canReindexSearch(index: SearchIndexFact): boolean {
  return index.status === "lagging" || index.status === "failed" || index.status === "missing";
}

export function canRetrySpecPublication(spec: SpecPublicationFact): boolean {
  if (spec.status === "unknown" || spec.autoRetryBlocked) return false;
  return spec.status === "failed" || spec.status === "unpublished" || spec.status === "pending";
}

export function deriveCompletionFacts(
  input?: CompletionFactsInput | null,
  acceptanceVerdict?: string | null,
): CompletionFactsModel {
  const code = normalizeCodeFact(input?.code);
  const spec = normalizeSpecFact(input?.spec ?? input?.specification ?? input?.publication);
  const index = normalizeIndexFact(input?.index ?? input?.search ?? input?.search_index ?? input?.searchIndex);
  const verdict = firstText(acceptanceVerdict, input?.acceptanceVerdict, input?.acceptance_verdict, input?.verdict);

  return {
    code,
    spec,
    index,
    verdict,
    acceptanceInForce: code.status === "verified" && code.isAncestor !== false,
    indexLagging: index.status === "lagging",
    indexFailed: index.status === "failed",
    specOutcomeUnknown: spec.status === "unknown",
    canReindex: canReindexSearch(index),
    canRetrySpec: canRetrySpecPublication(spec),
  };
}

interface StatusPresentation {
  label: string;
  badge: NonNullable<BadgeProps["variant"]>;
  cardTint: string;
}

const TINT = {
  success: "border-success-border/65 bg-success-bg/20",
  warning: "border-warning-border/75 bg-warning-bg/30",
  danger: "border-danger-border/75 bg-danger-bg/25",
  info: "border-info-border/65 bg-info-bg/20",
  neutral: "border-border-subtle bg-surface-subtle/35",
} as const;

const CODE_STATUS_META: Record<CodeFactStatus, StatusPresentation> = {
  verified: { label: "Принято в ветку", badge: "success", cardTint: TINT.success },
  pending: { label: "Не в целевой ветке", badge: "warning", cardTint: TINT.warning },
  missing: { label: "Нет SHA", badge: "neutral", cardTint: TINT.neutral },
  failed: { label: "Не предок ветки", badge: "danger", cardTint: TINT.danger },
  unknown: { label: "Не проверено", badge: "neutral", cardTint: TINT.neutral },
};

const SPEC_STATUS_META: Record<SpecFactStatus, StatusPresentation> = {
  published: { label: "Опубликована", badge: "success", cardTint: TINT.success },
  pending: { label: "Ожидает публикации", badge: "info", cardTint: TINT.info },
  unknown: { label: "Исход неизвестен", badge: "warning", cardTint: TINT.warning },
  failed: { label: "Ошибка публикации", badge: "danger", cardTint: TINT.danger },
  unpublished: { label: "Не опубликована", badge: "neutral", cardTint: TINT.neutral },
  not_required: { label: "Не требуется", badge: "neutral", cardTint: TINT.neutral },
};

const INDEX_STATUS_META: Record<IndexFactStatus, StatusPresentation> = {
  fresh: { label: "Актуален", badge: "success", cardTint: TINT.success },
  lagging: { label: "Отстаёт", badge: "warning", cardTint: TINT.warning },
  failed: { label: "Сбой индекса", badge: "danger", cardTint: TINT.danger },
  indexing: { label: "Индексируется", badge: "info", cardTint: TINT.info },
  missing: { label: "Не проиндексирован", badge: "warning", cardTint: TINT.warning },
  unknown: { label: "Нет данных", badge: "neutral", cardTint: TINT.neutral },
};

const VERDICT_LABELS: Record<string, string> = {
  approve: "одобрено", approved: "одобрено", return: "на доработке", returned: "на доработке",
  reject: "отклонено", rejected: "отклонено", pending: "ожидает",
};

function verdictLabel(raw?: string | null): string | null {
  const s = cleanText(raw);
  return s ? VERDICT_LABELS[s.toLowerCase()] ?? s : null;
}

export function executeFactAction(
  action: (() => void | Promise<void>) | undefined,
  allowed: boolean,
  busy: boolean,
  setBusy: (v: boolean) => void,
  onError?: (msg: string | null) => void,
) {
  if (!action || busy || !allowed) return;
  onError?.(null);
  try {
    const res = action();
    if (res && typeof (res as Promise<void>).then === "function") {
      setBusy(true);
      void (res as Promise<void>)
        .catch((err: unknown) => {
          onError?.(err instanceof Error ? err.message : "Не удалось выполнить операцию.");
        })
        .finally(() => setBusy(false));
    }
  } catch (err: unknown) {
    onError?.(err instanceof Error ? err.message : "Не удалось выполнить операцию.");
  }
}

function ShaChip({ sha, prefix, emptyLabel = "—" }: { sha: string | null; prefix?: string; emptyLabel?: string }) {
  const short = shortSha(sha);
  if (!sha || !short) {
    return <span className="font-mono text-[11px] text-muted-foreground">{prefix ? `${prefix}: ` : ""}{emptyLabel}</span>;
  }
  return (
    <span className="inline-flex min-w-0 items-center gap-1.5">
      {prefix && <span className="text-[11px] text-muted-foreground shrink-0">{prefix}</span>}
      <CopyChip kind="sha" value={sha} display={short} icon={<GitCommitHorizontal className="size-3" />} />
    </span>
  );
}

function FactCardShell({
  kind, status, cardTint, compact, title, badge, badgeLabel, pulse = false,
  action, extraAttrs, children,
}: {
  kind: "code" | "spec" | "index"; status: string; cardTint: string; compact: boolean;
  title: React.ReactNode; badge: NonNullable<BadgeProps["variant"]>; badgeLabel: string;
  pulse?: boolean; action?: React.ReactNode; extraAttrs?: Record<string, string>; children: React.ReactNode;
}) {
  return (
    <div
      data-fact-card={kind}
      data-fact-status={status}
      {...extraAttrs}
      className={cn("rounded-xl border transition-colors", compact ? "px-2.5 py-2 space-y-1.5" : "px-3 py-2.5 space-y-2", cardTint)}
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="inline-flex items-center gap-1.5 text-[12px] font-semibold text-foreground">{title}</span>
        <div className="flex flex-wrap items-center gap-1.5">
          <Badge variant={badge} dot pulse={pulse}>{badgeLabel}</Badge>
          {action}
        </div>
      </div>
      {children}
    </div>
  );
}

function CodeFactRow({ fact, acceptanceInForce, compact }: { fact: CodeCompletionFact; acceptanceInForce: boolean; compact: boolean }) {
  const meta = CODE_STATUS_META[fact.status];
  const showObservedHead = fact.observedHead && (!fact.sha || !shasMatch(fact.observedHead, fact.sha));
  const icon = fact.status === "verified"
    ? <CheckCircle2 className="size-3.5 shrink-0 text-success-fg" />
    : fact.status === "failed"
      ? <XCircle className="size-3.5 shrink-0 text-danger-fg" />
      : <GitCommitHorizontal className="size-3.5 shrink-0 text-muted-foreground" />;

  return (
    <FactCardShell
      kind="code" status={fact.status} cardTint={meta.cardTint} compact={compact}
      title={<>{icon}Код</>} badge={meta.badge} badgeLabel={meta.label}
      extraAttrs={{ "data-acceptance-intact": acceptanceInForce ? "true" : "false" }}
    >
      <div className="flex flex-wrap items-center gap-2 text-[11.5px] text-foreground-secondary">
        <ShaChip sha={fact.sha} prefix="SHA" emptyLabel="не зафиксирован" />
        {fact.targetBranch && (
          <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface/80 px-1.5 py-0.5 font-mono text-[11px] text-foreground-secondary">
            <GitBranch className="size-3 text-muted-foreground" />
            {fact.isAncestor === true ? `предок ${fact.targetBranch}` : fact.targetBranch}
          </span>
        )}
        {!compact && showObservedHead && <ShaChip sha={fact.observedHead} prefix="HEAD" />}
      </div>
      {!compact && fact.detail && (
        <p className="text-[11.5px] leading-snug text-foreground-secondary [overflow-wrap:anywhere]">{fact.detail}</p>
      )}
    </FactCardShell>
  );
}

function SpecFactRow({
  fact, canRetry, onRepublish, busy, compact,
}: { fact: SpecPublicationFact; canRetry: boolean; onRepublish?: () => void; busy: boolean; compact: boolean }) {
  const meta = SPEC_STATUS_META[fact.status];
  const icon = fact.status === "unknown"
    ? <HelpCircle className="size-3.5 shrink-0 text-warning-fg" />
    : fact.status === "failed"
      ? <AlertTriangle className="size-3.5 shrink-0 text-danger-fg" />
      : <FileCheck2 className={cn("size-3.5 shrink-0", fact.status === "published" ? "text-success-fg" : "text-muted-foreground")} />;

  const action = onRepublish && (canRetry || fact.status === "unknown") ? (
    <Button
      variant="outline" size="xs" data-republish-spec-action="true" disabled={busy || !canRetry}
      title={fact.status === "unknown"
        ? "Исход публикации неизвестен — повторная отправка заблокирована во избежание дубля"
        : "Повторить публикацию спецификации"}
      onClick={canRetry ? onRepublish : undefined}
      className="h-6 px-2 text-[11px]"
    >
      <RefreshCw className={cn("size-3", busy && "animate-spin")} />
      {busy ? "Публикую…" : "Опубликовать"}
    </Button>
  ) : null;

  return (
    <FactCardShell
      kind="spec" status={fact.status} cardTint={meta.cardTint} compact={compact}
      title={<>{icon}Спецификация</>} badge={meta.badge} badgeLabel={meta.label} action={action}
    >
      <div className="flex flex-wrap items-center gap-2 text-[11.5px] text-foreground-secondary">
        <span className="inline-flex items-center gap-1 rounded-md border border-border-subtle bg-surface/80 px-1.5 py-0.5 font-mono text-[11px] text-foreground">
          <span className="text-muted-foreground">рев.</span>
          <span>{fact.revision ?? "—"}</span>
        </span>
        <ShaChip sha={fact.sha} prefix="SHA" emptyLabel="нет SHA" />
        {!compact && fact.target && (
          <span className="truncate max-w-[220px] font-mono text-[11px] text-muted-foreground">{fact.target}</span>
        )}
      </div>
      {fact.status === "unknown" && (
        <p data-spec-unknown-guard="true" className="text-[11.5px] leading-snug text-warning-fg [overflow-wrap:anywhere]">
          Исход публикации неизвестен — повторная отправка автоматически не уходит, чтобы избежать дубля.
        </p>
      )}
      {!compact && fact.detail && (
        <p className="text-[11.5px] leading-snug text-foreground-secondary [overflow-wrap:anywhere]">{fact.detail}</p>
      )}
    </FactCardShell>
  );
}

function IndexFactRow({
  fact, canReindex, onReindex, busy, actionError, compact,
}: { fact: SearchIndexFact; canReindex: boolean; onReindex?: () => void; busy: boolean; actionError: string | null; compact: boolean }) {
  const meta = INDEX_STATUS_META[fact.status];
  const displayError = actionError ?? fact.error;
  const icon = fact.status === "failed"
    ? <AlertTriangle className="size-3.5 shrink-0 text-danger-fg" />
    : fact.status === "lagging"
      ? <Clock className="size-3.5 shrink-0 text-warning-fg" />
      : <Search className={cn("size-3.5 shrink-0", fact.status === "fresh" ? "text-success-fg" : "text-muted-foreground")} />;

  const action = canReindex && onReindex ? (
    <Button
      variant="outline" size="xs" data-reindex-action="true" disabled={busy}
      onClick={onReindex} className="h-6 px-2 text-[11px]"
    >
      <RefreshCw className={cn("size-3", busy && "animate-spin")} />
      {busy ? "Индексация…" : "Повторить индексацию"}
    </Button>
  ) : null;

  return (
    <FactCardShell
      kind="index" status={fact.status} cardTint={meta.cardTint} compact={compact}
      badge={meta.badge} badgeLabel={meta.label} pulse={fact.status === "indexing"} action={action}
      extraAttrs={{ "data-index-lag": fact.status === "lagging" ? "true" : "false" }}
      title={(
        <>
          {icon}
          Поиск · индекс
          {fact.lagCommits !== null && fact.lagCommits > 0 && fact.status === "lagging" && (
            <span className="font-mono text-[10.5px] font-medium text-warning-fg">−{fact.lagCommits} комм.</span>
          )}
        </>
      )}
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-[11.5px] text-foreground-secondary">
        <ShaChip sha={fact.targetSha} prefix="Целевой" emptyLabel="не задан" />
        <ShaChip sha={fact.indexedSha} prefix="В индексе" emptyLabel="не проиндексирован" />
        {!compact && fact.backend && (
          <span className="font-mono text-[10.5px] text-muted-foreground">{fact.backend}</span>
        )}
      </div>
      {displayError && (
        <p
          data-index-error="true"
          className={cn(
            "text-[11.5px] leading-snug [overflow-wrap:anywhere]",
            fact.status === "failed" || actionError ? "text-danger-fg" : "text-foreground-secondary",
          )}
        >
          {displayError}
        </p>
      )}
    </FactCardShell>
  );
}

export function CompletionFacts({
  facts, taskCode, acceptanceVerdict, onReindex, reindexing = false, reindexError = null,
  onRepublishSpec, republishingSpec = false, compact = false, className,
}: CompletionFactsProps) {
  const [localReindexing, setLocalReindexing] = React.useState(false);
  const [localReindexError, setLocalReindexError] = React.useState<string | null>(null);
  const [localRepublishing, setLocalRepublishing] = React.useState(false);

  if (!facts) return null;

  const model = deriveCompletionFacts(facts, acceptanceVerdict);
  const effectiveReindexing = reindexing || localReindexing;
  const effectiveRepublishing = republishingSpec || localRepublishing;
  const effectiveReindexError = cleanText(reindexError) ?? localReindexError;
  const humanVerdict = verdictLabel(model.verdict);
  const showAcceptanceIntactNotice = model.acceptanceInForce && (model.indexLagging || model.indexFailed);

  const handleReindex = () =>
    executeFactAction(onReindex, model.canReindex, effectiveReindexing, setLocalReindexing, setLocalReindexError);
  const handleRepublish = () =>
    executeFactAction(onRepublishSpec, model.canRetrySpec, effectiveRepublishing, setLocalRepublishing);

  return (
    <section
      aria-label="Факты сдачи"
      data-completion-facts="true"
      data-completion-facts-compact={compact ? "true" : "false"}
      className={cn(
        "rounded-2xl border border-border bg-surface coss-panel",
        compact ? "p-2.5 space-y-2" : "p-3.5 space-y-2.5",
        className,
      )}
    >
      <div className="flex flex-wrap items-center justify-between gap-2 px-0.5">
        <span className="inline-flex items-center gap-1.5 text-[11px] font-semibold uppercase tracking-wider text-muted-foreground">
          <ShieldCheck className="size-3.5 text-foreground-secondary shrink-0" />
          Факты сдачи{taskCode ? ` · ${taskCode}` : ""}
        </span>
        {humanVerdict && <Badge variant="outline" mono>вердикт: {humanVerdict}</Badge>}
      </div>

      {showAcceptanceIntactNotice && (
        <div
          data-acceptance-intact-notice="true"
          className="flex items-start gap-2 rounded-xl border border-success-border/70 bg-success-bg/35 px-3 py-2 text-[11.5px] leading-snug text-success-fg"
        >
          <CheckCircle2 className="mt-0.5 size-3.5 shrink-0" />
          <span>
            {model.indexFailed
              ? "Приёмка кода остаётся в силе — сбой поискового индекса не отменяет сдачу."
              : "Приёмка кода остаётся в силе — в индексе предыдущая ревизия, доступна повторная индексация."}
          </span>
        </div>
      )}

      <div className="grid grid-cols-1 gap-2">
        <CodeFactRow fact={model.code} acceptanceInForce={model.acceptanceInForce} compact={compact} />
        <SpecFactRow
          fact={model.spec}
          canRetry={model.canRetrySpec}
          onRepublish={onRepublishSpec ? handleRepublish : undefined}
          busy={effectiveRepublishing}
          compact={compact}
        />
        <IndexFactRow
          fact={model.index}
          canReindex={model.canReindex}
          onReindex={onReindex ? handleReindex : undefined}
          busy={effectiveReindexing}
          actionError={effectiveReindexError}
          compact={compact}
        />
      </div>
    </section>
  );
}
