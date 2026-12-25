import * as React from "react";

export const CHIEF_RECONNECT_BASE_MS = 1_500;
export const CHIEF_RECONNECT_MAX_MS = 30_000;
export const SSE_FALLBACK_POLL_MS = 5_000;

const KNOWLEDGE_SSE_EVENT_KINDS = new Set(["git", "catalog", "knowledge", "merge"]);
const CLAIMS_SSE_EVENT_KINDS = new Set([
  "claim",
  "claims",
  "review",
  "merge",
  "git",
  "knowledge",
  "catalog",
  "decision",
  "spec",
  "plan",
  "state",
  "refresh",
]);
const NON_STATE_SSE_EVENT_KINDS = new Set([
  "connected",
  "ping",
  "heartbeat",
  "chat",
  "dispatch",
  "dispatches",
  "coordinator",
  "coordinator_log",
  "coordinator_turn",
  "coordinator_card",
  "coordinator_intake",
  "coordinator_journal",
  "autonomy",
  "intake_ready",
]);
const NON_CLAIMS_SSE_EVENT_KINDS = new Set([
  ...NON_STATE_SSE_EVENT_KINDS,
  "run",
  "runs",
  "progress",
  "mail",
]);

export function shouldInvalidateStateForSSEKind(kind: string | undefined): boolean {
  const normalized = kind?.trim().toLowerCase() ?? "";
  if (!normalized) return false;
  return !NON_STATE_SSE_EVENT_KINDS.has(normalized);
}

export function shouldInvalidateKnowledgeForSSEKind(kind: string | undefined): boolean {
  if (!kind) return false;
  return KNOWLEDGE_SSE_EVENT_KINDS.has(kind.trim().toLowerCase());
}

export function shouldInvalidateClaimsForSSEKind(kind: string | undefined): boolean {
  const normalized = kind?.trim().toLowerCase() ?? "";
  if (!normalized) return true;
  if (NON_CLAIMS_SSE_EVENT_KINDS.has(normalized)) return false;
  if (CLAIMS_SSE_EVENT_KINDS.has(normalized)) return true;
  return true;
}

const DESK_ACTIONABILITY_QUERY_KEY_RE = /(?:^|\/)api\/actionability(?:$|[/?#])/;

export function isDeskDetailQueryKey(queryKey: readonly unknown[]): boolean {
  const first = queryKey[0];
  return (
    typeof first === "string" &&
    (first.startsWith("/api/tasks/") ||
      first.startsWith("/api/letters/") ||
      first.startsWith("/api/reviews/"))
  );
}

export function isDeskActionabilityQueryKey(queryKey: readonly unknown[]): boolean {
  const first = queryKey[0];
  return typeof first === "string" && DESK_ACTIONABILITY_QUERY_KEY_RE.test(first);
}

export function fallbackPollMs(raw: string | null): number {
  const ms = raw && /^\d+$/.test(raw) ? Number(raw) : 0;
  return ms >= 1_000 && ms <= 60_000 ? ms : SSE_FALLBACK_POLL_MS;
}

export function isBrowserOnline(): boolean {
  if (typeof navigator === "undefined" || typeof navigator.onLine !== "boolean") {
    return true;
  }
  return navigator.onLine;
}

export function isDocumentVisible(): boolean {
  if (typeof document === "undefined" || typeof document.visibilityState !== "string") {
    return true;
  }
  return document.visibilityState !== "hidden";
}

export function computeReconnectDelayMs(
  attempt: number,
  randomValue = Math.random(),
  baseMs = CHIEF_RECONNECT_BASE_MS,
  maxMs = CHIEF_RECONNECT_MAX_MS,
): number {
  const safeAttempt = Math.max(0, Math.floor(Number.isFinite(attempt) ? attempt : 0));
  const raw = Math.min(baseMs * 2 ** safeAttempt, maxMs);
  const clampedRandom = Math.min(
    1,
    Math.max(0, Number.isFinite(randomValue) ? randomValue : 0.5),
  );
  const jitterFactor = 0.8 + clampedRandom * 0.4;
  return Math.min(maxMs, Math.max(baseMs, Math.round(raw * jitterFactor)));
}

export function useOnlineAndVisibility(
  enabled: boolean,
  onResume?: () => void,
): { online: boolean; visible: boolean } {
  const [online, setOnline] = React.useState(isBrowserOnline);
  const [visible, setVisible] = React.useState(isDocumentVisible);
  const onResumeRef = React.useRef(onResume);
  onResumeRef.current = onResume;
  const wasPausedRef = React.useRef(!online || !visible);

  React.useEffect(() => {
    if (!enabled || typeof window === "undefined") return;

    const currentOnline = isBrowserOnline();
    const currentVisible = isDocumentVisible();
    setOnline(currentOnline);
    setVisible(currentVisible);
    wasPausedRef.current = !currentOnline || !currentVisible;

    const handleOnline = () => {
      setOnline(true);
      if (isDocumentVisible()) {
        wasPausedRef.current = false;
        onResumeRef.current?.();
      }
    };
    const handleOffline = () => {
      wasPausedRef.current = true;
      setOnline(false);
    };
    const handleVisibility = () => {
      const nextVisible = isDocumentVisible();
      setVisible(nextVisible);
      if (!nextVisible) {
        wasPausedRef.current = true;
      } else if (wasPausedRef.current && isBrowserOnline()) {
        wasPausedRef.current = false;
        onResumeRef.current?.();
      }
    };

    window.addEventListener("online", handleOnline);
    window.addEventListener("offline", handleOffline);
    if (typeof document !== "undefined") {
      document.addEventListener("visibilitychange", handleVisibility);
    }
    return () => {
      window.removeEventListener("online", handleOnline);
      window.removeEventListener("offline", handleOffline);
      if (typeof document !== "undefined") {
        document.removeEventListener("visibilitychange", handleVisibility);
      }
    };
  }, [enabled]);

  return { online, visible };
}
