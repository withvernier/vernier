import { t } from "@/lib/i18n";
import { parsePriorityPrefix } from "@/lib/stream-items";
import { type ConnectionCardItem, stripInlineMarkdownTicks } from "./desk-connection-card";
import type { SlidingDeskState } from "./use-sliding-desk";

const GROUP_LABELS: Record<
  "conflict" | "artifact" | "architecture" | "work",
  string
> = {
  get conflict() { return t("rail.groupConflict"); },
  get artifact() { return t("rail.groupArtifact"); },
  get architecture() { return t("rail.groupArchitecture"); },
  get work() { return t("rail.groupWork"); },
};

export const ADR_COLLAPSED_LIMIT = 4;
const ESTIMATED_HEADER_HEIGHT = 28;
const ESTIMATED_CARD_HEIGHT = 92;
const ESTIMATED_ADR_ROW_HEIGHT = 32;
const ESTIMATED_ADR_TOGGLE_HEIGHT = 32;
const ESTIMATED_ARCHIVE_TOGGLE_HEIGHT = 44;
const VIRTUAL_OVERSCAN = 5;

export type VirtualRow =
  | { kind: "header"; id: string; label: string; estHeight: number }
  | {
      kind: "card";
      id: string;
      card: ConnectionCardItem;
      archived: boolean;
      estHeight: number;
    }
  | {
      kind: "adr-stack";
      id: string;
      cards: ConnectionCardItem[];
      estHeight: number;
    }
  | { kind: "archive-toggle"; id: string; count: number; estHeight: number };

export type GhostContext = SlidingDeskState["ghostContext"];
export type RailViewport = { scrollTop: number; height: number };

export function isAdrCard(card: ConnectionCardItem): boolean {
  return card.nodeKind === "adr" || card.badge.toUpperCase().startsWith("ADR-");
}

export function formatAdrTitle(card: ConnectionCardItem): string {
  const { cleanTitle } = parsePriorityPrefix(card.title);
  const title = stripInlineMarkdownTicks(cleanTitle);
  if (
    title.toLowerCase() === card.badge.trim().toLowerCase() &&
    card.subtitle
  ) {
    return stripInlineMarkdownTicks(card.subtitle);
  }
  return title;
}

export function buildConnectionRows(
  allItems: GhostContext["allItems"],
  archived: GhostContext["archived"],
  showArchivedConnections: boolean,
  showAllAdrs: boolean,
): VirtualRow[] {
  const conflicts = allItems.filter((c) => c.group === "conflict");
  const archMain = allItems.filter(
    (c) => c.group === "architecture" && !isAdrCard(c),
  );
  const archAdrs = allItems.filter(
    (c) => c.group === "architecture" && isAdrCard(c),
  );
  const artifacts = allItems.filter((c) => c.group === "artifact");
  const work = allItems.filter((c) => c.group === "work");
  const sectionCount = [conflicts, archMain, archAdrs, artifacts, work].filter(
    (l) => l.length > 0,
  ).length;

  const out: VirtualRow[] = [];
  const pushSection = (
    group: keyof typeof GROUP_LABELS,
    cards: ConnectionCardItem[],
  ) => {
    if (cards.length === 0) return;
    if (sectionCount >= 2) {
      out.push({
        kind: "header",
        id: `hdr:${group}`,
        label: GROUP_LABELS[group],
        estHeight: ESTIMATED_HEADER_HEIGHT,
      });
    }
    for (const card of cards) {
      out.push({
        kind: "card",
        id: card.id,
        card,
        archived: false,
        estHeight: ESTIMATED_CARD_HEIGHT,
      });
    }
  };

  pushSection("conflict", conflicts);
  pushSection("architecture", archMain);
  if (archAdrs.length > 0) {
    out.push({
      kind: "header",
      id: "hdr:adr",
      label: t("rail.adrDecisions", { count: archAdrs.length }),
      estHeight: ESTIMATED_HEADER_HEIGHT,
    });
    const visibleCount = showAllAdrs
      ? archAdrs.length
      : Math.min(archAdrs.length, ADR_COLLAPSED_LIMIT);
    const extraH =
      archAdrs.length > ADR_COLLAPSED_LIMIT ? ESTIMATED_ADR_TOGGLE_HEIGHT : 0;
    out.push({
      kind: "adr-stack",
      id: "adr-stack",
      cards: archAdrs,
      estHeight: visibleCount * ESTIMATED_ADR_ROW_HEIGHT + extraH,
    });
  }
  pushSection("artifact", artifacts);
  pushSection("work", work);

  if (archived.count > 0) {
    out.push({
      kind: "archive-toggle",
      id: "archive-toggle",
      count: archived.count,
      estHeight: ESTIMATED_ARCHIVE_TOGGLE_HEIGHT,
    });
    if (showArchivedConnections) {
      for (const card of archived.items) {
        out.push({
          kind: "card",
          id: `arch:${card.id}`,
          card,
          archived: true,
          estHeight: ESTIMATED_CARD_HEIGHT,
        });
      }
    }
  }
  return out;
}

export function visibleConnectionRows(
  rows: VirtualRow[],
  heights: Map<string, number>,
  { scrollTop, height }: RailViewport,
) {
  const total = rows.length;
  if (total === 0) {
    return { startIdx: 0, endIdx: -1, topSpacer: 0, bottomSpacer: 0 };
  }
  const offsets = new Array<number>(total + 1);
  offsets[0] = 0;
  for (let i = 0; i < total; i++) {
    const h = heights.get(rows[i].id) ?? rows[i].estHeight;
    offsets[i + 1] = offsets[i] + h;
  }

  const viewTop = scrollTop;
  const viewBottom = viewTop + Math.max(height, 400);

  let lo = 0;
  let hi = total - 1;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (offsets[mid + 1] < viewTop) lo = mid + 1;
    else hi = mid;
  }
  const firstVisible = lo;

  let lastVisible = firstVisible;
  while (lastVisible < total - 1 && offsets[lastVisible + 1] < viewBottom) {
    lastVisible++;
  }

  const s = Math.max(0, firstVisible - VIRTUAL_OVERSCAN);
  const e = Math.min(total - 1, lastVisible + VIRTUAL_OVERSCAN);
  const totalHeight = offsets[total];

  return {
    startIdx: s,
    endIdx: e,
    topSpacer: offsets[s],
    bottomSpacer: Math.max(0, totalHeight - offsets[e + 1]),
  };
}

export function resolveRailAnchorKey(
  ghostContext: Pick<GhostContext, "anchorSheetId" | "anchorNode">,
): string {
  return ghostContext.anchorSheetId ?? ghostContext.anchorNode?.id ?? "desk-entry";
}
