import { postSearchUniversal } from "@/api/generated/desk";
import type { UniversalSearchResponse } from "@/api/generated/model";
import type { MessageKey } from "@/lib/i18n";
import type {
  SearchFilter,
  SearchItemKind,
  UniversalSearchBridge,
  UniversalSearchItem,
} from "./types";

const BRIDGE_BY_ACTIONS = new WeakMap<
  readonly object[],
  UniversalSearchBridge
>();

export function registerUniversalSearchBridge<T extends readonly object[]>(
  actions: T,
  bridge: UniversalSearchBridge,
): T {
  BRIDGE_BY_ACTIONS.set(actions, bridge);
  return actions;
}

export function getUniversalSearchBridge(
  actions: readonly object[],
): UniversalSearchBridge | undefined {
  return BRIDGE_BY_ACTIONS.get(actions);
}

const DEFAULT_LIMIT = 24;

export interface SearchRequest {
  cleanQuery: string;
  run: NonNullable<UniversalSearchBridge["fetchUniversal"]>;
}

export function projectSearch(
  filter: SearchFilter,
  query: string,
  fetchUniversal?: UniversalSearchBridge["fetchUniversal"],
  limit = DEFAULT_LIMIT,
  paths?: string[],
): SearchRequest | null {
  if (filter === "commands" || (filter !== "code" && query.length < 2)) {
    return null;
  }
  const scope = filter === "code" ? "code" : undefined;
  // A single character narrows the suggestions without a repository-wide grep.
  const cleanQuery = query.length < 2 ? "" : query;
  const run = (
    text: string,
    signal?: AbortSignal,
  ): Promise<UniversalSearchResponse> =>
    fetchUniversal
      ? fetchUniversal(text, signal, scope)
      : postSearchUniversal(
          {
            query: text,
            limit,
            scope,
            preferred_paths:
              scope && !text && paths?.length ? paths : undefined,
          },
          { signal },
        );
  return { cleanQuery, run };
}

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
    heading,
    entries: group.map((item) => ({ item, flatIndex: flatIndex++ })),
  }));
}

const KIND_LABEL_KEY: Record<SearchItemKind, MessageKey> = {
  task: "search.kindTask",
  adr: "search.kindAdr",
  spec: "search.kindSpec",
  c4: "search.kindC4",
  doc: "search.kindDoc",
  note: "search.kindNote",
  code: "search.kindCode",
  command: "search.kindCommand",
};

export function searchKindLabelKey(kind: SearchItemKind): MessageKey {
  return KIND_LABEL_KEY[kind];
}
