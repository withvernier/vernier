import * as React from "react";
import { Lock, MessageSquare } from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import { useScrollFadeCallback } from "@/lib/use-scroll-fade";
import type { SearchFilter, UniversalSearchItem } from "./types";
import { SearchKindIcon, searchKindLabelKey } from "./universal-search-preview";

export const ASK_ROW_ID = "__ask_chief_coordinator__";

export interface DisplaySection {
  heading: string | null;
  entries: Array<{ item: UniversalSearchItem; flatIndex: number }>;
}

export function buildDisplaySections(
  items: UniversalSearchItem[],
  hasQuery: boolean,
  resultsHeading: string,
): DisplaySection[] {
  if (items.length === 0) return [];
  if (hasQuery) {
    return [
      {
        heading: resultsHeading,
        entries: items.map((item, flatIndex) => ({ item, flatIndex })),
      },
    ];
  }
  const map = new Map<string, UniversalSearchItem[]>();
  items.forEach((item) => {
    const bucket = map.get(item.group) ?? [];
    bucket.push(item);
    map.set(item.group, bucket);
  });
  let flatIndex = 0;
  return Array.from(map, ([heading, group]) => ({
    heading, entries: group.map(item => ({ item, flatIndex: flatIndex++ })),
  }));
}

const SearchResultRow = React.memo(function SearchResultRow({
  item,
  index,
  optionId,
  selected,
  onHover,
  onActivate,
}: {
  item: UniversalSearchItem;
  index: number;
  optionId: string;
  selected: boolean;
  onHover: (i: number) => void;
  onActivate: (item: UniversalSearchItem) => void;
}) {
  const tr = useT();
  return (
    <button
      id={optionId}
      type="button"
      role="option"
      aria-selected={selected}
      data-selected={selected ? "true" : "false"}
      data-search-item-id={item.id}
      data-search-kind={item.kind}
      data-search-stale={item.stale ? "true" : "false"}
      tabIndex={-1}
      onMouseDown={event => event.preventDefault()}
      onMouseMove={selected ? undefined : () => onHover(index)}
      onClick={() => onActivate(item)}
      className={cn(
        "group/cmd flex h-12 w-full shrink-0 items-center justify-between gap-2.5 rounded-xl px-2.5 text-left text-[13px] transition-colors duration-100 cursor-pointer select-none outline-none",
        selected
          ? "bg-surface-subtle text-foreground"
          : "text-foreground-secondary hover:bg-surface-subtle/60",
        item.stale && "opacity-75",
      )}
    >
      <span className="flex min-w-0 flex-1 items-center gap-2.5">
        <span
          className={cn(
            "shrink-0 text-muted-foreground transition-colors [&_svg]:size-3.5",
            selected && "text-foreground",
          )}
        >
          {item.icon ?? <SearchKindIcon kind={item.kind} />}
        </span>
        <span className="flex min-w-0 flex-1 flex-col justify-center gap-0.5">
          <span className="flex min-w-0 items-center gap-1.5">
            <span className="truncate leading-tight font-medium">{item.label}</span>
            {item.stale && (
              <span
                data-search-stale-row="true"
                className="shrink-0 rounded-md border border-warning-border/70 bg-warning-bg/60 px-1.5 py-0.5 text-[10px] leading-none font-medium text-warning-fg"
              >
                {tr("search.staleBadge")}
              </span>
            )}
          </span>
          {item.hint && (
            <span className="block truncate font-mono text-[11px] leading-tight text-muted-foreground">
              {item.hint}
            </span>
          )}
        </span>
      </span>
      <span className="flex shrink-0 items-center gap-1.5">
        {item.isPrivate && <Lock className="size-3 shrink-0" aria-label={tr("search.privateBadge")} />}
        {item.source === "server" && (
          <span className="hidden sm:inline rounded-md border border-border-subtle px-1.5 py-0.5 text-[10px] leading-none text-muted-foreground">
            {tr(searchKindLabelKey(item.kind))}
          </span>
        )}
        {item.shortcut && <Kbd>{item.shortcut}</Kbd>}
      </span>
    </button>
  );
});

