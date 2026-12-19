import * as React from "react";
import { Loader2, Search, X } from "lucide-react";
import { Dialog } from "@base-ui/react/dialog";
import {
  SEARCH_FILTERS,
  type SearchFilter,
  type UniversalSearchActionInput,
  type UniversalSearchBridge,
  type UniversalSearchItem,
} from "@/features/search/types";
import { getUniversalSearchBridge } from "@/features/search/universal-search-bridge";
import { UniversalSearchResultsList } from "@/features/search/universal-search-list";
import { mergeUniversalResults, parseSearchInput, stripLeadingSearchPrefix } from "@/features/search/universal-search-merge";
import { useUniversalSearch } from "@/features/search/use-universal-search";
import { cn } from "@/lib/cn";
import { type MessageKey, useT } from "@/lib/i18n";
import { usePaletteDrag } from "./use-palette-drag";

export type CommandAction = UniversalSearchActionInput;

export interface CommandPalettePanelProps {
  actions: CommandAction[];
  onClose: () => void;
  frameless?: boolean;
  className?: string;
  initialQuery?: string;
  universalSearch?: UniversalSearchBridge;
}

const filterLabel: Record<SearchFilter, MessageKey> = {
  all: "search.filterAll",
  tasks: "search.filterTasks",
  docs: "search.filterDocs",
  code: "search.filterCode",
  commands: "search.filterCommands",
};

function PaletteFilters({ activeFilter, onSelect }: {
  activeFilter: SearchFilter;
  onSelect: (filter: SearchFilter) => void;
}) {
  const tr = useT();
  return (
    <div role="group" aria-label={tr("search.filtersAria")} className="flex shrink-0 gap-1 overflow-x-auto px-3 pb-2">
      {SEARCH_FILTERS.map(tab => (
        <button key={tab} type="button" aria-pressed={tab === activeFilter} data-search-filter={tab}
          onClick={() => onSelect(tab)}
          className={cn(
            "shrink-0 rounded-lg px-2.5 py-1.5 text-xs font-medium focus-visible:outline focus-visible:outline-2",
            tab === activeFilter ? "bg-surface-subtle text-foreground" : "text-muted-foreground hover:bg-surface-subtle hover:text-foreground",
          )}>
          {tr(filterLabel[tab])}
        </button>
      ))}
    </div>
  );
}

function usePaletteResults(query: string, selectedFilter: SearchFilter, actions: CommandAction[], bridge?: UniversalSearchBridge) {
  const tr = useT();
  const { cleanQuery, effectiveFilter: filter } = parseSearchInput(query, selectedFilter);
  const { serverHits, isLoading, failed } = useUniversalSearch({
    cleanQuery,
    filter,
    isLive: Boolean(bridge?.isLive),
    fetchUniversal: bridge?.fetchUniversal,
  });
  const items = React.useMemo(
    () => mergeUniversalResults({
      clientActions: actions,
      serverHits,
      cleanQuery,
      filter,
      onOpenHit: bridge?.onOpenHit ?? (() => {}),
      serverGroupLabel: tr("search.groupResults"),
    }),
    [actions, serverHits, cleanQuery, filter, bridge, tr],
  );
  return { items, filter, isLoading, failed, needsCodeQuery: filter === "code" && cleanQuery.length < 2 };
}

