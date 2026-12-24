import {
  acquireSharedDeskEventSource,
  createSharedSSEFanout,
  type DeskEventSourceLike,
} from "@/api/desk/sse";
import { createSSECoalescer, SSE_DEBOUNCE_MS, waitForSSERefreshes } from "./sse-coalesce";
import { coordinatorUIStore } from "./ui-store";

const CHIEF_SSE_KINDS = new Set([
  "coordinator_turn",
  "coordinator_card",
  "coordinator_intake",
  "autonomy",
]);

export interface ChiefSSEEvent {
  kind: "coordinator_turn" | "coordinator_card" | "coordinator_intake" | "autonomy";
  rev?: number;
  task?: string;
  request?: number;
}

type ChiefSSEListener = (ev: ChiefSSEEvent) => unknown;

export function parseChiefSSEPayload(rawData: unknown): ChiefSSEEvent | null {
  if (typeof rawData !== "string" || !rawData.trim()) return null;
  try {
    const parsed = JSON.parse(rawData) as {
      kind?: unknown;
      rev?: unknown;
      task?: unknown;
      request?: unknown;
    };
    const kind = typeof parsed.kind === "string" ? parsed.kind.trim().toLowerCase() : "";
    if (!CHIEF_SSE_KINDS.has(kind)) return null;
    return {
      kind: kind as ChiefSSEEvent["kind"],
      rev: typeof parsed.rev === "number" ? parsed.rev : undefined,
      task: typeof parsed.task === "string" ? parsed.task : undefined,
      request: typeof parsed.request === "number" ? parsed.request : undefined,
    };
  } catch {
    return null;
  }
}

export function attachChiefCoordinatorSSE(
  source: DeskEventSourceLike,
  onEvent: ChiefSSEListener,
  debounceMs = SSE_DEBOUNCE_MS,
  onReconnect?: () => void,
): () => void {
  let closed = false;
  let hasOpened = false;
  let needsResync = false;
  const pendingByKind = new Map<ChiefSSEEvent["kind"], ChiefSSEEvent>();

  const coalescer = createSSECoalescer(() => {
    const batch = Array.from(pendingByKind.values());
    pendingByKind.clear();
    const results: unknown[] = [];
    for (const ev of batch) {
      if (closed) break;
      results.push(onEvent(ev));
    }
    return waitForSSERefreshes(results);
  }, debounceMs);

  const triggerReconnect = () => {
    if (closed) return;
    needsResync = false;
    onReconnect?.();
  };

  const handleMessage = (ev: Event) => {
    if (closed) return;
    const rawData = (ev as MessageEvent).data;
    if (typeof rawData === "string" && needsResync && rawData.includes('"connected"')) {
      try {
        const raw = JSON.parse(rawData) as { kind?: unknown };
        if (typeof raw.kind === "string" && raw.kind.trim().toLowerCase() === "connected") {
          hasOpened = true;
          triggerReconnect();
          return;
        }
      } catch {
        // Ignore malformed connected payload
      }
    }
    const parsed = parseChiefSSEPayload(rawData);
    if (!parsed) return;
    pendingByKind.set(parsed.kind, parsed);
    coalescer.schedule();
  };

  source.onopen = () => {
    const isReconnect = hasOpened || needsResync;
    hasOpened = true;
    needsResync = false;
    if (isReconnect) triggerReconnect();
  };
  source.onerror = () => {
    needsResync = true;
  };
  source.addEventListener("update", handleMessage);
  source.addEventListener("coordinator_turn", handleMessage);
  source.addEventListener("coordinator_card", handleMessage);
  source.addEventListener("coordinator_intake", handleMessage);
  source.addEventListener("autonomy", handleMessage);
  source.onmessage = handleMessage;

  return () => {
    closed = true;
    coalescer.dispose();
    pendingByKind.clear();
    source.removeEventListener("update", handleMessage);
    source.removeEventListener("coordinator_turn", handleMessage);
    source.removeEventListener("coordinator_card", handleMessage);
    source.removeEventListener("coordinator_intake", handleMessage);
    source.removeEventListener("autonomy", handleMessage);
    source.onmessage = null;
    source.onopen = null;
    source.onerror = null;
    source.close();
  };
}

export function getChiefUnreadCount(): number {
  return coordinatorUIStore.getState().chiefUnreadCount;
}

export function incrementChiefUnread(delta = 1): void {
  coordinatorUIStore.getState().incrementChiefUnread(delta);
}

export function markChiefRead(): void {
  coordinatorUIStore.getState().resetChiefUnread();
}

export function subscribeChiefUnread(listener: () => void): () => void {
  return coordinatorUIStore.subscribe(
    (state) => state.chiefUnreadCount,
    () => listener(),
  );
}

const reconnectListeners = new Map<() => void, number>();

const subscribeChiefEventFanout = createSharedSSEFanout<ChiefSSEListener>(
  (forEachListener) =>
    attachChiefCoordinatorSSE(
      acquireSharedDeskEventSource(),
      (ev) => {
        if (ev.kind === "coordinator_card" || ev.kind === "coordinator_turn") {
          incrementChiefUnread(1);
        }
        const results: unknown[] = [];
        forEachListener((fn) => results.push(fn(ev)));
        return waitForSSERefreshes(results);
      },
      SSE_DEBOUNCE_MS,
      () => {
        for (const fn of Array.from(reconnectListeners.keys())) {
          if (reconnectListeners.has(fn)) fn();
        }
      },
    ),
);

export function subscribeSharedChiefSSE(
  onEvent: ChiefSSEListener,
  onReconnect?: () => void,
): () => void {
  if (onReconnect) {
    reconnectListeners.set(onReconnect, (reconnectListeners.get(onReconnect) ?? 0) + 1);
  }
  const unsub = subscribeChiefEventFanout(onEvent);
  let active = true;
  return () => {
    if (!active) return;
    active = false;
    if (onReconnect) {
      const next = (reconnectListeners.get(onReconnect) ?? 1) - 1;
      if (next <= 0) reconnectListeners.delete(onReconnect);
      else reconnectListeners.set(onReconnect, next);
    }
    unsub();
  };
}