function AskCoordinatorRow({
  query,
  optionId,
  selected,
  onHover,
  onActivate,
}: {
  query: string;
  optionId: string;
  selected: boolean;
  onHover: () => void;
  onActivate: () => void;
}) {
  const tr = useT();
  return (
    <div className="mt-2 border-t border-border-subtle pt-2">
      <button
        id={optionId}
        type="button"
        role="option"
        aria-selected={selected}
        data-selected={selected ? "true" : "false"}
        data-search-ask-coordinator="true"
        tabIndex={-1}
        onMouseDown={event => event.preventDefault()}
        onMouseMove={selected ? undefined : onHover}
        onClick={onActivate}
        className={cn(
          "flex h-12 w-full shrink-0 items-center justify-between gap-2.5 rounded-xl px-2.5 text-left text-[13px] transition-colors cursor-pointer select-none outline-none",
          selected
            ? "bg-surface-subtle text-foreground"
            : "text-foreground-secondary hover:bg-surface-subtle/60",
        )}
      >
        <span className="flex min-w-0 flex-1 items-center gap-2.5">
          <MessageSquare className="size-3.5 shrink-0 text-l2-fg" />
          <span className="flex min-w-0 flex-1 flex-col justify-center gap-0.5">
            <span className="block truncate leading-tight font-medium">
              {tr("search.askCoordinator", { query })}
            </span>
            <span className="block truncate text-[11px] leading-tight text-muted-foreground">
              {tr("search.askCoordinatorHint")}
            </span>
          </span>
        </span>
        <Kbd>↵</Kbd>
      </button>
    </div>
  );
}

export function UniversalSearchResultsList({
  listId,
  frameless,
  sections,
  itemsCount,
  clampedIndex,
  isLoading,
  failed,
  effectiveFilter,
  cleanQuery,
  showAskCoordinator,
  onHoverIndex,
  onActivateItem,
  onActivateAsk,
}: {
  listId: string;
  frameless: boolean;
  sections: DisplaySection[];
  itemsCount: number;
  clampedIndex: number;
  isLoading: boolean;
  failed: boolean;
  effectiveFilter: SearchFilter;
  cleanQuery: string;
  showAskCoordinator: boolean;
  onHoverIndex: (idx: number) => void;
  onActivateItem: (item: UniversalSearchItem) => void;
  onActivateAsk: () => void;
}) {
  const tr = useT();
  const listRef = React.useRef<HTMLDivElement | null>(null);
  React.useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [clampedIndex, cleanQuery, effectiveFilter]);
  const scrollFadeRef = useScrollFadeCallback<HTMLDivElement>(
    "y",
    { fadeSize: frameless ? 28 : 20 },
    listRef,
  );
  return (
    <div
      id={listId}
      ref={scrollFadeRef}
      role="listbox"
      aria-busy={isLoading}
      aria-label={tr("search.resultsAria")}
      className={cn(
        "min-h-0 max-h-full overflow-y-auto overscroll-contain no-scrollbar p-2",
        frameless ? "h-[min(56vh,460px)]" : "h-[min(52vh,400px)]",
      )}
    >
      {sections.map((section) => (
        <div key={section.heading ?? "results"} className="mb-2 last:mb-0">
          {section.heading && (
            <div className="px-2.5 pt-1.5 pb-1 text-[10.5px] font-semibold uppercase tracking-[0.06em] text-muted-foreground">
              {section.heading}
            </div>
          )}
          <div className="space-y-0.5">
            {section.entries.map(({ item, flatIndex }) => (
              <SearchResultRow
                key={item.canonicalKey}
                item={item}
                optionId={`${listId}-opt-${flatIndex}`}
                selected={clampedIndex === flatIndex}
                index={flatIndex}
                onHover={onHoverIndex}
                onActivate={onActivateItem}
              />
            ))}
          </div>
        </div>
      ))}

      {(itemsCount === 0 || failed) && (
        <div
          role="status"
          data-search-empty={itemsCount === 0}
          className="py-10 px-4 text-center text-[13px] text-muted-foreground"
        >
          {failed ? tr("knowledge.searchErrorToast") : isLoading
            ? tr("search.searchingMore")
            : effectiveFilter === "code" && cleanQuery.length < 2
              ? tr("search.emptyCodeHint")
              : tr("search.emptyNoMatches")}
        </div>
      )}

      {showAskCoordinator && (
        <AskCoordinatorRow
          query={cleanQuery}
          optionId={`${listId}-${ASK_ROW_ID}`}
          selected={clampedIndex === itemsCount}
          onHover={() => onHoverIndex(itemsCount)}
          onActivate={onActivateAsk}
        />
      )}
    </div>
  );
}
