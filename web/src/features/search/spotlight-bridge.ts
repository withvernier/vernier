import * as React from "react";
import type { UniversalSearchHit } from "@/api/generated/model";
import { type MessageKey, t } from "@/lib/i18n";
import type {
  SearchFilter,
  UniversalSearchActionInput,
  UniversalSearchItem,
} from "./types";
import {
  buildDisplaySections,
  getUniversalSearchBridge,
  projectSearch,
  searchKindLabelKey,
} from "./universal-search-bridge";

type SearchMergeModule = typeof import("./universal-search-merge");

let searchMergeModule: SearchMergeModule | undefined;
let searchMergePromise: Promise<SearchMergeModule> | undefined;

function loadSearchMerge(): Promise<SearchMergeModule> {
  if (searchMergeModule) return Promise.resolve(searchMergeModule);
  if (!searchMergePromise) {
    searchMergePromise = import("./universal-search-merge")
      .then((mod) => {
        searchMergeModule = mod;
        return mod;
      })
      .catch((err) => {
        searchMergePromise = undefined;
        throw err;
      });
  }
  return searchMergePromise;
}

const PREFIX_TO_FILTER: Record<string, Exclude<SearchFilter, "all">> = {
  "#": "tasks",
  "@": "docs",
  "/": "code",
  ">": "commands",
};

function parseSpotlightQuery(raw: string): {
  cleanQuery: string;
  effectiveFilter: SearchFilter;
} {
  const trimmedStart = raw.trimStart();
  const mapped = PREFIX_TO_FILTER[trimmedStart.slice(0, 1)];
  if (mapped) {
    return { cleanQuery: trimmedStart.slice(1).trim(), effectiveFilter: mapped };
  }
  return { cleanQuery: raw.trim(), effectiveFilter: "all" };
}

type Actions = readonly UniversalSearchActionInput[];
interface SpotlightRow {
  id: string;
  title: string;
  detail: string;
  kind: string;
  group?: string;
  shortcut?: string;
  kindLabel?: string;
  status?: string;
  location?: string;
  action?: string;
  snippet?: string;
  stale?: boolean;
}
type SpotlightReply = { items: SpotlightRow[]; error: boolean; more?: boolean };

interface SpotlightBridge {
  search(
    query: string,
    token: string,
    offset?: number,
  ): Promise<SpotlightReply>;
  select(token: string, id: string): boolean;
  cancel(token: string): void;
}

declare global {
  interface Window {
    __vernierSpotlight?: SpotlightBridge;
  }
}

type Choice =
  { item: UniversalSearchItem; group: string } | { ask: string; group: string };

interface Session {
  query: string;
  paged: boolean;
  choices: Choice[];
  error: boolean;
  token: string;
  controller: AbortController;
  rows: Map<string, Choice>;
}

const MAX_RESULTS = 12;
const PAGE_SIZE = 48;
const MAX_PAGE_BYTES = 256 * 1024;
const encoder = new TextEncoder();
const SERVER_TIMEOUT_MS = 4000;

async function fetchHits(
  request: NonNullable<ReturnType<typeof projectSearch>>,
  controller: AbortController,
  timeoutMs: number,
) {
  const { signal } = controller;
  const timer = setTimeout(() => controller.abort(), timeoutMs);
  // A custom search provider may ignore cancellation. Settle the panel anyway.
  const interrupted = new Promise<never>((_, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), {
      once: true,
    });
  });
  try {
    const response = await Promise.race([
      request.run(request.cleanQuery, signal),
      interrupted,
    ]);
    return response.hits ?? [];
  } finally {
    clearTimeout(timer);
  }
}

function excerpt(value: string, limit: number) {
  // Avoid ending the preview on half of a UTF-16 surrogate pair.
  return value
    .trim()
    .slice(0, limit)
    .replace(/[\uD800-\uDBFF]$/, "");
}

function displayText(value: string) {
  return excerpt(value.replace(/\s+/g, " "), 240);
}

