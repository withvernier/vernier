import type * as React from "react";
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
  X,
} from "lucide-react";
import { Status } from "@/components/dice/status";
import { Button } from "@/components/ui/button";
import { EmptyState } from "@/components/ui/empty-state";
import { Input } from "@/components/ui/input";
import { Kbd } from "@/components/ui/kbd";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import type { KnowledgeDoc } from "@/data/mock-desk-types";
import {
  type CatalogInvariantItem,
  KnowledgeInvariantsSection,
} from "@/features/desk/knowledge-invariants-section";
import { cn } from "@/lib/cn";
import { formatDateTime, t, useT } from "@/lib/i18n";
import { ScrollFade } from "@/lib/use-scroll-fade";

export type KnowledgeTab = "catalog" | "zones";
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
  const sameAsTitle = displayCode.toLowerCase() === doc.title.trim().toLowerCase();
  const eyebrowLabel = cat === "spec" && sameAsTitle ? "OpenSpec" : displayCode;
  const cardTitle = sameAsTitle ? displayCode : doc.title;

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
          {eyebrowLabel}
        </span>
        <span className="inline-flex items-center gap-1 text-[10.5px] text-muted-foreground opacity-0 group-hover:opacity-100 transition-opacity shrink-0">
          {t("knowledge.openBeside")}
          <ArrowRight className="size-3" />
        </span>
      </div>
      <div className="text-[13px] font-semibold leading-snug text-foreground">
        {cardTitle}
      </div>
      {doc.summary && (
        <p className="text-[12px] leading-snug text-muted-foreground line-clamp-2">
          {doc.summary}
        </p>
      )}
    </button>
  );
}

function KnowledgeCatalogSearchBar({
  filter,
  isOverlay,
  searchInputRef,
  onFilterChange,
}: {
  filter: string;
  isOverlay: boolean;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onFilterChange: (next: string) => void;
}) {
  const tr = useT();
  return (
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
            isOverlay ? "left-3" : "left-2.5",
          )}
        />
        <Input
          ref={searchInputRef}
          data-knowledge-catalog-search="true"
          value={filter}
          onChange={(e) => onFilterChange(e.target.value)}
          placeholder={tr("knowledge.filterCatalogPlaceholder")}
          className={cn(
            isOverlay
              ? "h-9 rounded-lg border-border bg-surface pl-9 pr-9 text-[13px] shadow-xs"
              : "h-8 rounded-lg pl-8 pr-8 text-[12px] bg-surface-subtle/50 border-border-subtle",
          )}
        />
        {filter ? (
          <button
            type="button"
            aria-label={tr("stream.clearSearchAria")}
            onClick={() => onFilterChange("")}
            className="absolute right-2.5 top-1/2 -translate-y-1/2 rounded p-0.5 text-muted-foreground hover:text-foreground cursor-pointer"
          >
            <X className="size-3.5" />
          </button>
        ) : (
          <Kbd
            aria-hidden="true"
            className="pointer-events-none absolute right-2 top-1/2 -translate-y-1/2"
          >
            /
          </Kbd>
        )}
      </div>
    </div>
  );
}

export function KnowledgeCatalogTab({
  filteredDocs,
  invariants = [],
  openDocIds,
  filter,
  isOverlay,
  searchInputRef,
  onFilterChange,
  onOpenDoc,
  onOpenFile,
  onCloseOverlay,
}: {
  filteredDocs: KnowledgeDoc[];
  invariants?: readonly CatalogInvariantItem[];
  openDocIds: string[];
  filter: string;
  isOverlay: boolean;
  searchInputRef?: React.RefObject<HTMLInputElement | null>;
  onFilterChange: (next: string) => void;
  onOpenDoc: (docQuery: string) => void;
  onOpenFile?: (filePath: string) => void;
  onCloseOverlay?: () => void;
}) {
  const tr = useT();
  const trimmedFilter = filter.trim();
  const hasAnyMatches = filteredDocs.length > 0 || invariants.length > 0;
  return (
    <div className="flex min-h-0 flex-1 flex-col overflow-hidden">
      <KnowledgeCatalogSearchBar
        filter={filter}
        isOverlay={isOverlay}
        searchInputRef={searchInputRef}
        onFilterChange={onFilterChange}
      />

      <ScrollFade
        fadeSize={24}
        className={cn(
          "min-h-0 flex-1 overflow-y-auto no-scrollbar space-y-5",
          isOverlay ? "px-1 py-1 pb-8" : "px-4 py-3 pb-5",
        )}
      >
        {trimmedFilter.length > 0 && !hasAnyMatches ? (
          <EmptyState
            data-knowledge-catalog-empty="true"
            icon={<Search className="size-5 opacity-60" />}
            title={tr("stream.noMatches")}
            description={trimmedFilter}
            action={
              <Button
                variant="outline"
                size="xs"
                data-knowledge-catalog-reset="true"
                onClick={() => onFilterChange("")}
              >
                {tr("common.reset")}
              </Button>
            }
          />
        ) : (
          <>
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
            <KnowledgeInvariantsSection
              invariants={invariants}
              isOverlay={isOverlay}
              onOpenDoc={onOpenDoc}
              onOpenFile={onOpenFile}
              onCloseOverlay={onCloseOverlay}
            />
          </>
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
          <SegmentedTrack
            role="group"
            data-zone-filter-pills="true"
            aria-label={tr("today.contextZones")}
          >
            {ZONE_ORDER.map((z) => {
              const active = zoneKind === z;
              return (
                <SegmentedItem
                  key={z}
                  active={active}
                  data-zone-pill={z}
                  aria-pressed={active}
                  onClick={() => onZoneKindChange(z)}
                >
                  {ZONE_META[z].label}
                </SegmentedItem>
              );
            })}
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
          <EmptyState
            icon={<Database className="size-5 opacity-60" />}
            description={tr("knowledge.zoneEmpty", { label: ZONE_META[zoneKind].label })}
          />
        )}
      </ScrollFade>
    </div>
  );
}
