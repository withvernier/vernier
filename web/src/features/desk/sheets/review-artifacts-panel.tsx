import { useQuickLookTrigger } from "@/components/ui/file-preview";
import * as React from "react";
import {
  AlertTriangle, Check, ChevronDown, ChevronRight, Columns2, Copy,
  Image as ImageIcon, ShieldCheck, Terminal, X, ZoomIn,
} from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { VirtualList } from "@/components/ui/virtual-list";
import { useClipboard } from "@/components/ui/use-clipboard";
import { cn } from "@/lib/cn";
import { plural, t, useT } from "@/lib/i18n";
import {
  type ArtifactTextLoadState,
  buildPanelSummary,
  classifyLogLine,
  createArtifactTextLoader,
  fetchReviewArtifactsBatch,
  findBeforeAfterPair,
  formatArtifactBytes,
  formatArtifactCaption,
  isArtifactStale,
  isSafeArtifactUrl,
  type LightboxViewMode,
  logKindLabelOf,
  normalizeRequestIds,
  normalizeTerminalLogLines,
  partitionAndOrderLogArtifacts,
  resolveExpectedTreeSha,
  type ReviewArtifact,
  variantLabelOf,
} from "./review-artifacts-model";
import { ArtifactMetaRow, ScreenshotLightbox } from "./screenshot-lightbox";

export {
  type ArtifactCaptionVerdict,
  type ArtifactTextLoadState,
  type BeforeAfterPair,
  classifyLogLine,
  createArtifactTextLoader,
  fetchReviewArtifacts,
  fetchReviewArtifactsBatch,
  fetchReviewArtifactText,
  findBeforeAfterPair,
  formatArtifactBytes,
  formatArtifactCaption,
  type FormattedArtifactCaption,
  isArtifactStale,
  isSafeArtifactUrl,
  type LightboxViewMode,
  type LogLineTone,
  type PartitionedLogArtifacts,
  partitionAndOrderLogArtifacts,
  type ReviewArtifact,
  type ReviewArtifactKind,
  type ReviewArtifactProvenance,
  type ReviewArtifactsResponse,
  type ReviewArtifactVariant,
} from "./review-artifacts-model";
export { ScreenshotLightbox } from "./screenshot-lightbox";

function ScreenshotThumbnailCard({ artifact, expectedTreeSha, hasPair, onOpen }: {
  artifact: ReviewArtifact; expectedTreeSha?: string | null; hasPair: boolean; onOpen: (artifact: ReviewArtifact) => void;
}) {
  const trigger = useQuickLookTrigger(() => onOpen(artifact));
  const safeUrl = isSafeArtifactUrl(artifact.content_url) ? artifact.content_url : "";
  const variantLabel = artifact.variant ? variantLabelOf(artifact.variant) : "";
  const title = artifact.caption.trim() || t("sheet.artifactsScreenshotNum", { id: artifact.id });
  return (
    <div data-artifact-card={artifact.id} data-artifact-kind="screenshot" className="group space-y-1.5">
      <button type="button" {...trigger} onClick={() => onOpen(artifact)} data-artifact-open={artifact.id} aria-label={t("sheet.artifactsOpenScreenshotAria", { title })}
        className="relative block aspect-video w-full overflow-hidden rounded-lg bg-surface-subtle/60 text-left ring-1 ring-inset ring-border-subtle/75 cursor-pointer focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-[var(--ring)]">
        {safeUrl ? <img src={safeUrl} alt={title} loading="lazy" className="h-full w-full object-cover transition-transform duration-200 group-hover:scale-[1.02]" />
          : <div className="flex h-full w-full items-center justify-center text-muted-foreground"><ImageIcon className="size-5 opacity-50" /></div>}
        <div className="absolute left-2 top-2 flex flex-wrap items-center gap-1">
          {variantLabel && <Badge variant="default" data-artifact-variant={artifact.variant}>{variantLabel}</Badge>}
          {hasPair && <Badge variant="info" data-artifact-has-pair="true"><Columns2 className="size-3" />{t("sheet.artifactsCompare")}</Badge>}
        </div>
        <span className="pointer-events-none absolute right-2 bottom-2 inline-flex items-center gap-1 rounded-md border border-border/80 bg-surface/90 px-1.5 py-0.5 text-[10.5px] font-medium text-foreground opacity-0 shadow-sm transition-opacity group-hover:opacity-100">
          <ZoomIn className="size-3" />{t("sheet.artifactsZoom")}
        </span>
      </button>
      <div className="space-y-0.5 px-0.5">
        <div className="flex items-start justify-between gap-2">
          <p className="min-w-0 truncate text-[12px] font-medium text-foreground" title={title}>{title}</p>
          <span className="shrink-0 font-mono text-[10.5px] text-muted-foreground tabular-nums">{formatArtifactBytes(artifact.size_bytes)}</span>
        </div>
        <ArtifactMetaRow artifact={artifact} expectedTreeSha={expectedTreeSha} />
      </div>
    </div>
  );
}

