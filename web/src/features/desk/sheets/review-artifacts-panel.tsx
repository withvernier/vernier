import { isPreviewSpace, useQuickLookTrigger } from "@/components/ui/file-preview";
import * as React from "react";
import { ScreenshotRemark } from "./screenshot-remark";
import { createPortal } from "react-dom";
import {
  AlertTriangle, Check, ChevronDown, ChevronRight, Columns2, Copy,
  Image as ImageIcon, ShieldCheck, X, ZoomIn,
} from "lucide-react";
import { DeskApiError, deskFetch } from "@/api/mutator";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import { VirtualList } from "@/components/ui/virtual-list";
import { useClipboard } from "@/components/ui/use-clipboard";
import { cn } from "@/lib/cn";
import { t, useT } from "@/lib/i18n";

export type ReviewArtifactKind = "screenshot" | "command_log" | "http_trace" | "terminal_capture";
export type ReviewArtifactProvenance = "harness_captured" | "agent_uploaded";
export type ReviewArtifactVariant = "" | "before" | "after" | "desktop" | "mobile";
export type LightboxViewMode = "single" | "before" | "after" | "compare";
export type LogLineTone = "pass" | "error" | "normal";
export type ArtifactCaptionVerdict = "pass" | "fail" | "neutral";
export interface FormattedArtifactCaption { text: string; verdict: ArtifactCaptionVerdict; }
export interface ArtifactTextLoadState { content?: string; loading: boolean; error: string | null; }

export interface ReviewArtifact {
  id: number; request_id?: number | null; run_id?: number | null;
  task_key: string; part_key: string; tree_sha: string;
  kind: ReviewArtifactKind; provenance: ReviewArtifactProvenance;
  caption: string; group_key: string; variant: ReviewArtifactVariant;
  media_type: string; size_bytes: number; blob_sha256: string;
  content_url: string; created_at: string;
}

export interface ReviewArtifactsResponse { artifacts: ReviewArtifact[]; }
export interface BeforeAfterPair { groupKey: string; before: ReviewArtifact; after: ReviewArtifact; }
export interface PartitionedLogArtifacts { primary: ReviewArtifact[]; superseded: ReviewArtifact[]; }

const variantLabelOf = (v: Exclude<ReviewArtifactVariant, "">) =>
  v === "before" ? t("sheet.artifactsVariantBefore") : v === "after" ? t("sheet.artifactsVariantAfter") : v === "desktop" ? "Desktop" : "Mobile";
const logKindLabelOf = (k: Exclude<ReviewArtifactKind, "screenshot">) =>
  k === "command_log" ? t("sheet.artifactsLogCommand") : k === "http_trace" ? t("sheet.artifactsLogHttp") : t("sheet.artifactsLogTerminal");
const lightboxTabs = () => [{ id: "before", label: t("sheet.artifactsVariantBefore") }, { id: "after", label: t("sheet.artifactsVariantAfter") }, { id: "compare", label: t("sheet.artifactsCompare") }] as const;
const EVALUATE_PREFIX_RE = /^\s*evaluate\s+(pass(?:ed)?|fail(?:ed)?)\s*[:-]\s*/i;
const noopSubscribe = () => () => {};

export function isSafeArtifactUrl(url: string): boolean {
  const trimmed = url.trim();
  return trimmed.startsWith("/api/review-artifacts/") && !trimmed.includes("..") && !trimmed.includes("\\");
}