export function CommandPalettePanel({
  actions, onClose, frameless, className, initialQuery = "", universalSearch,
}: CommandPalettePanelProps) {
  const tr = useT();
  const inputRef = React.useRef<HTMLInputElement>(null);
  React.useEffect(() => {
    // Let the overlay record the opener before moving focus into the field.
    const frame = requestAnimationFrame(() => inputRef.current?.focus({ preventScroll: true }));
    return () => cancelAnimationFrame(frame);
  }, []);
  const listId = React.useId();
  const [query, setQuery] = React.useState(initialQuery);
  const [selectedFilter, setFilter] = React.useState<SearchFilter>("all");
  const drag = usePaletteDrag();
  const [selection, setSelection] = React.useState<string>();
  const { items, filter, isLoading, failed, needsCodeQuery } = usePaletteResults(
    query, selectedFilter, actions, universalSearch ?? getUniversalSearchBridge(actions),
  );
  const expanded = Boolean(query.trim()) || items.length > 0 || filter !== "all";
  // A late server response may reorder local matches. Keep the user's choice.
  const index = Math.max(0, items.findIndex(item => item.canonicalKey === selection));
  const active = items[index];
  const changeQuery = (text: string) => {
    setSelection(undefined);
    setQuery(text);
  };
  const selectFilter = (next: SearchFilter) => {
    setFilter(next);
    changeQuery(stripLeadingSearchPrefix(query));
    inputRef.current?.focus();
  };
  const activate = (item: UniversalSearchItem) => {
    onClose();
    item.onSelect();
  };
  const onKeyDown = (event: React.KeyboardEvent<HTMLInputElement>) => {
    if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229) {
      event.stopPropagation();
      return;
    }
    if (event.key === "Escape") {
      event.preventDefault();
      event.stopPropagation();
      onClose();
    } else if (active && event.key === "Enter") {
      event.preventDefault();
      if (!event.repeat) activate(active);
    } else if (active && (event.key === "ArrowDown" || event.key === "ArrowUp")) {
      event.preventDefault();
      const next = index + (event.key === "ArrowDown" ? 1 : -1);
      setSelection(items[(next + items.length) % items.length].canonicalKey);
    }
  };

  return (
    <div
      ref={drag.panelRef}
      data-slot="command-palette"
      data-universal-search="true"
      className={cn(
        "flex max-h-[min(70dvh,425px)] w-full flex-col overflow-hidden sm:max-h-[min(70dvh,393px)]",
        frameless && "rounded-2xl border border-border-strong/75 bg-surface shadow-[0_20px_60px_-16px_oklch(0_0_0/32%)] dark:shadow-[0_20px_60px_-12px_oklch(0_0_0/65%)]",
        className,
      )}
    >
      <div className="flex h-[58px] shrink-0 items-center gap-3 px-4 sm:px-5">
        <div {...drag.handle} data-search-drag-handle="true"
          className="-ml-2 flex size-10 shrink-0 touch-none cursor-grab select-none items-center justify-center active:cursor-grabbing">
          <Search aria-hidden="true" strokeWidth={1.8} className="size-6 text-muted-foreground" />
        </div>
        <input
          ref={inputRef}
          type="text"
          role="combobox"
          aria-label={tr("nav.searchTitle")}
          aria-expanded={expanded}
          aria-controls={expanded ? listId : undefined}
          aria-activedescendant={active ? `${listId}-opt-${index}` : undefined}
          aria-autocomplete="list"
          aria-busy={isLoading}
          autoComplete="off"
          autoCorrect="off"
          autoCapitalize="off"
          spellCheck={false}
          enterKeyHint="search"
          value={query}
          onChange={event => changeQuery(event.target.value)}
          onKeyDown={onKeyDown}
          placeholder={tr("nav.search")}
          className="h-full min-w-0 flex-1 bg-transparent text-[20px] tracking-tight text-foreground outline-none placeholder:text-muted-foreground/80 sm:text-[22px]"
        />
        {isLoading && <Loader2 aria-hidden="true" data-search-loading="true" className="size-4 shrink-0 animate-spin text-muted-foreground" />}
        {Boolean(query) && (
          <button type="button" aria-label={tr("search.clearQueryAria")}
            onMouseDown={event => event.preventDefault()}
            onClick={() => { changeQuery(""); inputRef.current?.focus(); }}
            className="-mr-2 inline-flex size-9 shrink-0 cursor-pointer items-center justify-center rounded-full text-muted-foreground hover:bg-surface-subtle hover:text-foreground">
            <X className="size-4" />
          </button>
        )}
      </div>
      <PaletteFilters activeFilter={filter} onSelect={selectFilter} />
      {expanded && (
        <UniversalSearchResultsList
          listId={listId} items={items} activeIndex={index}
          isLoading={isLoading} failed={failed} needsCodeQuery={needsCodeQuery}
          onHover={setSelection} onActivate={activate}
        />
      )}
    </div>
  );
}

export function CommandPalette({
  open, onOpenChange, actions, universalSearch,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  actions: CommandAction[];
  universalSearch?: UniversalSearchBridge;
}) {
  const tr = useT();
  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Popup
          aria-label={tr("nav.searchTitle")}
          data-slot="dialog-content"
          className="fixed left-1/2 top-[clamp(72px,14dvh,120px)] z-50 w-[min(92vw,640px)] -translate-x-1/2 outline-none sm:top-[min(18dvh,160px)]"
        >
          <CommandPalettePanel
            frameless
            actions={actions}
            universalSearch={universalSearch}
            onClose={() => onOpenChange(false)}
          />
        </Dialog.Popup>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