function LogOutputViewer({ artifactId, mediaType, content, copied, onCopy }: {
  artifactId: number; mediaType: string; content: string; copied: boolean; onCopy: () => void;
}) {
  const tr = useT();
  const lines = React.useMemo(() => normalizeTerminalLogLines(content), [content]);
  const linesLabel = plural(lines.length, {
    one: tr("sheet.artifactsLinesCountOne"),
    few: tr("sheet.artifactsLinesCountFew"),
    many: tr("sheet.artifactsLinesCountMany"),
    other: tr("sheet.artifactsLinesCountMany"),
  });
  const renderLine = React.useCallback((line: string) => {
    const tone = classifyLogLine(line);
    return (
      <span data-log-line-tone={tone} className={cn("block min-w-max whitespace-pre rounded-xs px-1",
        tone === "error" && "bg-danger-bg/45 text-danger-fg", tone === "pass" && "bg-success-bg/40 text-success-fg", tone === "normal" && "text-foreground-secondary",
      )}>{line || " "}</span>
    );
  }, []);
  return (
    <>
      <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="font-mono">{mediaType || "text/plain"} · {linesLabel}</span>
        <Button variant="ghost" size="xs" onClick={onCopy}>
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}{copied ? tr("common.copied") : tr("common.copy")}
        </Button>
      </div>
      <VirtualList as="pre" items={lines} estimateSize={20} threshold={150} overscan={20} measureDynamic
        maxHeightClassName="max-h-80" data-artifact-log-output={artifactId} renderItem={renderLine}
        className="overflow-x-auto overflow-y-auto whitespace-pre rounded-lg bg-surface-subtle/55 p-2.5 font-mono text-[11.5px] leading-relaxed" />
    </>
  );
}

