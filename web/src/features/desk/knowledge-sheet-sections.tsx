import * as React from "react";
import {
  ArrowRight,
  BookOpen,
  Clock,
  Database,
  Eye,
  FileCode2,
  Link2,
  Network,
  Plus,
  Search,
  Sparkles,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import { normalizeKnowledgeDocQuery } from "@/features/desk/sliding-desk";
import { cn } from "@/lib/cn";
import { formatDateTime, t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";

export type KnowledgeTab = "catalog" | "search" | "zones";
export type ZoneKind = "private" | "confirmed" | "derived";

export const ZONE_ORDER: readonly ZoneKind[] = ["private", "confirmed", "derived"];

export const ZONE_META: Record<
  ZoneKind,
  { label: string; hint: string; variant: "neutral" | "success" | "warning" }
> = {
  private: {
    get label() { return t("knowledge.zonePrivate"); },
    get hint() { return t("knowledge.zonePrivateHint"); },
    variant: "neutral",
  },
  confirmed: {
    get label() { return t("knowledge.zoneConfirmed"); },
    get hint() { return t("knowledge.zoneConfirmedHint"); },
    variant: "success",
  },
  derived: {
    get label() { return t("knowledge.zoneDerived"); },
    get hint() { return t("knowledge.zoneDerivedHint"); },
    variant: "warning",
  },
};

const CAT_META = {
  spec: {
    get label() { return t("knowledge.catSpec"); },
    icon: FileCode2,
    pill: "border-l1-border bg-l1-bg text-l1-fg",
  },
  adr: {
    get label() { return t("knowledge.catAdr"); },
    icon: BookOpen,
    pill: "border-l2-border bg-l2-bg text-l2-fg",
  },
  c4: {
    get label() { return t("knowledge.catC4"); },
    icon: Network,
    pill: "border-l4-border bg-l4-bg text-l4-fg",
  },
} as const;

export interface SearchHitItem {
  URI?: string;
  Title?: string;
  Abstract?: string;
  Score?: number;
  Version?: string;
  Digest?: string;
  Verification?: string;
}

export interface ZoneRecordItem {
  id?: string | number;
  zone?: string;
  title?: string;
  body?: string;
  updated_at?: string;
  blob_sha256?: string;
  metadata?: unknown;
}

function zoneDisplayLabel(zone: string): string {
  return zone in ZONE_META ? ZONE_META[zone as ZoneKind].label : zone;
}

export function searchModeLabel(mode?: string): string | null {
  const m = (mode || "").trim().toLowerCase();
  if (!m) return null;
  if (m === "hybrid") return t("knowledge.searchModeHybrid");
  if (m === "lexical" || m === "fts" || m === "bm25") return t("knowledge.searchModeLexical");
  if (m === "semantic" || m === "vector") return t("knowledge.searchModeSemantic");
  return m;
}

export function shortCommitSha(raw?: string): string | null {
  const v = (raw || "").trim();
  if (!v) return null;
  const clean = v.replace(/^sha256:/i, "");
  return clean.length > 7 ? clean.slice(0, 7) : clean;
}

function formatZoneTimestamp(iso?: string): string | null {
  if (!iso) return null;
  const formatted = formatDateTime(iso);
  return formatted || iso;
}

function extractZoneSource(metadata: unknown): string | null {
  if (!metadata || typeof metadata !== "object") return null;
  const rec = metadata as Record<string, unknown>;
  for (const key of ["source", "ref", "url", "origin", "task", "adr"]) {
    const val = rec[key];
    if (typeof val === "string" && val.trim()) return val.trim();
  }
  return null;
}

function KnowledgeCatalogCard({
  doc,
  cat,
  isOpen,
  onOpenDoc,
}: {
  doc: KnowledgeDoc;
  cat: "spec" | "adr" | "c4";
  isOpen: boolean;
  onOpenDoc: (docQuery: string) => void;
}) {
  const displayCode =
    cat === "spec"
      ? doc.code.replace(/^openspec\/specs\//, "").replace(/\/spec\.md$/, "")
      : doc.code;
  const showCodeSeparate = displayCode.toLowerCase() !== doc.title.trim().toLowerCase();

  return (
    <button
      type="button"
      onClick={() => onOpenDoc(doc.code)}
      className={cn(
        "group flex w-full flex-col gap-1 rounded-xl border px-3.5 py-2.5 text-left transition-all cursor-pointer",
        isOpen
          ? "border-border-strong bg-surface-subtle/80 shadow-[0_1px_3px_oklch(0_0_0/6%)]"
          : "border-border bg-surface coss-panel hover:border-border-strong hover:bg-surface-subtle/40",
      )}
    >
      <div className="flex items-center justify-between gap-2">
        <span className="truncate font-mono text-[11px] font-medium text-muted-foreground">
          {showCodeSeparate ? displayCode : `OpenSpec · ${displayCode}`}
        </span>
        <span className="inline-flex items-center gap-1 text-[10.5px] text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity shrink-0">
          {t("knowledge.openBeside")}
          <ArrowRight className="size-3" />
        </span>
      </div>
      {showCodeSeparate && (
        <div className="text-[13px] font-medium leading-snug text-foreground">
          {doc.title}
        </div>
      )}
      {doc.summary && (
        <p
          className={cn(
            "leading-snug line-clamp-2",
            showCodeSeparate
              ? "text-[12px] text-muted-foreground"
              : "text-[12.5px] text-foreground-secondary",
          )}
        >
          {doc.summary}
        </p>
      )}
    </button>
  );
}

export function KnowledgeCatalogTab({
  filteredDocs,
  openDocIds,
  filter,
  isOverlay,
  onFilterChange,
  onOpenDoc,
}: {
  filteredDocs: KnowledgeDoc[];
  openDocIds: string[];
  filter: string;
  isOverlay: boolean;
  onFilterChange: (next: string) => void;
  onOpenDoc: (docQuery: string) => void;
}) {
  const tr = useT();
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <div
        className={cn(
          "shrink-0",
          isOverlay ? "px-1 pb-3" : "border-b border-border-subtle px-4 py-2.5",
        )}
      >
        <div className="relative">
          <Search
            className={cn(
              "pointer-events-none absolute top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground",
              isOverlay ? "left-3.5" : "left-2.5",
            )}
          />
          <Input
            value={filter}
            onChange={(e) => onFilterChange(e.target.value)}
            placeholder={tr("knowledge.filterCatalogPlaceholder")}
            className={cn(
              isOverlay
                ? "h-10 rounded-2xl border-border-strong/80 bg-surface/95 pl-9.5 text-[13px] shadow-[0_8px_24px_-12px_oklch(0_0_0/14%)]"
                : "h-8 pl-8 text-[12px] bg-surface-subtle/50 border-border-subtle",
            )}
          />
        </div>
      </div>

      <ScrollFade
        fadeSize={24}
        className={cn(
          "min-h-0 flex-1 overflow-y-auto no-scrollbar space-y-5",
          isOverlay ? "px-1 py-1 pb-8" : "px-4 py-3 pb-5",
        )}
      >
        {(["spec", "adr", "c4"] as const).map((cat) => {
          const items = filteredDocs.filter((d) => d.category === cat);
          if (items.length === 0) return null;
          const meta = CAT_META[cat];
          const Icon = meta.icon;
          return (
            <section key={cat} className="space-y-2">
              <div className="flex items-center justify-between px-0.5 text-[10.5px] font-semibold uppercase tracking-wider text-muted-foreground">
                <span className="inline-flex items-center gap-1.5">
                  <Icon className="size-3" />
                  {meta.label}
                </span>
                <span className="font-mono">{items.length}</span>
              </div>

              <div
                className={cn(
                  isOverlay ? "grid grid-cols-1 gap-2 md:grid-cols-2" : "space-y-1.5",
                )}
              >
                {items.map((doc) => (
                  <KnowledgeCatalogCard
                    key={doc.id}
                    doc={doc}
                    cat={cat}
                    isOpen={openDocIds.some((id) =>
                      id.toLowerCase().includes(doc.code.toLowerCase()),
                    )}
                    onOpenDoc={onOpenDoc}
                  />
                ))}
              </div>
            </section>
          );
        })}
      </ScrollFade>
    </div>
  );
}

function KnowledgeSearchHitCard({
  hit,
  activeSearchMode,
  searchRefSha,
  onOpenDoc,
}: {
  hit: SearchHitItem;
  activeSearchMode: string | null;
  searchRefSha: string | null;
  onOpenDoc: (docQuery: string) => void;
}) {
  const hitSha =
    shortCommitSha(hit.Version) || shortCommitSha(hit.Digest) || searchRefSha;
  const verification = (hit.Verification || "").toLowerCase();
  const isVerified = verification === "verified";
  const isUnverified = verification === "unverified" || verification === "missing";
  const normalizedUri = normalizeKnowledgeDocQuery(hit.URI || "");
  const displayUri = normalizedUri || hit.URI || "";
  const openTarget = normalizedUri || hit.URI || hit.Title || "";

  return (
    <button
      type="button"
      onClick={() => onOpenDoc(openTarget)}
      className="flex w-full min-w-0 flex-col gap-1 overflow-hidden rounded-xl border border-border bg-surface p-3 text-left coss-panel hover:border-border-strong transition-colors cursor-pointer"
    >
      <div className="flex w-full min-w-0 items-center justify-between gap-2">
        <span
          title={displayUri}
          className="min-w-0 flex-1 truncate font-mono text-[11px] text-l1-fg"
        >
          {displayUri}
        </span>
        <div className="flex items-center gap-1 shrink-0">
          {activeSearchMode && (
            <span className="inline-flex items-center rounded-full border border-border-subtle bg-surface-subtle/80 px-1.5 py-0.5 text-[10px] font-medium text-muted-foreground">
              {activeSearchMode}
            </span>
          )}
          {hitSha && (
            <span
              title={
                isVerified
                  ? t("knowledge.hitVerified")
                  : isUnverified
                    ? t("knowledge.hitUnverified")
                    : t("knowledge.hitRevision")
              }
              className={cn(
                "inline-flex items-center gap-0.5 rounded-full border px-1.5 py-0.5 font-mono text-[10px] font-medium",
                isVerified
                  ? "border-border-subtle bg-surface-subtle/80 text-muted-foreground"
                  : isUnverified
                    ? "border-warning-border bg-warning-bg/50 text-warning-fg"
                    : "border-border-subtle bg-surface-subtle/60 text-muted-foreground",
              )}
            >
              {isVerified && <span className="text-success-fg">✓</span>}
              {isUnverified && <span>?</span>}
              <span>{hitSha}</span>
            </span>
          )}
          {typeof hit.Score === "number" && (
            <Badge variant="outline" mono>
              {(hit.Score * 100).toFixed(0)}%
            </Badge>
          )}
        </div>
      </div>
      <div className="w-full break-words [overflow-wrap:anywhere] text-[13px] font-medium text-foreground">
        {hit.Title || displayUri}
      </div>
      {hit.Abstract && (
        <p className="text-[12px] text-muted-foreground line-clamp-3">
          {hit.Abstract}
        </p>
      )}
    </button>
  );
}

interface KnowledgeSearchTabProps {
  searchQuery: string;
  isPending: boolean;
  isOverlay: boolean;
  hasSearchData: boolean;
  searchModeRaw?: string;
  activeSearchMode: string | null;
  searchRefSha: string | null;
  degraded?: boolean;
  limitation?: string;
  searchHits: SearchHitItem[];
  onSearchQueryChange: (next: string) => void;
  onSubmit: (e: React.FormEvent) => void;
  onOpenDoc: (docQuery: string) => void;
}

export function KnowledgeSearchTab({
  searchQuery,
  isPending,
  isOverlay,
  hasSearchData,
  searchModeRaw,
  activeSearchMode,
  searchRefSha,
  degraded,
  limitation,
  searchHits,
  onSearchQueryChange,
  onSubmit,
  onOpenDoc,
}: KnowledgeSearchTabProps) {
  const tr = useT();
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <form
        onSubmit={onSubmit}
        className={cn(
          "shrink-0 flex items-center gap-2",
          isOverlay ? "px-1 pb-3" : "border-b border-border-subtle px-4 py-3",
        )}
      >
        <div className="relative flex-1">
          <Sparkles
            className={cn(
              "pointer-events-none absolute top-1/2 size-3.5 -translate-y-1/2 text-l2-fg",
              isOverlay ? "left-3.5" : "left-2.5",
            )}
          />
          <Input
            value={searchQuery}
            onChange={(e) => onSearchQueryChange(e.target.value)}
            placeholder={tr("knowledge.searchPlaceholder")}
            className={cn(
              isOverlay
                ? "h-10 rounded-2xl border-border-strong/80 bg-surface/95 pl-9.5 text-[13px] shadow-[0_8px_24px_-12px_oklch(0_0_0/14%)]"
                : "h-8.5 pl-8 text-[12.5px]",
            )}
          />
        </div>
        <Button
          variant="primary"
          size={isOverlay ? "sm" : "xs"}
          type="submit"
          disabled={isPending || !searchQuery.trim()}
        >
          {tr("common.find")}
        </Button>
      </form>

      {hasSearchData && (activeSearchMode || searchRefSha || degraded) && (
        <div
          className={cn(
            "shrink-0 flex flex-wrap items-center justify-between gap-2 text-[11px] text-muted-foreground",
            isOverlay
              ? "px-1 pb-2"
              : "border-b border-border-subtle/70 bg-surface-subtle/35 px-4 py-1.5",
          )}
        >
          <div className="flex items-center gap-1.5">
            {activeSearchMode && (
              <span
                data-search-mode={searchModeRaw}
                className="inline-flex items-center rounded-full border border-border-subtle bg-surface px-2 py-0.5 text-[10.5px] font-medium text-foreground-secondary"
              >
                {activeSearchMode}
              </span>
            )}
            {degraded && (
              <span className="text-warning-fg">
                {limitation || tr("knowledge.searchLimitedMode")}
              </span>
            )}
          </div>
          {searchRefSha && (
            <span className="font-mono text-[10.5px] text-muted-foreground">
              {tr("knowledge.revisionShort", { sha: searchRefSha })}
            </span>
          )}
        </div>
      )}

      <ScrollFade
        fadeSize={24}
        className={cn(
          "min-h-0 flex-1 overflow-y-auto space-y-2",
          isOverlay ? "px-1 py-1 pb-8" : "px-4 py-3 pb-5",
        )}
      >
        {searchHits.map((hit, i) => (
          <KnowledgeSearchHitCard
            key={`${hit.URI}-${i}`}
            hit={hit}
            activeSearchMode={activeSearchMode}
            searchRefSha={searchRefSha}
            onOpenDoc={onOpenDoc}
          />
        ))}
        {searchHits.length === 0 && (
          <div className="rounded-2xl border border-dashed border-border p-8 text-center text-[12.5px] text-muted-foreground">
            {isPending
              ? tr("knowledge.searchingIndex")
              : tr("knowledge.searchEmptyHint")}
          </div>
        )}
      </ScrollFade>
    </div>
  );
}

function KnowledgeZoneRecordCard({ rec }: { rec: ZoneRecordItem }) {
  const source = extractZoneSource(rec.metadata);
  const updatedLabel = formatZoneTimestamp(rec.updated_at);
  const blobSha = shortCommitSha(rec.blob_sha256);
  const zoneKey = rec.zone ?? "";
  const meta = zoneKey in ZONE_META ? ZONE_META[zoneKey as ZoneKind] : null;

  return (
    <div className="rounded-xl border border-border bg-surface p-3.5 coss-panel space-y-1.5">
      <div className="flex items-center justify-between gap-2">
        <span className="text-[13px] font-medium text-foreground">{rec.title}</span>
        <Status variant={meta?.variant ?? "neutral"}>{zoneDisplayLabel(zoneKey)}</Status>
      </div>
      <p className="text-[12.5px] leading-relaxed text-foreground-secondary">
        {rec.body}
      </p>
      {(updatedLabel || source || blobSha) && (
        <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 pt-1 border-t border-border-subtle/70 text-[11px] text-muted-foreground">
          {updatedLabel && (
            <span className="inline-flex items-center gap-1">
              <Clock className="size-3 opacity-70" />
              <span>{updatedLabel}</span>
            </span>
          )}
          {source && (
            <span className="inline-flex items-center gap-1 font-mono text-[10.5px] text-foreground-secondary truncate max-w-[220px]">
              <Link2 className="size-3 shrink-0 opacity-70" />
              <span className="truncate">{source}</span>
            </span>
          )}
          {blobSha && (
            <span className="font-mono text-[10.5px] opacity-75">#{blobSha}</span>
          )}
        </div>
      )}
    </div>
  );
}

export function KnowledgeZonesTab({
  zoneKind,
  zoneRecords,
  isOverlay,
  onZoneKindChange,
  onOpenAddDialog,
}: {
  zoneKind: ZoneKind;
  zoneRecords: ZoneRecordItem[];
  isOverlay: boolean;
  onZoneKindChange: (next: ZoneKind) => void;
  onOpenAddDialog: () => void;
}) {
  const tr = useT();
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <div
        className={cn(
          "shrink-0 space-y-2",
          isOverlay ? "px-1 pb-3" : "border-b border-border-subtle px-4 py-2.5",
        )}
      >
        <div className="flex flex-wrap items-center justify-between gap-2">
          <SegmentedTrack role="tablist" aria-label={tr("today.contextZones")}>
            {ZONE_ORDER.map((z) => (
              <SegmentedItem
                key={z}
                active={zoneKind === z}
                role="tab"
                aria-selected={zoneKind === z}
                onClick={() => onZoneKindChange(z)}
              >
                {ZONE_META[z].label}
              </SegmentedItem>
            ))}
          </SegmentedTrack>
          <Button variant="primary" size="xs" onClick={onOpenAddDialog}>
            <Plus className="size-3" />
            {tr("knowledge.addRecord")}
          </Button>
        </div>
        <p className="flex items-center gap-1.5 text-[11px] leading-snug text-muted-foreground">
          <Eye className="size-3 shrink-0 opacity-75" />
          <span>{ZONE_META[zoneKind].hint}</span>
        </p>
      </div>

      <ScrollFade
        fadeSize={24}
        className={cn(
          "min-h-0 flex-1 overflow-y-auto space-y-2",
          isOverlay ? "px-1 py-1 pb-8" : "px-4 py-3 pb-5",
        )}
      >
        {zoneRecords.map((rec, idx) => (
          <KnowledgeZoneRecordCard key={rec.id ?? idx} rec={rec} />
        ))}
        {zoneRecords.length === 0 && (
          <div className="rounded-2xl border border-dashed border-border p-8 text-center space-y-2 text-[12.5px] text-muted-foreground">
            <Database className="mx-auto size-5 opacity-60" />
            <p>{tr("knowledge.zoneEmpty", { label: ZONE_META[zoneKind].label })}</p>
          </div>
        )}
      </ScrollFade>
    </div>
  );
}