const actionKeys: Record<UniversalSearchItem["kind"], MessageKey> = {
  task: "search.previewOpenTask",
  command: "search.previewRunCommand",
  code: "search.previewCopyPath",
  note: "search.previewOpenNote",
  c4: "search.previewOpenDoc",
  adr: "search.previewOpenDoc",
  doc: "search.previewOpenDoc",
  spec: "search.previewOpenDoc",
};

function orderedChoices(
  results: UniversalSearchItem[],
  cleanQuery: string,
  paged: boolean,
  canAsk: boolean,
): Choice[] {
  const visible = results.filter(
    (item) => !item.isPrivate && item.label.trim(),
  );
  if (!paged)
    return visible
      .slice(0, MAX_RESULTS)
      .map((item) => ({ item, group: item.group }));
  const heading = t("search.groupResults");
  const sections = buildDisplaySections(visible, !!cleanQuery, heading);
  const choices: Choice[] = sections.flatMap((section) =>
    section.entries.map(({ item }) => ({
      item,
      group: section.heading ?? item.group,
    })),
  );
  if (cleanQuery && canAsk) choices.push({ ask: cleanQuery, group: heading });
  return choices;
}

function publicRow(choice: Choice, id: string, paged: boolean): SpotlightRow {
  if ("ask" in choice) {
    const hint = t("search.askCoordinatorHint");
    return {
      id,
      kind: "ask",
      group: choice.group,
      kindLabel: t("nav.chat"),
      title: displayText(t("search.askCoordinator", { query: choice.ask })),
      detail: hint,
      action: hint,
    };
  }
  const { item } = choice;
  const row: SpotlightRow = {
    id,
    title: displayText(item.label),
    detail: displayText(item.hint || item.status || (paged ? "" : item.group)),
    kind: item.kind,
  };
  if (!paged) return row;
  const location =
    item.path && item.line
      ? item.path + ":" + item.line
      : item.path || item.code;
  return {
    ...row,
    group: displayText(choice.group),
    kindLabel: t(searchKindLabelKey(item.kind)),
    action: t(item.fileTarget ? "search.previewOpenFile" : actionKeys[item.kind]),
    ...(item.shortcut && { shortcut: displayText(item.shortcut) }),
    ...(item.status && { status: displayText(item.status) }),
    ...(location && { location: displayText(location) }),
    ...(item.snippet && { snippet: excerpt(item.snippet, 900) }),
    ...(item.stale && { stale: true }),
  };
}

function readPage(session: Session, allocateID: () => string): SpotlightReply {
  const items: SpotlightRow[] = [];
  // Budget the envelope, commas and the extra slash escapes used by Foundation.
  let bytes = 64;
  while (
    items.length < PAGE_SIZE &&
    session.rows.size < session.choices.length
  ) {
    const choice = session.choices[session.rows.size];
    const row = publicRow(choice, allocateID(), session.paged);
    bytes +=
      encoder.encode(JSON.stringify(row).replaceAll("/", "\\/")).length + 1;
    if (bytes > MAX_PAGE_BYTES) break;
    items.push(row);
    session.rows.set(row.id, choice);
  }
  return {
    items,
    error: session.error,
    ...(session.paged && { more: session.rows.size < session.choices.length }),
  };
}

function activate(choice: Choice, latest: Actions) {
  if ("ask" in choice) {
    const seedDraft = getUniversalSearchBridge(latest)?.onAskCoordinator;
    if (!seedDraft) return false;
    seedDraft(choice.ask);
    return true;
  }
  const { item } = choice;
  if (item.fileTarget) {
    const code = getUniversalSearchBridge(latest)?.code;
    if (!code || (item.source === "client" && !code.suggestions.some(({ path }) => path === item.path))) return false;
    code.openFile(item.fileTarget);
    return true;
  }
  // SSE replaces closures, and can remove a command while its row is visible.
  const action =
    item.source === "client"
      ? latest.find((a) => a.id === item.id && a.label === item.label)
      : item;
  if (!action) return false;
  action.onSelect();
  return true;
}

