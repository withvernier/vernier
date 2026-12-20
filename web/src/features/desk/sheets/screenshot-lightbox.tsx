import { isPreviewSpace } from "@/components/ui/file-preview";
import * as React from "react";
import { createPortal } from "react-dom";
import { AlertTriangle, X } from "lucide-react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { cn } from "@/lib/cn";
import { t } from "@/lib/i18n";
import {
  type BeforeAfterPair,
  formatArtifactBytes,
  isArtifactStale,
  isSafeArtifactUrl,
  type LightboxViewMode,
  type ReviewArtifact,
} from "./review-artifacts-model";
import { ScreenshotRemark } from "./screenshot-remark";

const lightboxTabs = () => [
  { id: "before", label: t("sheet.artifactsVariantBefore") },
  { id: "after", label: t("sheet.artifactsVariantAfter") },
  { id: "compare", label: t("sheet.artifactsCompare") },
] as const;
const noopSubscribe = () => () => {};

export function ArtifactMetaRow({ artifact, expectedTreeSha, kindLabel, showTreeAlways = false }: {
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

function LightboxCompareGrid({ pair, expectedTreeSha }: { pair: BeforeAfterPair; expectedTreeSha?: string | null }) {
  const columns = [
    { label: t("sheet.artifactsVariantBefore"), variant: "neutral" as const, item: pair.before },
    { label: t("sheet.artifactsVariantAfter"), variant: "info" as const, item: pair.after },
  ];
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
