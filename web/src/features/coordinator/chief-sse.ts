import type { DeskEventSourceLike } from "@/api/desk/sse";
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
  onEvent: (ev: ChiefSSEEvent) => void,
  debounceMs = 150,
): () => void {
  let timer: ReturnType<typeof setTimeout> | null = null;
  let closed = false;
  const pendingByKind = new Map<ChiefSSEEvent["kind"], ChiefSSEEvent>();

  const flush = () => {
    timer = null;
    if (closed || pendingByKind.size === 0) return;
    const batch = Array.from(pendingByKind.values());
    pendingByKind.clear();
    for (const ev of batch) {
      if (closed) break;
      onEvent(ev);
    }
  };

  const handleMessage = (ev: Event) => {
    if (closed) return;
    const parsed = parseChiefSSEPayload((ev as MessageEvent).data);
    if (!parsed) return;
    pendingByKind.set(parsed.kind, parsed);
    if (timer !== null) clearTimeout(timer);
    if (debounceMs <= 0) flush();
    else timer = setTimeout(flush, debounceMs);
  };

  source.addEventListener("update", handleMessage);
  source.addEventListener("coordinator_turn", handleMessage);
  source.addEventListener("coordinator_card", handleMessage);
  source.addEventListener("coordinator_intake", handleMessage);
  source.addEventListener("autonomy", handleMessage);
  source.onmessage = handleMessage;

  return () => {
    closed = true;
    if (timer !== null) {
      clearTimeout(timer);
      timer = null;
    }
    pendingByKind.clear();
    source.removeEventListener("update", handleMessage);
    source.removeEventListener("coordinator_turn", handleMessage);
    source.removeEventListener("coordinator_card", handleMessage);
    source.removeEventListener("coordinator_intake", handleMessage);
    source.removeEventListener("autonomy", handleMessage);
    source.onmessage = null;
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

let chiefSSECount = 0;
let chiefSSECleanup: (() => void) | null = null;
const chiefSSEListeners = new Set<(ev: ChiefSSEEvent) => void>();

export function subscribeSharedChiefSSE(listener: (ev: ChiefSSEEvent) => void): () => void {
  chiefSSEListeners.add(listener);
  chiefSSECount += 1;

  if (chiefSSECount === 1 && typeof EventSource !== "undefined") {
    const source = new EventSource("/api/events");
    chiefSSECleanup = attachChiefCoordinatorSSE(source, (ev) => {
      if (ev.kind === "coordinator_card" || ev.kind === "coordinator_turn") {
        incrementChiefUnread(1);
      }
      chiefSSEListeners.forEach((fn) => fn(ev));
    });
  }

  return () => {
    chiefSSEListeners.delete(listener);
    chiefSSECount = Math.max(0, chiefSSECount - 1);
    if (chiefSSECount === 0 && chiefSSECleanup) {
      chiefSSECleanup();
      chiefSSECleanup = null;
    }
  };
}