async function searchChoices(
  session: Session,
  latest: () => Actions,
  timeoutMs: number,
  isCurrent: () => boolean,
) {
  const { cleanQuery, effectiveFilter } = parseSpotlightQuery(session.query);
  const bridge = getUniversalSearchBridge(latest());
  const mergeLoader = searchMergeModule ? null : loadSearchMerge();
  mergeLoader?.catch(() => {});
  let serverHits: UniversalSearchHit[] = [];
  const request = bridge?.isLive
    ? projectSearch(effectiveFilter, cleanQuery, bridge.fetchUniversal, session.paged ? 50 : MAX_RESULTS * 2,
        bridge.code?.suggestions.map(item => item.path))
    : null;
  if (request) {
    try {
      serverHits = await fetchHits(request, session.controller, timeoutMs);
    } catch {
      session.error = true;
    }
  }
  if (!isCurrent()) return [];
  let engine = searchMergeModule;
  if (!engine) {
    try {
      engine = await (mergeLoader ?? loadSearchMerge());
    } catch {
      session.error = true;
      return [];
    }
  }
  if (!isCurrent()) return [];
  const merge = (hits: UniversalSearchHit[]) =>
    !session.paged && !cleanQuery && effectiveFilter === "all"
      ? engine.initialSearchOptions(latest())
      : engine.mergeUniversalResults({
          clientActions: latest(),
          code: getUniversalSearchBridge(latest())?.code,
          verifiedOnly: bridge?.isLive && !bridge.fetchUniversal && !session.error,
          serverHits: hits,
          cleanQuery,
          filter: effectiveFilter,
          onOpenHit: (hit) =>
            getUniversalSearchBridge(latest())?.onOpenHit(hit),
          serverGroupLabel: t("search.groupResults"),
        });
  let results: UniversalSearchItem[];
  try {
    results = merge(serverHits);
  } catch {
    session.error = true;
    results = merge([]);
  }
  return orderedChoices(
    results,
    cleanQuery,
    session.paged,
    !!getUniversalSearchBridge(latest())?.onAskCoordinator,
  );
}

export function installSpotlightBridge(
  host: Pick<Window, "webkit" | "__vernierSpotlight">,
  latest: () => Actions,
  timeoutMs = SERVER_TIMEOUT_MS,
) {
  if (
    typeof host.webkit?.messageHandlers?.vernierNotifyControl?.postMessage !==
    "function"
  )
    return;
  let current: Session | undefined;
  let nextId = 0;
  let disposed = false;

  function reset() {
    const previous = current;
    current = undefined;
    previous?.controller.abort();
  }

  const spotlight: SpotlightBridge = {
    async search(query, token, offset) {
      const paged = offset !== undefined;
      const allocateID = () => String(++nextId);
      if (paged && offset !== 0) {
        if (
          !current?.paged ||
          current.token !== token ||
          current.query !== query ||
          offset !== current.rows.size ||
          offset >= current.choices.length
        ) {
          return { items: [], error: true, more: false };
        }
        return readPage(current, allocateID);
      }
      reset();
      const empty = { items: [], error: false, ...(paged && { more: false }) };
      if (
        disposed ||
        typeof token !== "string" ||
        !token.trim() ||
        typeof query !== "string"
      )
        return empty;
      const session: Session = {
        token,
        query,
        paged,
        choices: [],
        error: false,
        controller: new AbortController(),
        rows: new Map(),
      };
      current = session;
      session.choices = await searchChoices(
        session,
        latest,
        timeoutMs,
        () => current === session,
      );
      if (current !== session) return empty;
      return readPage(session, allocateID);
    },
    select(token, id) {
      if (!current || current.token !== token) return false;
      const choice = current.rows.get(id);
      if (!choice) return false;
      reset();
      return activate(choice, latest());
    },
    cancel(token) {
      if (current?.token === token) reset();
    },
  };
  host.__vernierSpotlight = spotlight;
  return () => {
    disposed = true;
    reset();
    if (host.__vernierSpotlight === spotlight) delete host.__vernierSpotlight;
  };
}

export function useSpotlightBridge(actions: Actions, mode: string) {
  const latest = React.useRef(actions);
  React.useLayoutEffect(() => {
    latest.current = actions;
  }, [actions]);
  React.useEffect(() => {
    if (typeof window !== "undefined") {
      return installSpotlightBridge(window, () => latest.current);
    }
  }, [mode]);
}
