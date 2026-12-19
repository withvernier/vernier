import * as React from "react";
import { Lock } from "lucide-react";
import { Kbd } from "@/components/ui/kbd";
import { cn } from "@/lib/cn";
import { useT } from "@/lib/i18n";
import type { UniversalSearchItem } from "./types";
import { SearchKindIcon, searchKindLabelKey } from "./universal-search-preview";

interface ResultsProps {
  listId: string;
  items: UniversalSearchItem[];
  activeIndex: number;
  isLoading: boolean;
  failed: boolean;
  needsCodeQuery: boolean;
  onHover: (key: string) => void;
  onActivate: (item: UniversalSearchItem) => void;
}

export function UniversalSearchResultsList({
  listId, items, activeIndex, isLoading, failed, needsCodeQuery, onHover, onActivate,
}: ResultsProps) {
  const tr = useT();
  const listRef = React.useRef<HTMLDivElement>(null);
  const activeKey = items[activeIndex]?.canonicalKey;
  React.useEffect(() => {
    listRef.current?.querySelector('[aria-selected="true"]')?.scrollIntoView({ block: "nearest" });
  }, [activeIndex, activeKey]);

  const message = failed ? tr("knowledge.searchErrorToast")
    : isLoading ? tr("search.searchingMore")
    : needsCodeQuery ? tr("search.emptyCodeHint")
    : tr("search.emptyNoMatches");

  return (
    <div className="min-h-0 overflow-y-auto overscroll-contain border-t border-border-subtle p-1.5">
      <div id={listId} ref={listRef} role="listbox" aria-label={tr("search.resultsAria")} aria-busy={isLoading}>
        {items.map((item, index) => {
          const selected = index === activeIndex;
          const codePath = item.kind === "code" && item.path;
          const hint = codePath || item.hint || tr(searchKindLabelKey(item.kind));
          return (
            <button
              key={item.canonicalKey}
              id={`${listId}-opt-${index}`}
              type="button"
              role="option"
              tabIndex={-1}
              aria-selected={selected}
              data-selected={selected}
              data-search-item-id={item.id}
              data-search-kind={item.kind}
              data-search-stale={Boolean(item.stale)}
              title={[item.label, item.hint].filter(Boolean).join(" · ")}
              onMouseDown={event => event.preventDefault()}
              onMouseMove={() => { if (!selected) onHover(item.canonicalKey); }}
              onClick={() => onActivate(item)}
              className={cn(
                "flex min-h-11 w-full cursor-pointer select-none items-center gap-2.5 rounded-[10px] px-3 py-1.5 text-left text-[14px] sm:min-h-10",
                selected ? "bg-surface-subtle text-foreground" : "text-foreground-secondary",
              )}
            >
              <span className="shrink-0 text-muted-foreground [&_svg]:size-4">
                {item.icon ?? <SearchKindIcon kind={item.kind} />}
              </span>
              <span className="min-w-0 flex-1 truncate font-medium">{item.label}</span>
              {item.isPrivate && <Lock className="size-3 shrink-0" aria-label={tr("search.privateBadge")} />}
              {item.stale && (
                <span data-search-stale-row="true" className="shrink-0 text-xs text-warning-fg">
                  {tr("search.staleBadge")}
                </span>
              )}
              {item.shortcut ? <Kbd>{item.shortcut}</Kbd> : (
                <span className={cn(
                  "max-w-[32%] items-baseline text-xs text-muted-foreground",
                  item.kind === "code" ? "flex font-mono" : "hidden sm:flex",
                )}>
                  <span className="truncate">{hint}</span>
                  {codePath && item.line && <span className="shrink-0">:{item.line}</span>}
                </span>
              )}
            </button>
          );
        })}
      </div>
      {(items.length === 0 || failed) && (
        <div role="status" data-search-empty={items.length === 0} className="px-3 py-2.5 text-sm text-muted-foreground">
          {message}
        </div>
      )}
    </div>
  );
}
