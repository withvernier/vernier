import * as React from "react";
import { postSearchUniversal } from "@/api/generated/desk";
import type { UniversalSearchHit } from "@/api/generated/model";
import { t } from "@/lib/i18n";
import type {
  UniversalSearchActionInput,
  UniversalSearchBridge,
  UniversalSearchItem,
} from "./types";
import { getUniversalSearchBridge } from "./universal-search-bridge";
import {
  mergeUniversalResults,
  parseSearchInput,
} from "./universal-search-merge";

type Actions = readonly UniversalSearchActionInput[];
type SpotlightRow = { id: string; title: string; detail: string; kind: string };
type SpotlightReply = { items: SpotlightRow[]; error: boolean };

interface SpotlightBridge {
  search(query: string, token: string): Promise<SpotlightReply>;
  select(token: string, id: string): boolean;
  cancel(token: string): void;
}

declare global {
  interface Window {
    __vernierSpotlight?: SpotlightBridge;
  }
}

interface Session {
  token: string;
  controller: AbortController;
  rows: Map<string, UniversalSearchItem>;
}

const MAX_RESULTS = 12;
const SERVER_TIMEOUT_MS = 4000;

async function fetchHits(
  query: string,
  bridge: UniversalSearchBridge,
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
      bridge.fetchUniversal
        ? bridge.fetchUniversal(query, signal)
        : postSearchUniversal({ query, limit: MAX_RESULTS * 2 }, { signal }),
      interrupted,
    ]);
    return response.hits ?? [];
  } finally {
    clearTimeout(timer);
  }
}

function displayText(value: string) {
  return value.replace(/\s+/g, " ").trim().slice(0, 240);
}

function publicRows(
  results: UniversalSearchItem[],
  session: Session,
  commands: boolean,
  allocateID: () => string,
): SpotlightRow[] {
  return results
    .filter(
      (item) =>
        !item.isPrivate &&
        item.label.trim() &&
        (item.category === "commands") === commands,
    )
    .slice(0, MAX_RESULTS)
    .map((item) => {
      const id = allocateID();
      session.rows.set(id, item);
      return {
        id,
        title: displayText(item.label),
        detail: displayText(item.hint || item.status || item.group),
        kind: item.kind,
      };
    });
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
    async search(query, token) {
      reset();
      const empty = { items: [], error: false };
      if (
        disposed ||
        typeof token !== "string" ||
        !token.trim() ||
        typeof query !== "string" ||
        !query.trim()
      )
        return empty;
      const session: Session = {
        token,
        controller: new AbortController(),
        rows: new Map(),
      };
      current = session;
      const { cleanQuery, effectiveFilter } = parseSearchInput(query, "all");
      const commands = effectiveFilter === "commands";
      const bridge = getUniversalSearchBridge(latest());
      let serverHits: UniversalSearchHit[] = [];
      let error = false;
      if (bridge?.isLive && !commands && cleanQuery.length >= 2) {
        try {
          serverHits = await fetchHits(
            cleanQuery,
            bridge,
            session.controller,
            timeoutMs,
          );
        } catch {
          error = true;
        }
      }
      if (current !== session) return empty;
      const merge = (hits: UniversalSearchHit[]) =>
        mergeUniversalResults({
          clientActions: latest(),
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
        error = true;
        results = merge([]);
      }
      const items = publicRows(results, session, commands, () =>
        String(++nextId),
      );
      return { items, error };
    },
    select(token, id) {
      if (!current || current.token !== token) return false;
      const row = current.rows.get(id);
      if (!row) return false;
      reset();
      // SSE replaces closures, and can remove a command while its row is visible.
      const action =
        row.source === "client"
          ? latest().find((a) => a.id === row.id && a.label === row.label)
          : row;
      if (!action) return false;
      action.onSelect();
      return true;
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