export function ArtifactLogItem({
  artifact, expectedTreeSha, preloadedText, defaultExpanded = false,
}: {
  artifact: ReviewArtifact; expectedTreeSha?: string | null; preloadedText?: string; defaultExpanded?: boolean;
}) {
  const [open, setOpen] = React.useState(defaultExpanded);
  const [retrySeq, setRetrySeq] = React.useState(0);
  const [textState, setTextState] = React.useState<ArtifactTextLoadState>(() => ({ content: preloadedText, loading: false, error: null }));
  const loaderRef = React.useRef<ReturnType<typeof createArtifactTextLoader> | null>(null);
  const lastRetryRef = React.useRef(0);
  if (!loaderRef.current) loaderRef.current = createArtifactTextLoader();

  React.useEffect(() => {
    loaderRef.current?.reset();
    setTextState({ content: preloadedText, loading: false, error: null });
  }, [artifact.content_url, preloadedText]);
  React.useEffect(() => {
    if (!open || preloadedText !== undefined) return;
    const forceRetry = retrySeq !== lastRetryRef.current;
    lastRetryRef.current = retrySeq;
    return loaderRef.current?.load(artifact.content_url, setTextState, forceRetry);
  }, [open, artifact.content_url, preloadedText, retrySeq]);

  const { content, loading, error } = textState;
  const kindLabel = artifact.kind !== "screenshot" ? logKindLabelOf(artifact.kind) : logKindLabelOf("command_log");
  const formatted = formatArtifactCaption(artifact.caption);
  const displayTitle = formatted.text || `${kindLabel} #${artifact.id}`;
  const rawTitle = artifact.caption.trim() || displayTitle;
  const isFail = formatted.verdict === "fail";
  const isPass = formatted.verdict === "pass";
  const { copied, copy: handleCopy } = useClipboard(content, 1600);

  return (
    <div data-artifact-card={artifact.id} data-artifact-kind={artifact.kind} className="bg-surface">
      <button type="button" onClick={() => setOpen((prev) => !prev)} aria-expanded={open}
        className="flex w-full items-start gap-2.5 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer">
        <span aria-hidden="true" data-artifact-verdict={formatted.verdict} className={cn("mt-0.5 grid size-4 shrink-0 place-items-center rounded-full",
          isFail
            ? "bg-danger-bg/70 text-danger-fg"
            : isPass
              ? "bg-success-bg/70 text-success-fg"
              : "bg-surface-subtle text-muted-foreground",
        )}>{isFail ? <X className="size-2.5" /> : isPass ? <Check className="size-2.5" /> : <Terminal className="size-2.5" />}</span>
        <div className="min-w-0 flex-1 space-y-0.5">
          <p data-artifact-caption={artifact.id} title={rawTitle} className="text-[12.5px] font-medium leading-snug text-foreground line-clamp-2 break-words">{displayTitle}</p>
          <ArtifactMetaRow artifact={artifact} expectedTreeSha={expectedTreeSha} kindLabel={kindLabel} />
        </div>
        <div className="mt-0.5 flex shrink-0 items-center gap-1.5 text-muted-foreground">
          <span className="font-mono text-[10.5px] tabular-nums">{formatArtifactBytes(artifact.size_bytes)}</span>
          {open ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
        </div>
      </button>
      <SmoothCollapse open={open}>
        <div className="space-y-2 border-t border-border-subtle/70 bg-surface-subtle/20 px-3.5 py-2.5">
          {loading && <p className="font-mono text-[11.5px] text-muted-foreground">{t("sheet.artifactsLoadingOutput")}</p>}
          {error && <div className="flex items-center justify-between gap-2"><p className="text-[12px] text-warning-fg">{error}</p><Button variant="ghost" size="xs" onClick={() => setRetrySeq((n) => n + 1)}>{t("common.retry")}</Button></div>}
          {content !== undefined && <LogOutputViewer artifactId={artifact.id} mediaType={artifact.media_type} content={content} copied={copied} onCopy={handleCopy} />}
        </div>
      </SmoothCollapse>
    </div>
  );
}

function SupersededAttemptsGroup({ items, renderItem, defaultOpen = false }: {
  items: readonly ReviewArtifact[]; renderItem: (item: ReviewArtifact) => React.ReactNode; defaultOpen?: boolean;
}) {
  const [open, setOpen] = React.useState(defaultOpen);
  if (items.length === 0) return null;
  return (
    <div data-artifact-superseded-group="true" data-artifact-superseded-count={items.length} className="bg-surface-subtle/20">
      <button type="button" onClick={() => setOpen((prev) => !prev)} aria-expanded={open} data-artifact-superseded-toggle="true"
        className="flex w-full items-center justify-between gap-2 px-3.5 py-2 text-left text-[11.5px] font-medium text-muted-foreground transition-colors hover:bg-surface-subtle/50 hover:text-foreground cursor-pointer">
        <span className="inline-flex items-center gap-1.5">
          {open ? <ChevronDown className="size-3.5 shrink-0" /> : <ChevronRight className="size-3.5 shrink-0" />}
          <span>{t("sheet.artifactsSuperseded", { count: items.length })}</span>
        </span>
        <span className="text-[11px] font-normal text-muted-foreground">{t("sheet.artifactsSupersededHint")}</span>
      </button>
      <SmoothCollapse open={open}>
        {open && <div data-artifact-superseded-list="true" className="divide-y divide-border-subtle/75 border-t border-border-subtle/70">{items.map(renderItem)}</div>}
      </SmoothCollapse>
    </div>
  );
}

export interface ReviewArtifactsPanelProps {
  requestId?: number | null; requestIds?: readonly number[];
  expectedTreeSha?: string | null; expectedTreeShaByRequest?: Readonly<Record<number, string>>;
  expectedTreeShaByPart?: Readonly<Record<string, string>>;
  initialArtifacts?: ReviewArtifact[]; preloadedContent?: Record<number, string>;
  defaultExpandedLogIds?: number[]; defaultSupersededExpanded?: boolean;
  defaultLightboxArtifactId?: number | null; defaultLightboxMode?: LightboxViewMode; className?: string;
}

export const ReviewArtifactsPanel = React.memo(function ReviewArtifactsPanel({
  requestId, requestIds, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart, initialArtifacts,
  preloadedContent, defaultExpandedLogIds, defaultSupersededExpanded = false,
  defaultLightboxArtifactId = null, defaultLightboxMode, className,
}: ReviewArtifactsPanelProps) {
  const tr = useT();
  const requestIdsKey = React.useMemo(() => normalizeRequestIds(requestId, requestIds).join(","), [requestId, requestIds]);
  const [artifacts, setArtifacts] = React.useState<ReviewArtifact[]>(initialArtifacts ?? []);
  const [lightboxId, setLightboxId] = React.useState<number | null>(defaultLightboxArtifactId);
  const prevRequestIdsRef = React.useRef<Set<number>>(new Set());

  React.useEffect(() => {
    if (initialArtifacts !== undefined) { setArtifacts(initialArtifacts); return; }
    if (!requestIdsKey) { prevRequestIdsRef.current = new Set(); setArtifacts([]); return; }
    const ids = requestIdsKey.split(",").map(Number);
    const sameEntity = ids.some((id) => prevRequestIdsRef.current.has(id));
    const hadPrev = prevRequestIdsRef.current.size > 0;
    prevRequestIdsRef.current = new Set(ids);
    if (hadPrev && !sameEntity) setArtifacts([]);
    let cancelled = false;
    void fetchReviewArtifactsBatch(ids).then((loaded) => { if (!cancelled) setArtifacts(loaded); });
    return () => { cancelled = true; };
  }, [initialArtifacts, requestIdsKey]);

  const expectedFor = React.useCallback((a: ReviewArtifact) => resolveExpectedTreeSha(a, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart),
    [expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart]);
  const screenshots = React.useMemo(() => artifacts.filter((a) => a.kind === "screenshot").sort((a, b) => {
    const diff = Number(isArtifactStale(a, expectedFor(a))) - Number(isArtifactStale(b, expectedFor(b)));
    return diff !== 0 ? diff : a.id - b.id;
  }), [artifacts, expectedFor]);
  const logGroups = React.useMemo(
    () => partitionAndOrderLogArtifacts(artifacts.filter((a) => a.kind !== "screenshot"), expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart),
    [artifacts, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart],
  );
  const expandedSet = React.useMemo(() => new Set(defaultExpandedLogIds ?? []), [defaultExpandedLogIds]);
  const summary = React.useMemo(() => buildPanelSummary(artifacts, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart), [artifacts, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart, tr]);
  if (artifacts.length === 0) return null;

  const lightboxArtifact = lightboxId != null ? screenshots.find((s) => s.id === lightboxId) ?? null : null;
  const lightboxPair = lightboxArtifact ? findBeforeAfterPair(lightboxArtifact, screenshots) : null;
  const renderLogItem = (logItem: ReviewArtifact) => (
    <ArtifactLogItem key={logItem.id} artifact={logItem} expectedTreeSha={expectedFor(logItem)}
      preloadedText={preloadedContent?.[logItem.id]} defaultExpanded={expandedSet.has(logItem.id)} />
  );
  const metaNode = (summary.headerMeta || summary.staleCount > 0) ? (
    <>
      {summary.headerMeta && <span data-artifacts-summary="true">{summary.headerMeta}</span>}
      {summary.staleCount > 0 && <Badge variant="warning" data-artifacts-stale-summary="true"><AlertTriangle className="size-3" />{tr("sheet.artifactsStaleSummary")}</Badge>}
    </>
  ) : undefined;
  return (
    <>
      <DisclosureSection aria-label={tr("sheet.artifactsTitle")} data-review-artifacts={requestIdsKey || "static"}
        icon={<ShieldCheck className="size-3.5 text-foreground-secondary" />} title={tr("sheet.artifactsTitle")}
        count={artifacts.length} meta={metaNode} defaultOpen className={className}>
        {screenshots.length > 0 && (
          <div data-artifact-gallery="true" className="grid grid-cols-1 gap-3 p-3.5 sm:grid-cols-2">
            {screenshots.map((shot) => (
              <ScreenshotThumbnailCard key={shot.id} artifact={shot} expectedTreeSha={expectedFor(shot)}
                hasPair={Boolean(findBeforeAfterPair(shot, screenshots))} onOpen={(item) => setLightboxId(item.id)} />
            ))}
          </div>
        )}
        {(logGroups.primary.length > 0 || logGroups.superseded.length > 0) && (
          <div data-artifact-logs="true" className="divide-y divide-border-subtle">
            {logGroups.primary.map(renderLogItem)}
            <SupersededAttemptsGroup items={logGroups.superseded} renderItem={renderLogItem} defaultOpen={defaultSupersededExpanded} />
          </div>
        )}
      </DisclosureSection>
      {lightboxArtifact && (
        <ScreenshotLightbox artifact={lightboxArtifact} pair={lightboxPair} expectedTreeSha={expectedFor(lightboxArtifact)}
          initialMode={defaultLightboxMode} onClose={() => setLightboxId(null)} />
      )}
    </>
  );
});