export function formatArtifactBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 0) return "0 Б";
  if (bytes < 1024) return `${Math.round(bytes)} Б`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} КБ`;
  return `${(bytes / (1024 * 1024)).toFixed(1)} МБ`;
}

export function formatArtifactCaption(caption: string): FormattedArtifactCaption {
  const trimmed = (caption ?? "").trim();
  if (!trimmed) return { text: "", verdict: "neutral" };
  const match = EVALUATE_PREFIX_RE.exec(trimmed);
  if (!match) return { text: trimmed, verdict: "neutral" };
  const verdict: ArtifactCaptionVerdict = match[1].toLowerCase().startsWith("fail") ? "fail" : "pass";
  return { text: trimmed.slice(match[0].length).trim() || trimmed, verdict };
}

export function isArtifactStale(artifact: Pick<ReviewArtifact, "tree_sha">, expectedTreeSha?: string | null): boolean {
  const expected = (expectedTreeSha ?? "").trim().toLowerCase();
  const actual = (artifact.tree_sha ?? "").trim().toLowerCase();
  return Boolean(expected && actual && actual !== expected);
}

function resolveExpectedTreeSha(
  artifact: Pick<ReviewArtifact, "request_id" | "part_key">,
  expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>,
  expectedTreeShaByPart?: Readonly<Record<string, string>>,
): string | undefined {
  if (typeof artifact.request_id === "number" && expectedTreeShaByRequest?.[artifact.request_id]) {
    return expectedTreeShaByRequest[artifact.request_id];
  }
  const partKey = (artifact.part_key ?? "").trim().toUpperCase();
  if (partKey && expectedTreeShaByPart?.[partKey]) return expectedTreeShaByPart[partKey];
  const partKeys = expectedTreeShaByPart ? Object.keys(expectedTreeShaByPart) : [];
  if (partKeys.length > 1 || (partKeys.length === 1 && partKey && partKeys[0] !== partKey)) {
    return undefined;
  }
  return (expectedTreeSha ?? "").trim() || undefined;
}

function normalizeRequestIds(requestId?: number | null, requestIds?: readonly number[]): number[] {
  const seen = new Set<number>();
  const out: number[] = [];
  for (const raw of [...(requestIds ?? []), requestId]) {
    if (typeof raw === "number" && Number.isFinite(raw) && raw > 0 && !seen.has(raw)) { seen.add(raw); out.push(raw); }
  }
  return out;
}

function compareAttemptOrder(a: ReviewArtifact, b: ReviewArtifact): number {
  const [ta, tb] = [Date.parse(a.created_at), Date.parse(b.created_at)];
  return Number.isFinite(ta) && Number.isFinite(tb) && ta !== tb ? ta - tb : a.id - b.id;
}
function evalGroupKey(a: ReviewArtifact): string | null {
  const base = `${a.task_key.trim().toLowerCase()}\0${a.part_key.trim().toLowerCase()}`;
  const tree = a.tree_sha.trim().toLowerCase();
  if (tree) return `${base}\0${tree}`;
  return a.run_id != null && a.run_id > 0 ? `${base}\0run:${a.run_id}` : null;
}
const logPriorityRank = (verdict: ArtifactCaptionVerdict, stale: boolean): number =>
  (verdict === "fail" ? 0 : verdict === "pass" ? 1 : 2) + (stale ? 3 : 0);

export function partitionAndOrderLogArtifacts(
  logs: readonly ReviewArtifact[], expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>, expectedTreeShaByPart?: Readonly<Record<string, string>>,
): PartitionedLogArtifacts {
  const verdicts = new Map<number, ArtifactCaptionVerdict>();
  const latestAnyPass = new Map<string, ReviewArtifact>();
  const latestHarnessPass = new Map<string, ReviewArtifact>();
  const bumpLatest = (map: Map<string, ReviewArtifact>, key: string, item: ReviewArtifact) => {
    const prev = map.get(key);
    if (!prev || compareAttemptOrder(prev, item) < 0) map.set(key, item);
  };
  for (const item of logs) {
    const { verdict } = formatArtifactCaption(item.caption);
    verdicts.set(item.id, verdict);
    if (verdict !== "pass") continue;
    const key = evalGroupKey(item);
    if (!key) continue;
    bumpLatest(latestAnyPass, key, item);
    if (item.provenance === "harness_captured") bumpLatest(latestHarnessPass, key, item);
  }
  const primary: ReviewArtifact[] = [];
  const superseded: ReviewArtifact[] = [];
  for (const item of logs) {
    const key = verdicts.get(item.id) === "fail" ? evalGroupKey(item) : null;
    const newerPass = key ? (item.provenance === "harness_captured" ? latestHarnessPass.get(key) : latestAnyPass.get(key)) : undefined;
    if (newerPass && compareAttemptOrder(item, newerPass) < 0) superseded.push(item);
    else primary.push(item);
  }
  const staleById = new Map<number, boolean>();
  const isStale = (item: ReviewArtifact) => {
    let val = staleById.get(item.id);
    if (val === undefined) {
      val = isArtifactStale(item, resolveExpectedTreeSha(item, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart));
      staleById.set(item.id, val);
    }
    return val;
  };
  primary.sort((a, b) => {
    const va = verdicts.get(a.id) ?? "neutral";
    const vb = verdicts.get(b.id) ?? "neutral";
    const diff = logPriorityRank(va, isStale(a)) - logPriorityRank(vb, isStale(b));
    return diff !== 0 ? diff : va === "neutral" ? a.id - b.id : compareAttemptOrder(b, a);
  });
  superseded.sort(compareAttemptOrder);
  return { primary, superseded };
}

export function findBeforeAfterPair(
  target: ReviewArtifact, screenshots: readonly ReviewArtifact[],
): BeforeAfterPair | null {
  const groupKey = target.group_key.trim();
  if (!groupKey) return null;
  let before: ReviewArtifact | undefined;
  let after: ReviewArtifact | undefined;
  for (const item of screenshots) {
    if (item.kind !== "screenshot" || item.group_key.trim() !== groupKey) continue;
    if (item.variant === "before" && !before) before = item;
    if (item.variant === "after" && !after) after = item;
  }
  return before && after ? { groupKey, before, after } : null;
}
export function classifyLogLine(line: string): LogLineTone {
  if (/(^|\s)(--- FAIL:|FAIL\b|FAILED\b|ERROR\b|FATAL\b|PANIC\b)/i.test(line)) return "error";
  if (/(^|\s)(--- PASS:|PASS\b|PASSED\b)|^ok\s+\S+/i.test(line)) return "pass";
  return "normal";
}
export async function fetchReviewArtifacts(requestId: number): Promise<ReviewArtifact[]> {
  if (!Number.isFinite(requestId) || requestId <= 0) return [];
  try {
    const data = await deskFetch<ReviewArtifactsResponse>(`/api/review-artifacts?request_id=${encodeURIComponent(String(requestId))}`);
    return Array.isArray(data?.artifacts) ? data.artifacts : [];
  } catch { return []; }
}
export async function fetchReviewArtifactsBatch(requestIds: readonly number[]): Promise<ReviewArtifact[]> {
  const uniqueIds = normalizeRequestIds(undefined, requestIds);
  if (uniqueIds.length === 0) return [];
  const lists = await Promise.all(uniqueIds.map((id) => fetchReviewArtifacts(id)));
  const byId = new Map<number, ReviewArtifact>();
  for (const list of lists) for (const item of list) if (!byId.has(item.id)) byId.set(item.id, item);
  return [...byId.values()].sort((a, b) => a.id - b.id);
}

export async function fetchReviewArtifactText(contentUrl: string): Promise<string> {
  if (!isSafeArtifactUrl(contentUrl)) throw new DeskApiError(400, t("sheet.artifactsInvalidPath"));
  const headers = new Headers({ "X-VRN-Desk": "1" });
  let response = await fetch(contentUrl, { method: "GET", headers, credentials: "same-origin" });
  if (response.status === 403) {
    await fetch("/", { method: "GET", credentials: "same-origin", cache: "no-store" }).catch(() => undefined);
    response = await fetch(contentUrl, { method: "GET", headers, credentials: "same-origin" });
  }
  if (!response.ok) throw new DeskApiError(response.status, response.statusText || `HTTP ${response.status}`);
  const raw = await response.text();
  if ((response.headers.get("content-type") ?? "").includes("application/json") && raw.trim()) {
    try { return JSON.stringify(JSON.parse(raw), null, 2); } catch { return raw; }
  }
  return raw;
}

export function createArtifactTextLoader(fetcher: (url: string) => Promise<string> = fetchReviewArtifactText) {
  let loadedUrl: string | null = null;
  let cancelActive: (() => void) | null = null;
  return {
    reset() { cancelActive?.(); cancelActive = null; loadedUrl = null; },
    load(url: string, onState: (state: ArtifactTextLoadState) => void, force = false): () => void {
      if (!force && loadedUrl === url) return () => {};
      cancelActive?.();
      let cancelled = false;
      const cancel = () => { cancelled = true; };
      cancelActive = cancel;
      onState({ loading: true, error: null });
      void fetcher(url)
        .then((text) => { if (!cancelled) { loadedUrl = url; onState({ content: text, loading: false, error: null }); } })
        .catch(() => { if (!cancelled) onState({ loading: false, error: t("sheet.artifactsLoadError") }); });
      return cancel;
    },
  };
}

function buildPanelSummary(
  artifacts: readonly ReviewArtifact[], expectedTreeSha?: string | null,
  expectedTreeShaByRequest?: Readonly<Record<number, string>>, expectedTreeShaByPart?: Readonly<Record<string, string>>,
): { headerMeta: string; staleCount: number } {
  let harnessCount = 0;
  let staleCount = 0;
  const trees: string[] = [];
  for (const a of artifacts) {
    if (a.provenance === "harness_captured") harnessCount += 1;
    if (isArtifactStale(a, resolveExpectedTreeSha(a, expectedTreeSha, expectedTreeShaByRequest, expectedTreeShaByPart))) staleCount += 1;
    const shortTree = a.tree_sha.trim().slice(0, 8);
    if (shortTree && !trees.includes(shortTree)) trees.push(shortTree);
  }
  const agentCount = artifacts.length - harnessCount;
  const expectedShort = (expectedTreeSha ?? "").trim().slice(0, 8);
  const treePart = staleCount > 0 ? (expectedShort ? `tree:${expectedShort}` : "")
    : trees.length === 1 || trees.length === 2 ? `tree:${trees.join(", ")}`
      : trees.length > 2 ? `${trees.length} tree` : expectedShort ? `tree:${expectedShort}` : "";
  const headerMeta = [harnessCount > 0 ? t("sheet.artifactsHarnessCount", { count: harnessCount }) : "", agentCount > 0 ? t("sheet.artifactsAgentCount", { count: agentCount }) : "", treePart].filter(Boolean).join(" · ");
  return { headerMeta, staleCount };
}

function ArtifactMetaRow({ artifact, expectedTreeSha, kindLabel, showTreeAlways = false }: {
  artifact: ReviewArtifact; expectedTreeSha?: string | null; kindLabel?: string; showTreeAlways?: boolean;
}) {
  const isHarness = artifact.provenance === "harness_captured";
  const stale = isArtifactStale(artifact, expectedTreeSha);
  const shortTree = artifact.tree_sha.trim().slice(0, 8);
  const partKey = artifact.part_key.trim();
  const dot = <span aria-hidden="true">·</span>;
  return (
    <div className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 text-[11px] leading-4 text-muted-foreground">
      {kindLabel && <><span data-artifact-log-kind={artifact.kind}>{kindLabel}</span>{dot}</>}
      <span data-artifact-provenance={artifact.provenance}
        title={isHarness ? t("sheet.artifactsHarnessTooltip") : t("sheet.artifactsAgentTooltip")}
        className={isHarness ? undefined : "font-medium text-warning-fg"}>{isHarness ? t("sheet.artifactsHarnessLabel") : t("sheet.artifactsAgentLabel")}</span>
      {partKey && <>{dot}<span data-artifact-part={partKey} className="font-mono text-[10.5px] text-foreground-secondary">{partKey}</span></>}
      {showTreeAlways && shortTree && !stale && <>{dot}<span data-artifact-tree={shortTree} title={`tree_sha: ${artifact.tree_sha}`} className="font-mono text-[10.5px]">tree:{shortTree}</span></>}
      {stale && <>{dot}<span data-artifact-stale="true" data-artifact-tree={shortTree || undefined}
        title={`tree_sha ${expectedTreeSha ?? ""} vs ${artifact.tree_sha}`}
        className="inline-flex items-center gap-1 rounded bg-warning-bg px-1.5 py-0.5 font-mono text-[10.5px] font-medium text-warning-fg">
        <AlertTriangle className="size-2.5 shrink-0" />{t("sheet.artifactsStaleTree")}{shortTree ? ` (tree:${shortTree})` : ""}</span></>}
    </div>
  );
}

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

function LightboxCompareGrid({ pair, expectedTreeSha }: { pair: BeforeAfterPair; expectedTreeSha?: string | null }) {
  const columns = [{ label: t("sheet.artifactsVariantBefore"), variant: "neutral" as const, item: pair.before }, { label: t("sheet.artifactsVariantAfter"), variant: "info" as const, item: pair.after }];
  return (
    <div data-before-after-compare={pair.groupKey} className="grid grid-cols-1 gap-3 md:grid-cols-2">
      {columns.map(({ label, variant, item }) => (
        <figure key={item.id} className="space-y-2 rounded-xl border border-border-subtle bg-surface p-2.5">
          <div className="flex items-center justify-between gap-2">
            <Badge variant={variant}>{label}</Badge>
            <span className="font-mono text-[10.5px] text-muted-foreground tabular-nums">{formatArtifactBytes(item.size_bytes)}</span>
          </div>
          {isSafeArtifactUrl(item.content_url) && <img src={item.content_url} alt={item.caption || `${label} #${item.id}`} className="max-h-[60vh] w-full rounded-lg bg-black/5 object-contain" />}
          <figcaption className="space-y-1">
            {item.caption && <p className="text-[12px] text-foreground-secondary">{item.caption}</p>}
            <ArtifactMetaRow artifact={item} expectedTreeSha={expectedTreeSha} showTreeAlways />
          </figcaption>
        </figure>
      ))}
    </div>
  );
}

