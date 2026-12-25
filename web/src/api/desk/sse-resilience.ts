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
const DESK_DETAIL_QUERY_TARGET_RE = /(?:^|\/)api\/(tasks|letters|reviews)\/([^/?#]+)/;
const DESK_TASK_CODE_RE = /^[A-Z][A-Z0-9]{1,9}-[1-9]\d*$/;

export interface DeskDetailInvalidationScope {
  taskKeys: readonly string[];
  letterIds?: readonly string[];
  requestIds?: readonly string[];
}

export interface DeskDetailQueryTarget {
  kind: "task" | "letter" | "review";
  id: string;
}

export interface DeskSSEDetailScopeAccumulator {
  recordEvent(event: unknown): void;
  markAll(): void;
  consume(): DeskDetailInvalidationScope | undefined;
  reset(): void;
}

export function normalizeDeskTaskKey(value: unknown): string | undefined {
  if (typeof value !== "string") return undefined;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed.toUpperCase() : undefined;
}

export function isDeskTaskCode(value: string): boolean {
  return DESK_TASK_CODE_RE.test(value.trim().toUpperCase());
}

function normalizePositiveEntityId(value: unknown): string | undefined {
  if (typeof value === "number" && Number.isSafeInteger(value) && value > 0) {
    return String(value);
  }
  if (typeof value === "string") {
    const trimmed = value.trim();
    if (/^[1-9]\d*$/.test(trimmed)) return trimmed;
  }
  return undefined;
}

export function extractDeskSSEDetailTargets(event: unknown): {
  taskKeys: string[];
  letterId?: string;
  requestId?: string;
} {
  if (!event || typeof event !== "object") {
    return { taskKeys: [] };
  }
  const raw = event as Record<string, unknown>;
  const taskKeys: string[] = [];
  for (const candidate of [raw.task_key, raw.taskKey, raw.task]) {
    const normalized = normalizeDeskTaskKey(candidate);
    if (normalized && !taskKeys.includes(normalized)) {
      taskKeys.push(normalized);
    }
  }
  return {
    taskKeys,
    letterId: normalizePositiveEntityId(raw.letter),
    requestId: normalizePositiveEntityId(raw.request),
  };
}

export function createDeskSSEDetailScopeAccumulator(): DeskSSEDetailScopeAccumulator {
  let allDetails = false;
  const taskKeys = new Set<string>();
  const letterIds = new Set<string>();
  const requestIds = new Set<string>();

  const reset = () => {
    allDetails = false;
    taskKeys.clear();
    letterIds.clear();
    requestIds.clear();
  };

  return {
    recordEvent(event: unknown) {
      if (allDetails) return;
      const targets = extractDeskSSEDetailTargets(event);
      if (targets.taskKeys.length === 0) {
        allDetails = true;
        return;
      }
      for (const key of targets.taskKeys) taskKeys.add(key);
      if (targets.letterId) letterIds.add(targets.letterId);
      if (targets.requestId) requestIds.add(targets.requestId);
    },
    markAll() {
      allDetails = true;
    },
    consume(): DeskDetailInvalidationScope | undefined {
      const scope =
        allDetails || taskKeys.size === 0
          ? undefined
          : {
              taskKeys: Array.from(taskKeys),
              ...(letterIds.size > 0 ? { letterIds: Array.from(letterIds) } : {}),
              ...(requestIds.size > 0 ? { requestIds: Array.from(requestIds) } : {}),
            };
      reset();
      return scope;
    },
    reset,
  };
}

export function parseDeskDetailQueryKey(
  queryKey: readonly unknown[],
): DeskDetailQueryTarget | null {
  const first = queryKey[0];
  if (typeof first !== "string") return null;
  const match = DESK_DETAIL_QUERY_TARGET_RE.exec(first);
  if (!match) return null;
  const rawId = match[2];
  let decodedId = rawId;
  try {
    decodedId = decodeURIComponent(rawId);
  } catch {
    decodedId = rawId;
  }
  const id = decodedId.trim();
  if (!id) return null;
  const kind =
    match[1] === "tasks" ? "task" : match[1] === "letters" ? "letter" : "review";
  return { kind, id };
}

export interface ResolvedDeskDetailScope {
  targets: ReadonlySet<string>;
  idByCode: ReadonlyMap<string, string>;
  hasUnresolvedOpaqueTarget: boolean;
  letterIds: ReadonlySet<string>;
  requestIds: ReadonlySet<string>;
}

function readRecordField(data: unknown, key: string): unknown {
  return data && typeof data === "object"
    ? (data as Record<string, unknown>)[key]
    : undefined;
}

export function resolveDeskDetailInvalidationScope(
  scope: Partial<DeskDetailInvalidationScope> | undefined,
  stateSnapshots: readonly unknown[],
): ResolvedDeskDetailScope | null {
  const rawTargets = new Set<string>();
  for (const rawKey of scope?.taskKeys ?? []) {
    const normalized = normalizeDeskTaskKey(rawKey);
    if (normalized) rawTargets.add(normalized);
  }
  if (rawTargets.size === 0) return null;

  const targets = new Set<string>(rawTargets);
  const idByCode = new Map<string, string>();
  const resolvedOpaque = new Set<string>();

  for (const rawState of stateSnapshots) {
    const nested = readRecordField(rawState, "data");
    const payload = nested && typeof nested === "object" ? nested : rawState;
    const tasks = readRecordField(payload, "tasks");
    if (!Array.isArray(tasks)) continue;
    const prefix = normalizeDeskTaskKey(readRecordField(payload, "task_prefix")) ?? "VRN";
    for (const item of tasks) {
      const id = normalizeDeskTaskKey(readRecordField(item, "id"));
      const num = readRecordField(item, "number");
      const code =
        normalizeDeskTaskKey(readRecordField(item, "code") ?? readRecordField(item, "key")) ??
        (typeof num === "number" && Number.isSafeInteger(num) && num > 0
          ? `${prefix}-${num}`
          : undefined);
      if (code && id) idByCode.set(code, id);
      if (id && code && rawTargets.has(id)) {
        targets.add(code);
        resolvedOpaque.add(id);
      } else if (id && code && rawTargets.has(code)) {
        targets.add(id);
      }
    }
  }

  let hasUnresolvedOpaqueTarget = false;
  for (const key of rawTargets) {
    if (!isDeskTaskCode(key) && !resolvedOpaque.has(key)) {
      hasUnresolvedOpaqueTarget = true;
      break;
    }
  }

  return {
    targets,
    idByCode,
    hasUnresolvedOpaqueTarget,
    letterIds: new Set(scope?.letterIds ?? []),
    requestIds: new Set(scope?.requestIds ?? []),
  };
}

export function matchesDeskDetailQueryScope(
  queryKey: readonly unknown[],
  queryData: unknown,
  scope: ResolvedDeskDetailScope,
): boolean {
  const parsed = parseDeskDetailQueryKey(queryKey);
  if (!parsed) return true;

  if (parsed.kind === "task") {
    const queryId = normalizeDeskTaskKey(parsed.id);
    if (queryId && scope.targets.has(queryId)) return true;
    const taskObj = readRecordField(queryData, "task") ?? queryData;
    for (const field of ["id", "code", "key"]) {
      const val = normalizeDeskTaskKey(readRecordField(taskObj, field));
      if (val && scope.targets.has(val)) return true;
    }
    return (
      scope.hasUnresolvedOpaqueTarget &&
      queryData === undefined &&
      (!queryId || !scope.idByCode.has(queryId))
    );
  }

  if (parsed.kind === "letter") {
    if (scope.letterIds.has(parsed.id)) return true;
    const letterObj = readRecordField(queryData, "letter");
    for (const field of ["task", "task_key", "task_id"]) {
      const val = normalizeDeskTaskKey(readRecordField(letterObj, field));
      if (val && scope.targets.has(val)) return true;
    }
    return false;
  }

  if (scope.requestIds.has(parsed.id)) return true;
  const reviewObj = readRecordField(queryData, "review");
  for (const src of [queryData, reviewObj]) {
    for (const field of ["task", "task_key", "task_id"]) {
      const val = normalizeDeskTaskKey(readRecordField(src, field));
      if (val && scope.targets.has(val)) return true;
    }
  }
  return false;
}

export function isDeskDetailQueryKey(queryKey: readonly unknown[]): boolean {
  const first = queryKey[0];
  return (
    typeof first === "string" &&
    (first.startsWith("/api/tasks/") ||
      first.startsWith("/api/letters/") ||
      first.startsWith("/api/reviews/") ||
      DESK_DETAIL_QUERY_TARGET_RE.test(first))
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
