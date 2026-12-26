import {
  AlertTriangle, Bot, ChevronDown, ChevronRight, Database, Eye, HelpCircle,
  MapPin, Send, ShieldAlert, ShieldCheck, Sparkles, Trash2,
} from "lucide-react";
import * as React from "react";
import { resolveTaskDetailId } from "@/api/desk/detail";
import {
  isReviewSubthreadAccessDenied, isReviewSubthreadUnavailable,
  MAX_REVIEW_SUBTHREAD_QUESTION_CHARS, REVIEW_SUBTHREAD_SCOPES,
  type ReviewSubthreadHypothesis, type ReviewSubthreadObservedFact,
  type ReviewSubthreadScope, type ReviewSubthreadUnknown,
  useReviewSubthreadMutation,
} from "@/api/desk/review-subthread";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { EntityDiffTarget } from "@/features/stream/stream-diff-comments";
import { cn } from "@/lib/cn";
import { type Locale, useLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { normalizeDiffPath } from "./diff-flow-order";
import { computeHunkFingerprint, type DiffHunkOption, extractDiffFileHunks } from "./diff-hunk-notes-model";
import { type DiffReviewSubthreadLabels, getDiffReviewSubthreadLabels } from "./diff-review-subthread-labels";
import {
  buildReviewSubthreadRequestPayload, checkAnchorReadiness, formatAnchorSummary,
  formatGroundingSourceName, partitionObservedFacts, resolveDefaultScopeKind,
  resolveDefaultSubthreadFilePath, resolveSubthreadAnchorDraft,
  resolveSubthreadJumpTarget, type ReviewSubthreadAnchorDraft,
  type ReviewSubthreadExchange, shortSha, summarizeGroundingStatus,
} from "./diff-review-subthread-model";

export interface DiffReviewSubthreadPanelProps {
  entity: StreamEntity;
  activeTarget: EntityDiffTarget | null;
  diffFiles: readonly MockDiffFile[];
  isLive: boolean;
  activeFilePath?: string;
  onSelectLocation: (filePath: string, lineNum?: number) => void;
  locale?: Locale;
  defaultExpanded?: boolean;
  variant?: "inline" | "pocket";
  exchangesOverride?: readonly ReviewSubthreadExchange[];
  className?: string;
}

type SubthreadErrorKind = "access_denied" | "unavailable" | "generic" | null;

function resolveSubthreadTaskRef(entity: StreamEntity): string | null {
  return (
    resolveTaskDetailId(entity) ??
    entity.liveRef?.taskId?.trim() ??
    entity.inboxItem?.liveRef?.taskId?.trim() ??
    null
  );
}

function formatConfidenceLabel(note: string, labels: DiffReviewSubthreadLabels): string {
  if (note === "grounded") return labels.confidenceGrounded;
  if (note === "speculative") return labels.confidenceSpeculative;
  return labels.confidenceTentative;
}

function SubthreadPanelHeader({
  expanded, exchangeCount, labels, onToggleExpanded, onClear,
}: {
  expanded: boolean;
  exchangeCount: number;
  labels: DiffReviewSubthreadLabels;
  onToggleExpanded: () => void;
  onClear: () => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-1.5 sm:px-5">
      <button
        type="button" aria-expanded={expanded} data-toggle-review-subthread="true" onClick={onToggleExpanded}
        className="flex min-w-0 items-center gap-1.5 text-left text-xs font-medium text-foreground hover:text-foreground/80 cursor-pointer"
      >
        {expanded ? (
          <ChevronDown className="size-3.5 shrink-0 text-l2-fg" aria-hidden="true" />
        ) : (
          <ChevronRight className="size-3.5 shrink-0 text-l2-fg" aria-hidden="true" />
        )}
        <Bot className="size-3.5 shrink-0 text-l2-fg" aria-hidden="true" />
        <span className="truncate">{labels.panelTitle}</span>
        <span
          data-review-subthread-readonly-badge="true"
          className="inline-flex h-5 shrink-0 items-center gap-1 rounded-md border border-l2-border bg-l2-bg px-1.5 font-mono text-[10.5px] font-medium leading-none text-l2-fg"
        >
          {labels.readOnlyBadge}
        </span>
        <Badge variant="outline" mono data-review-subthread-ephemeral-badge="true">{labels.ephemeralBadge}</Badge>
        {exchangeCount > 0 && (
          <Badge variant="neutral" mono data-review-subthread-exchange-count={exchangeCount}>{exchangeCount}</Badge>
        )}
      </button>
      {exchangeCount > 0 && (
        <Button size="xs" variant="ghost" data-review-subthread-clear="true" onClick={onClear}>
          <Trash2 className="size-3" aria-hidden="true" />
          {labels.clearAction}
        </Button>
      )}
    </div>
  );
}

function SubthreadAnchorControls({
  scopeKind, diffFiles, filePath, hunks, selectedHunkId, draft, labels,
  onScopeChange, onFileChange, onHunkChange,
}: {
  scopeKind: ReviewSubthreadScope;
  diffFiles: readonly MockDiffFile[];
  filePath: string;
  hunks: readonly DiffHunkOption[];
  selectedHunkId: string;
  draft: ReviewSubthreadAnchorDraft;
  labels: DiffReviewSubthreadLabels;
  onScopeChange: (scope: ReviewSubthreadScope) => void;
  onFileChange: (path: string) => void;
  onHunkChange: (hunkId: string) => void;
}) {
  const fieldCls =
    "h-7 w-full rounded-md border border-border bg-surface px-2 font-mono text-[11px] text-foreground outline-none focus:border-l2-bar";
  const scopeLabels: Record<ReviewSubthreadScope, string> = {
    hunk: labels.scopeHunk, file: labels.scopeFile, decision_delta: labels.scopeDecisionDelta,
  };

  return (
    <div className="space-y-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div role="group" aria-label={labels.scopeLabel} className="flex flex-wrap items-center gap-1">
          {REVIEW_SUBTHREAD_SCOPES.map((scope) => (
            <button
              key={scope} type="button" data-review-subthread-scope={scope} aria-pressed={scopeKind === scope}
              onClick={() => onScopeChange(scope)}
              className={cn(
                "inline-flex items-center rounded-md border px-2 py-0.5 font-mono text-[11px] font-medium transition-colors cursor-pointer",
                scopeKind === scope
                  ? "border-l2-border bg-l2-bg text-l2-fg"
                  : "border-border-subtle bg-surface text-muted-foreground hover:text-foreground",
              )}
            >
              {scopeLabels[scope]}
            </button>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-1.5 font-mono text-[10.5px] text-muted-foreground">
          {draft.requestId && (
            <span data-review-subthread-anchor-request={draft.requestId}>
              {scopeKind === "decision_delta" && draft.compareRequestId
                ? `#${draft.compareRequestId} → #${draft.requestId}`
                : `#${draft.requestId}`}
            </span>
          )}
          {draft.treeSha && <span data-review-subthread-anchor-tree={shortSha(draft.treeSha)}>tree:{shortSha(draft.treeSha)}</span>}
        </div>
      </div>

      <div className={cn("grid grid-cols-1 gap-2", scopeKind === "hunk" ? "sm:grid-cols-2" : "")}>
        <label className="space-y-1">
          <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.fileLabel}</span>
          {diffFiles.length > 0 ? (
            <select value={filePath} onChange={(e) => onFileChange(e.target.value)} data-review-subthread-file-select="true" className={fieldCls}>
              {scopeKind === "decision_delta" && <option value="">{labels.allDeltaFilesOption}</option>}
              {diffFiles.map((file) => {
                const clean = normalizeDiffPath(file.filePath);
                return <option key={clean} value={clean}>{clean}</option>;
              })}
            </select>
          ) : (
            <input
              type="text" value={filePath} placeholder="path/to/file.ts"
              onInput={(e) => onFileChange(e.currentTarget.value)} onChange={(e) => onFileChange(e.target.value)}
              data-review-subthread-file-select="true" className={fieldCls}
            />
          )}
        </label>
        {scopeKind === "hunk" && (
          <label className="space-y-1">
            <span className="block text-[10.5px] font-medium text-muted-foreground">{labels.hunkLabel}</span>
            <select value={selectedHunkId} onChange={(e) => onHunkChange(e.target.value)} data-review-subthread-hunk-select="true" className={fieldCls}>
              <option value="">{labels.wholeFileOption}</option>
              {hunks.map((hunk) => <option key={hunk.id} value={hunk.id}>{hunk.hunkHeader}</option>)}
            </select>
          </label>
        )}
      </div>
    </div>
  );
}

function SubthreadGroundingStrip({ statusMap, labels }: { statusMap: Record<string, string>; labels: DiffReviewSubthreadLabels }) {
  const items = summarizeGroundingStatus(statusMap);
  if (items.length === 0) return null;
  return (
    <div data-review-subthread-grounding-status="true" className="flex flex-wrap items-center gap-1">
      <span className="mr-1 text-[10.5px] font-medium text-muted-foreground">{labels.groundingSourcesTitle}:</span>
      {items.map((item) => (
        <span
          key={item.key} data-grounding-source={item.key} data-grounding-state={item.status}
          className={cn(
            "inline-flex items-center gap-1 rounded border px-1.5 py-0.5 font-mono text-[10px] leading-none",
            item.observed ? "border-success-border bg-success-bg/50 text-success-fg" : "border-dashed border-warning-border bg-warning-bg/35 text-warning-fg",
          )}
        >
          <span>{item.displayName}</span>
          <span className="opacity-75">· {item.observed ? labels.statusObserved : labels.statusNotObserved}</span>
        </span>
      ))}
    </div>
  );
}

function SubthreadObservedFactsBlock({
  facts, dryRun, labels,
}: {
  facts: readonly ReviewSubthreadObservedFact[];
  dryRun: boolean;
  labels: DiffReviewSubthreadLabels;
}) {
  const [showAll, setShowAll] = React.useState(dryRun);
  const { cited, uncited } = React.useMemo(() => partitionObservedFacts(facts), [facts]);
  if (facts.length === 0) return null;
  const hasSplit = !dryRun && cited.length > 0 && uncited.length > 0;
  const visibleFacts = showAll || dryRun || cited.length === 0 ? facts : cited;

  return (
    <div data-review-subthread-facts="true" data-epistemic-class="observed_fact" className="space-y-1.5 rounded-md border border-success-border/70 bg-success-bg/20 p-2">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-1.5 text-[11px] font-semibold text-success-fg">
          <Database className="size-3 shrink-0" aria-hidden="true" />
          <span>{labels.observedFactsTitle}</span>
          <Badge variant="success" mono>{facts.length}</Badge>
        </div>
        {hasSplit && (
          <button
            type="button" data-review-subthread-toggle-facts="true" onClick={() => setShowAll((prev) => !prev)}
            className="text-[10.5px] font-medium text-muted-foreground hover:text-foreground cursor-pointer"
          >
            {showAll ? labels.showCitedOnlyAction : `${labels.showAllFactsAction} (${facts.length})`}
          </button>
        )}
      </div>
      <ul className="space-y-1">
        {visibleFacts.map((fact) => (
          <li key={fact.id} data-observed-fact-id={fact.id} data-observed-fact-cited={fact.cited ? "true" : "false"} className="flex flex-wrap items-baseline gap-1.5 text-[11.5px] leading-snug text-foreground">
            <span className="rounded border border-success-border/60 bg-surface px-1 py-0.5 font-mono text-[10px] font-semibold text-success-fg">{fact.id}</span>
            <span className="font-mono text-[10px] text-muted-foreground">[{formatGroundingSourceName(fact.source)}]</span>
            {fact.cited && <Badge variant="success" mono>{labels.citedBadge}</Badge>}
            <span className="min-w-0 break-words">{fact.statement}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

function SubthreadHypothesesBlock({ hypotheses, labels }: { hypotheses: readonly ReviewSubthreadHypothesis[]; labels: DiffReviewSubthreadLabels }) {
  return (
    <div data-review-subthread-hypotheses="true" data-epistemic-class="agent_hypothesis" className="space-y-1.5 rounded-md border border-dashed border-l2-border bg-l2-bg/30 p-2">
      <div className="flex items-center gap-1.5 text-[11px] font-semibold text-l2-fg">
        <Sparkles className="size-3 shrink-0" aria-hidden="true" />
        <span>{labels.hypothesesTitle}</span>
        {hypotheses.length > 0 && <span className="rounded border border-l2-border bg-l2-bg px-1.5 py-0.5 font-mono text-[10px]">{hypotheses.length}</span>}
      </div>
      {hypotheses.length === 0 ? (
        <p className="text-[11px] text-muted-foreground">{labels.noHypothesesHint}</p>
      ) : (
        <ul className="space-y-1.5">
          {hypotheses.map((hyp, idx) => (
            <li key={`${hyp.confidence_note}-${idx}`} data-agent-hypothesis-confidence={hyp.confidence_note} className="space-y-1 rounded border border-l2-border/50 bg-surface/80 px-2 py-1.5 text-[11.5px] leading-snug text-foreground">
              <p className="break-words">{hyp.statement}</p>
              <div className="flex flex-wrap items-center gap-1">
                <span className="rounded border border-l2-border bg-l2-bg px-1.5 py-0.5 font-mono text-[10px] text-l2-fg">
                  {formatConfidenceLabel(hyp.confidence_note, labels)}
                </span>
                {hyp.grounded_by.map((factId) => (
                  <span key={factId} data-hypothesis-grounded-by={factId} className="rounded border border-success-border/60 bg-success-bg/40 px-1 py-0.5 font-mono text-[10px] text-success-fg">
                    {factId}
                  </span>
                ))}
              </div>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function SubthreadUnknownsBlock({ unknowns, labels }: { unknowns: readonly ReviewSubthreadUnknown[]; labels: DiffReviewSubthreadLabels }) {
  if (unknowns.length === 0) return null;
  return (
    <div data-review-subthread-unknowns="true" className="space-y-1.5 rounded-md border border-warning-border/80 bg-warning-bg/30 p-2">
      <div className="flex items-center gap-1.5 text-[11px] font-semibold text-warning-fg">
        <HelpCircle className="size-3 shrink-0" aria-hidden="true" />
        <span>{labels.unknownsTitle}</span>
        <Badge variant="warning" mono>{unknowns.length}</Badge>
      </div>
      <ul className="space-y-1">
        {unknowns.map((item, idx) => (
          <li key={`${item.topic}-${idx}`} data-review-subthread-unknown-status={item.status} className="flex flex-wrap items-baseline gap-1.5 text-[11.5px] leading-snug text-foreground">
            <Badge variant="warning" mono>{item.status === "not_observed" ? labels.statusNotObserved : labels.statusUnknown}</Badge>
            <span className="font-mono text-[10.5px] font-semibold text-foreground-secondary">{item.topic}</span>
            <span className="font-mono text-[10px] text-muted-foreground">({item.source})</span>
            <span className="min-w-0 break-words text-muted-foreground">— {item.reason}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

function SubthreadExchangeCard({
  exchange, diffFiles, labels, onSelectLocation,
}: {
  exchange: ReviewSubthreadExchange;
  diffFiles: readonly MockDiffFile[];
  labels: DiffReviewSubthreadLabels;
  onSelectLocation: (filePath: string, lineNum?: number) => void;
}) {
  const { response } = exchange;
  const anchorText = formatAnchorSummary(response.anchor, labels.wholeFileOption);
  const jumpTarget = resolveSubthreadJumpTarget(response.anchor, diffFiles);

  return (
    <article
      data-review-subthread-exchange={exchange.id}
      data-review-subthread-scope-result={response.anchor.scope_kind}
      data-review-subthread-zero-tool={response.zero_tool_verified ? "true" : "false"}
      data-review-subthread-private-excluded={response.private_notes_excluded ? "true" : "false"}
      className="space-y-2 rounded-lg border border-l2-border/80 bg-surface p-2.5"
    >
      <div className="flex flex-wrap items-start justify-between gap-2 border-b border-border-subtle pb-1.5">
        <div className="min-w-0 space-y-1">
          <p data-review-subthread-question="true" className="text-xs font-medium text-foreground break-words">{exchange.question}</p>
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="rounded bg-surface-subtle px-1.5 py-0.5 font-mono text-[10.5px] text-muted-foreground">{anchorText}</span>
            {exchange.dryRun && <Badge variant="outline" mono data-review-subthread-dry-run-result="true">{labels.dryRunBadge}</Badge>}
          </div>
        </div>
        {jumpTarget && (
          <Button size="xs" variant="ghost" data-review-subthread-jump="true" onClick={() => onSelectLocation(jumpTarget.filePath, jumpTarget.lineNum)}>
            <MapPin className="size-3" aria-hidden="true" />
            {labels.jumpToAnchorAction}
          </Button>
        )}
      </div>

      <div data-review-subthread-summary="true" className="space-y-0.5 text-xs text-foreground">
        <div className="text-[10.5px] font-semibold uppercase tracking-wide text-muted-foreground">{labels.summaryTitle}</div>
        <p className="leading-relaxed break-words">{response.summary}</p>
      </div>

      <SubthreadGroundingStrip statusMap={response.grounding_status} labels={labels} />
      <SubthreadObservedFactsBlock facts={response.observed_facts} dryRun={exchange.dryRun} labels={labels} />
      <SubthreadHypothesesBlock hypotheses={response.agent_hypotheses} labels={labels} />
      <SubthreadUnknownsBlock unknowns={response.unknowns} labels={labels} />
    </article>
  );
}

function useSubthreadAnchorState(activeTarget: EntityDiffTarget | null, diffFiles: readonly MockDiffFile[], activeFilePath?: string) {
  const [scopeKind, setScopeKind] = React.useState<ReviewSubthreadScope>(() =>
    resolveDefaultScopeKind(activeTarget, diffFiles, activeFilePath),
  );
  const [filePath, setFilePath] = React.useState<string>(() => resolveDefaultSubthreadFilePath(diffFiles, activeFilePath));
  const selectedFile = React.useMemo(
    () => diffFiles.find((file) => normalizeDiffPath(file.filePath) === filePath),
    [diffFiles, filePath],
  );
  const hunks = React.useMemo<DiffHunkOption[]>(() => (selectedFile ? extractDiffFileHunks(selectedFile) : []), [selectedFile]);
  const [selectedHunkId, setSelectedHunkId] = React.useState<string>(() => hunks[0]?.id ?? "");
  const prevTargetIdRef = React.useRef(activeTarget?.id ?? null);

  React.useEffect(() => {
    const nextTargetId = activeTarget?.id ?? null;
    if (prevTargetIdRef.current !== nextTargetId) {
      prevTargetIdRef.current = nextTargetId;
      setScopeKind(resolveDefaultScopeKind(activeTarget, diffFiles, activeFilePath));
    }
  }, [activeTarget, diffFiles, activeFilePath]);

  React.useEffect(() => {
    if (scopeKind !== "decision_delta" && !filePath && diffFiles.length > 0) {
      setFilePath(resolveDefaultSubthreadFilePath(diffFiles, activeFilePath));
    }
  }, [scopeKind, filePath, diffFiles, activeFilePath]);

  React.useEffect(() => {
    if (hunks.length === 0) setSelectedHunkId("");
    else if (!hunks.some((h) => h.id === selectedHunkId)) setSelectedHunkId(hunks[0].id);
  }, [hunks, selectedHunkId]);

  const draft = React.useMemo(
    () => resolveSubthreadAnchorDraft({ scopeKind, activeTarget, filePath, hunks, selectedHunkId }),
    [scopeKind, activeTarget, filePath, hunks, selectedHunkId],
  );
  const readiness = React.useMemo(() => checkAnchorReadiness(draft), [draft]);
  return { scopeKind, setScopeKind, filePath, setFilePath, hunks, selectedHunkId, setSelectedHunkId, draft, readiness };
}

function useDiffReviewSubthreadController({
  entityCode, taskRef, activeTarget, diffFiles, activeFilePath, exchangesOverride, labels,
}: {
  entityCode: string;
  taskRef: string | null;
  activeTarget: EntityDiffTarget | null;
  diffFiles: readonly MockDiffFile[];
  activeFilePath?: string;
  exchangesOverride?: readonly ReviewSubthreadExchange[];
  labels: DiffReviewSubthreadLabels;
}) {
  const anchor = useSubthreadAnchorState(activeTarget, diffFiles, activeFilePath);
  const [question, setQuestion] = React.useState("");
  const [localExchanges, setLocalExchanges] = React.useState<ReviewSubthreadExchange[]>([]);
  const [errorKind, setErrorKind] = React.useState<SubthreadErrorKind>(null);
  const [errorMessage, setErrorMessage] = React.useState<string | null>(null);
  const seqRef = React.useRef(0);
  const prevEntityRef = React.useRef(entityCode);
  const mutation = useReviewSubthreadMutation(taskRef);
  const exchanges = exchangesOverride ?? localExchanges;

  React.useEffect(() => {
    if (prevEntityRef.current !== entityCode) {
      prevEntityRef.current = entityCode;
      setLocalExchanges([]);
      setQuestion("");
      setErrorKind(null);
      setErrorMessage(null);
    }
  }, [entityCode]);

  const submitQuestion = React.useCallback(
    async (dryRun: boolean) => {
      const trimmed = question.trim();
      if (!trimmed || !taskRef || !anchor.readiness.ok || mutation.isPending) return;
      setErrorKind(null);
      setErrorMessage(null);
      try {
        const chosenHunk = anchor.scopeKind === "hunk" ? anchor.hunks.find((h) => h.id === anchor.selectedHunkId) : undefined;
        const fingerprint = chosenHunk ? await computeHunkFingerprint(chosenHunk.contextText) : "";
        const payload = buildReviewSubthreadRequestPayload({
          draft: anchor.draft, question: trimmed, exchanges, dryRun, hunkFingerprint: fingerprint || undefined,
        });
        const response = await mutation.mutateAsync(payload);
        seqRef.current += 1;
        setLocalExchanges((prev) => [
          ...prev,
          { id: `subthread-${seqRef.current}`, question: trimmed, dryRun, response, createdAt: new Date().toISOString() },
        ]);
        setQuestion("");
      } catch (err) {
        if (isReviewSubthreadAccessDenied(err)) { setErrorKind("access_denied"); setErrorMessage(labels.accessDenied); }
        else if (isReviewSubthreadUnavailable(err)) { setErrorKind("unavailable"); setErrorMessage(labels.serviceUnavailable); }
        else { setErrorKind("generic"); setErrorMessage(err instanceof Error && err.message.trim() ? err.message : labels.errorGeneric); }
      }
    },
    [question, taskRef, anchor, mutation, exchanges, labels],
  );

  return {
    ...anchor, question, setQuestion, exchanges, isPending: mutation.isPending, errorKind, errorMessage, submitQuestion,
    clearExchanges: () => { setLocalExchanges([]); setErrorKind(null); setErrorMessage(null); },
  };
}

function SubthreadErrorBanner({ errorKind, errorMessage }: { errorKind: SubthreadErrorKind; errorMessage: string | null }) {
  if (!errorKind || !errorMessage) return null;
  if (errorKind === "access_denied" || errorKind === "unavailable") {
    const isDenied = errorKind === "access_denied";
    return (
      <div
        role="alert" data-review-subthread-access-denied={isDenied ? "true" : undefined} data-review-subthread-unavailable={!isDenied ? "true" : undefined}
        className="flex items-center gap-2 rounded-lg border border-warning-border bg-warning-bg/40 px-2.5 py-2 text-xs text-warning-fg"
      >
        {isDenied ? <ShieldAlert className="size-3.5 shrink-0" aria-hidden="true" /> : <AlertTriangle className="size-3.5 shrink-0" aria-hidden="true" />}
        <span>{errorMessage}</span>
      </div>
    );
  }
  return (
    <div role="alert" data-review-subthread-error="true" className="rounded-lg border border-danger-border bg-danger-bg/50 px-2.5 py-1.5 text-xs text-danger-fg">
      {errorMessage}
    </div>
  );
}

export function DiffReviewSubthreadPanel({
  entity, activeTarget, diffFiles, isLive, activeFilePath, onSelectLocation,
  locale: localeProp, defaultExpanded = false, variant = "inline", exchangesOverride, className,
}: DiffReviewSubthreadPanelProps) {
  const [ctxLocale] = useLocale();
  const labels = getDiffReviewSubthreadLabels(localeProp ?? ctxLocale);
  const taskRef = resolveSubthreadTaskRef(entity);
  const [expanded, setExpanded] = React.useState(defaultExpanded);
  const ctrl = useDiffReviewSubthreadController({
    entityCode: entity.code, taskRef, activeTarget, diffFiles, activeFilePath, exchangesOverride, labels,
  });

  if (!taskRef && exchangesOverride === undefined) return null;
  const isPocket = variant === "pocket";
  const showBody = isPocket || expanded;
  const canSubmit = isLive && Boolean(taskRef) && ctrl.readiness.ok && ctrl.question.trim().length > 0 && !ctrl.isPending;

  return (
    <section
      aria-label={labels.panelAriaLabel} data-diff-review-subthread-panel="true"
      data-review-subthread-variant={variant}
      data-review-subthread-mode="read-only-advisor" data-review-subthread-private-excluded="true"
      className={cn(
        isPocket ? "min-w-0" : "shrink-0 border-b border-l2-border/70 border-l-2 border-l-l2-bar bg-l2-bg/20",
        className,
      )}
    >
      {!isPocket && (
        <SubthreadPanelHeader
          expanded={expanded} exchangeCount={ctrl.exchanges.length} labels={labels}
          onToggleExpanded={() => setExpanded((prev) => !prev)} onClear={ctrl.clearExchanges}
        />
      )}
      {showBody && (
        <div
          data-review-subthread-body="true"
          className={cn(
            "space-y-2.5",
            !isPocket && "max-h-[42vh] overflow-y-auto border-t border-l2-border/50 px-4 py-2.5 sm:px-5",
          )}
        >
          {!isPocket && (
            <div data-review-subthread-isolation-banner="true" className="flex flex-wrap items-center gap-1.5 rounded-md border border-l2-border/70 bg-surface/75 px-2.5 py-1.5 text-[11px] text-muted-foreground">
              <ShieldCheck className="size-3.5 shrink-0 text-l2-fg" aria-hidden="true" />
              <span className="font-mono text-[10.5px] font-semibold text-l2-fg">{labels.privateExcludedBadge}</span>
              <span className="min-w-0 flex-1">{labels.advisorBoundaryHint}</span>
            </div>
          )}

          <SubthreadErrorBanner errorKind={ctrl.errorKind} errorMessage={ctrl.errorMessage} />

          <form
            data-review-subthread-form="true"
            onSubmit={(e) => { e.preventDefault(); void ctrl.submitQuestion(false); }}
            className={cn("space-y-2", isPocket ? "border-b border-border-subtle pb-2.5" : "rounded-lg border border-l2-border/70 bg-surface p-2.5")}
          >
            <SubthreadAnchorControls
              scopeKind={ctrl.scopeKind} diffFiles={diffFiles} filePath={ctrl.filePath}
              hunks={ctrl.hunks} selectedHunkId={ctrl.selectedHunkId} draft={ctrl.draft} labels={labels}
              onScopeChange={ctrl.setScopeKind} onFileChange={ctrl.setFilePath} onHunkChange={ctrl.setSelectedHunkId}
            />
            {!ctrl.readiness.ok && ctrl.readiness.reason === "missing_snapshot" && (
              <p data-review-subthread-missing-snapshot="true" className="text-[11px] text-warning-fg">{labels.missingSnapshotHint}</p>
            )}
            <textarea
              value={ctrl.question} maxLength={MAX_REVIEW_SUBTHREAD_QUESTION_CHARS} rows={2}
              placeholder={labels.questionPlaceholder} data-review-subthread-question-input="true"
              onInput={(e) => ctrl.setQuestion(e.currentTarget.value)} onChange={(e) => ctrl.setQuestion(e.target.value)}
              className="w-full rounded-md border border-border bg-surface px-2 py-1.5 text-xs text-foreground outline-none focus:border-l2-bar"
            />
            <div className="flex flex-wrap items-center justify-end gap-1.5">
              {isPocket && ctrl.exchanges.length > 0 && (
                <Button size="xs" variant="ghost" data-review-subthread-clear="true" onClick={ctrl.clearExchanges} className="mr-auto">
                  <Trash2 className="size-3" aria-hidden="true" />
                  {labels.clearAction}
                </Button>
              )}
              <Button size="xs" variant="outline" disabled={!canSubmit} data-review-subthread-dry-run="true" onClick={() => void ctrl.submitQuestion(true)}>
                <Eye className="size-3" aria-hidden="true" />
                {labels.dryRunAction}
              </Button>
              <Button type="submit" size="xs" variant="primary" disabled={!canSubmit} data-review-subthread-submit="true">
                <Send className="size-3" aria-hidden="true" />
                {labels.askAction}
              </Button>
            </div>
          </form>

          {ctrl.isPending && <p data-review-subthread-loading="true" className="text-xs text-l2-fg">{labels.loadingLabel}</p>}
          {ctrl.exchanges.length === 0 ? (
            <p data-review-subthread-empty="true" className="text-xs text-muted-foreground">{labels.emptyState}</p>
          ) : (
            <div className="space-y-2.5">
              {ctrl.exchanges.map((exchange) => (
                <SubthreadExchangeCard
                  key={exchange.id} exchange={exchange} diffFiles={diffFiles}
                  labels={labels} onSelectLocation={onSelectLocation}
                />
              ))}
            </div>
          )}
        </div>
      )}
    </section>
  );
}