export function ScreenshotLightbox({
  artifact, pair, expectedTreeSha, initialMode, onClose,
}: {
  artifact: ReviewArtifact; pair: BeforeAfterPair | null; expectedTreeSha?: string | null;
  initialMode?: LightboxViewMode; onClose: () => void;
}) {
  const popup = React.useRef<HTMLDivElement>(null);
  React.useEffect(() => {
    const last = document.activeElement;
    popup.current?.focus();
    return () => { if (last instanceof HTMLElement) last.focus({ preventScroll: true }); };
  }, []);
  const isClient = React.useSyncExternalStore(noopSubscribe, () => true, () => false);
  const [mode, setMode] = React.useState<LightboxViewMode>(initialMode ?? (pair ? "compare" : "single"));
  const defaultMode = initialMode ?? (pair ? "compare" : "single");
  React.useEffect(() => { setMode(defaultMode); }, [artifact.id, defaultMode, pair?.before.id, pair?.after.id]);
  React.useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== "Escape" && !(isPreviewSpace(event) && event.target === popup.current)) return;
      event.preventDefault();
      event.stopPropagation();
      if (!event.repeat) onClose();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, [onClose]);

  const activeSingle = pair && mode === "before" ? pair.before : pair && mode === "after" ? pair.after : artifact;
  const heading = activeSingle.caption.trim() || t("sheet.artifactsScreenshotNum", { id: activeSingle.id });
  const modal = (
    <div ref={popup} tabIndex={-1} role="dialog" aria-modal="true" aria-label={heading} data-artifact-lightbox={artifact.id} data-lightbox-mode={mode} data-lightbox-portal="body"
      className="fixed inset-0 z-[70] flex items-center justify-center bg-black/72 p-4 sm:p-6 backdrop-blur-[3px]"
      onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}>
      <div data-slot="dialog-content" className="flex max-h-[90vh] w-full max-w-[min(92vw,72rem)] flex-col overflow-hidden rounded-2xl border border-border bg-surface text-foreground shadow-2xl">
        <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle px-4 py-3">
          <div className="min-w-0 space-y-1">
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="truncate text-[13.5px] font-semibold text-foreground">{heading}</h3>
              <span className="font-mono text-[11px] text-muted-foreground tabular-nums">{formatArtifactBytes(activeSingle.size_bytes)}</span>
            </div>
            <ArtifactMetaRow artifact={activeSingle} expectedTreeSha={expectedTreeSha} showTreeAlways />
          </div>
          <div className="flex items-center gap-2">
            {pair && (
              <div role="group" aria-label={t("sheet.artifactsCompareAria")} data-before-after-toggle={pair.groupKey} className="inline-flex items-center rounded-lg border border-border-subtle bg-surface-subtle/70 p-0.5">
                {lightboxTabs().map((tab) => (
                  <button key={tab.id} type="button" aria-pressed={mode === tab.id} onClick={() => setMode(tab.id)}
                    className={cn("rounded-md px-2.5 py-1 text-[11.5px] font-medium transition-colors cursor-pointer",
                      mode === tab.id ? "bg-surface text-foreground shadow-xs" : "text-muted-foreground hover:text-foreground")}>
                    {tab.label}
                  </button>
                ))}
              </div>
            )}
            <Button variant="ghost" size="icon-sm" aria-label={t("common.close")} onClick={onClose}><X className="size-4" /></Button>
          </div>
        </div>
        <div className="min-h-0 flex-1 overflow-auto bg-surface-subtle/35 p-4">
          {pair && mode === "compare" ? <LightboxCompareGrid pair={pair} expectedTreeSha={expectedTreeSha} /> : (
            <div className="flex flex-col items-center gap-2">
              {isSafeArtifactUrl(activeSingle.content_url) && <ScreenshotRemark
                key={activeSingle.id} stale={isArtifactStale(activeSingle, expectedTreeSha)}
                artifact={activeSingle} heading={heading} onClose={onClose} />}
              {activeSingle.caption && <p className="text-center text-[12px] text-muted-foreground">{activeSingle.caption}</p>}
            </div>
          )}
        </div>
      </div>
    </div>
  );
  return isClient && typeof document !== "undefined" ? createPortal(modal, document.body) : modal;
}

function LogOutputViewer({ artifactId, mediaType, content, copied, onCopy }: {
  artifactId: number; mediaType: string; content: string; copied: boolean; onCopy: () => void;
}) {
  const lines = React.useMemo(() => content.split(/\r?\n/), [content]);
  const renderLine = React.useCallback((line: string) => {
    const tone = classifyLogLine(line);
    return (
      <span data-log-line-tone={tone} className={cn("block whitespace-pre-wrap break-words rounded-xs px-1",
        tone === "error" && "bg-danger-bg/45 text-danger-fg", tone === "pass" && "bg-success-bg/40 text-success-fg", tone === "normal" && "text-foreground-secondary",
      )}>{line || " "}</span>
    );
  }, []);
  return (
    <>
      <div className="flex items-center justify-between gap-2 text-[11px] text-muted-foreground">
        <span className="font-mono">{mediaType || "text/plain"} · {t("sheet.artifactsLinesCount", { count: lines.length })}</span>
        <Button variant="ghost" size="xs" onClick={onCopy}>
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}{copied ? t("common.copied") : t("common.copy")}
        </Button>
      </div>
      <VirtualList as="pre" items={lines} estimateSize={20} threshold={150} overscan={20} measureDynamic
        maxHeightClassName="max-h-80" data-artifact-log-output={artifactId} renderItem={renderLine}
        className="overflow-auto rounded-lg bg-surface-subtle/55 p-2.5 font-mono text-[11.5px] leading-relaxed" />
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
  const { copied, copy: handleCopy } = useClipboard(content, 1600);

  return (
    <div data-artifact-card={artifact.id} data-artifact-kind={artifact.kind} className="bg-surface">
      <button type="button" onClick={() => setOpen((prev) => !prev)} aria-expanded={open}
        className="flex w-full items-start gap-2.5 px-3.5 py-2.5 text-left transition-colors hover:bg-surface-subtle/45 cursor-pointer">
        <span aria-hidden="true" data-artifact-verdict={formatted.verdict} className={cn("mt-0.5 grid size-4 shrink-0 place-items-center rounded-full",
          isFail ? "bg-danger-bg/70 text-danger-fg" : "bg-success-bg/70 text-success-fg",
        )}>{isFail ? <X className="size-2.5" /> : <Check className="size-2.5" />}</span>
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
