import type { DeskInboxItem } from "@/api/use-desk-data";
import { LEVEL_COLOR, type DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";

export const STORAGE_NOTIFY = "vrn-next-ui-notify";

export type BrowserNotificationPermission = NotificationPermission | "unsupported";

export interface BrowserNotificationInstance {
  onclick: ((ev?: unknown) => unknown) | null;
  onclose?: ((ev?: unknown) => unknown) | null;
  close?: () => void;
}

export interface BrowserNotificationConstructor {
  readonly permission: NotificationPermission;
  requestPermission?: () => Promise<NotificationPermission>;
  new (title: string, options?: NotificationOptions): BrowserNotificationInstance;
}

export interface StorageLike {
  getItem(key: string): string | null;
  setItem(key: string, value: string): void;
}

export interface PendingNotificationCandidate {
  key: string;
  code: string;
  level: DecisionLevel;
  title: string;
  summary: string;
  part?: string;
}

export interface FormattedBrowserNotification {
  title: string;
  body: string;
  tag: string;
}

export type NotificationToggleOutcome =
  | {
      status: "disabled";
      preferenceEnabled: false;
      permission: BrowserNotificationPermission;
      toastKind: "info";
      toastMessage: string;
    }
  | {
      status: "enabled";
      preferenceEnabled: true;
      permission: "granted";
      toastKind: "success";
      toastMessage: string;
    }
  | {
      status: "unsupported";
      preferenceEnabled: false;
      permission: "unsupported";
      toastKind: "warning";
      toastMessage: string;
    }
  | {
      status: "denied";
      preferenceEnabled: false;
      permission: "denied";
      toastKind: "error";
      toastMessage: string;
    }
  | {
      status: "dismissed";
      preferenceEnabled: false;
      permission: "default";
      toastKind: "info";
      toastMessage: string;
    };

export interface SyncNotificationsInput {
  ready: boolean;
  scopeKey: string;
  projectLabel?: string;
  branch?: string;
  candidates: PendingNotificationCandidate[];
  enabled: boolean;
  notificationApi?: BrowserNotificationConstructor | null;
  focusWindow?: () => void;
  onSelect?: (candidate: PendingNotificationCandidate) => void;
}

export interface DispatchedBrowserNotification {
  candidate: PendingNotificationCandidate;
  payload: FormattedBrowserNotification;
  instance: BrowserNotificationInstance;
}

export interface SyncNotificationsResult {
  bootstrapped: boolean;
  permission: BrowserNotificationPermission;
  permissionRevoked: boolean;
  dispatched: DispatchedBrowserNotification[];
  dismissed: string[];
}

const VALID_LEVELS = new Set<DecisionLevel>(["L1", "L2", "L3", "L4"]);

function isDecisionLevel(value: unknown): value is DecisionLevel {
  return typeof value === "string" && VALID_LEVELS.has(value as DecisionLevel);
}

function normalizeWhitespace(value: string): string {
  return value.replace(/\s+/g, " ").trim();
}

function truncateText(value: string, maxLen: number): string {
  const clean = normalizeWhitespace(value);
  if (clean.length <= maxLen) return clean;
  return `${clean.slice(0, Math.max(1, maxLen - 1)).trimEnd()}…`;
}

export function getNotificationApi(
  explicit?: BrowserNotificationConstructor | null,
): BrowserNotificationConstructor | null {
  if (explicit !== undefined) return explicit;
  if (typeof Notification === "undefined") return null;
  return Notification as unknown as BrowserNotificationConstructor;
}

export function getNotificationPermission(
  explicit?: BrowserNotificationConstructor | null,
): BrowserNotificationPermission {
  const api = getNotificationApi(explicit);
  if (!api) return "unsupported";
  return api.permission;
}

export function isEffectiveNotifyEnabled(
  preferenceEnabled: boolean,
  permission: BrowserNotificationPermission,
): boolean {
  return preferenceEnabled && permission === "granted";
}

export function readNotifyPreference(storage?: StorageLike | null): boolean {
  try {
    const store = storage ?? (typeof localStorage !== "undefined" ? localStorage : null);
    return store?.getItem(STORAGE_NOTIFY) === "1";
  } catch {
    return false;
  }
}

export function writeNotifyPreference(enabled: boolean, storage?: StorageLike | null): void {
  try {
    const store = storage ?? (typeof localStorage !== "undefined" ? localStorage : null);
    store?.setItem(STORAGE_NOTIFY, enabled ? "1" : "0");
  } catch {}
}

export async function toggleBrowserNotifications(options: {
  preferenceEnabled: boolean;
  notificationApi?: BrowserNotificationConstructor | null;
  storage?: StorageLike | null;
}): Promise<NotificationToggleOutcome> {
  const api = getNotificationApi(options.notificationApi);
  const currentPerm = getNotificationPermission(api);

  if (isEffectiveNotifyEnabled(options.preferenceEnabled, currentPerm)) {
    writeNotifyPreference(false, options.storage);
    return {
      status: "disabled",
      preferenceEnabled: false,
      permission: currentPerm,
      toastKind: "info",
      toastMessage: "Браузерные уведомления выключены",
    };
  }

  if (!api) {
    writeNotifyPreference(false, options.storage);
    return {
      status: "unsupported",
      preferenceEnabled: false,
      permission: "unsupported",
      toastKind: "warning",
      toastMessage: "Браузер не поддерживает системные уведомления",
    };
  }

  if (currentPerm === "denied") {
    writeNotifyPreference(false, options.storage);
    return {
      status: "denied",
      preferenceEnabled: false,
      permission: "denied",
      toastKind: "error",
      toastMessage:
        "Уведомления заблокированы в настройках браузера — разрешите их для этого сайта",
    };
  }

  let nextPerm: NotificationPermission = currentPerm === "granted" ? "granted" : "default";
  if (nextPerm !== "granted" && typeof api.requestPermission === "function") {
    try {
      nextPerm = await api.requestPermission();
    } catch {
      nextPerm = api.permission;
    }
  }

  if (nextPerm === "granted") {
    writeNotifyPreference(true, options.storage);
    return {
      status: "enabled",
      preferenceEnabled: true,
      permission: "granted",
      toastKind: "success",
      toastMessage: "Браузерные уведомления включены",
    };
  }

  writeNotifyPreference(false, options.storage);
  if (nextPerm === "denied") {
    return {
      status: "denied",
      preferenceEnabled: false,
      permission: "denied",
      toastKind: "error",
      toastMessage:
        "Браузер отклонил уведомления — разрешите их в настройках сайта, чтобы включить",
    };
  }

  return {
    status: "dismissed",
    preferenceEnabled: false,
    permission: "default",
    toastKind: "info",
    toastMessage: "Разрешение на уведомления не выдано",
  };
}

function inboxCandidateKey(item: DeskInboxItem): string {
  if (typeof item.liveRef?.requestId === "number") {
    return `${item.id}:req:${item.liveRef.requestId}`;
  }
  if (typeof item.liveRef?.letterId === "number") {
    return `${item.id}:msg:${item.liveRef.letterId}`;
  }
  if (item.liveRef?.merge?.sha) {
    return `${item.id}:merge:${item.liveRef.merge.sha}`;
  }
  return item.id;
}

export function extractPendingNotificationCandidates(
  inboxItems: DeskInboxItem[],
  entities: StreamEntity[] = [],
): PendingNotificationCandidate[] {
  const result: PendingNotificationCandidate[] = [];
  const seenKeys = new Set<string>();
  const coveredCodes = new Set<string>();

  for (const item of inboxItems) {
    if (item.status !== "pending" || !isDecisionLevel(item.level)) continue;
    const key = inboxCandidateKey(item);
    if (seenKeys.has(key)) continue;
    seenKeys.add(key);
    coveredCodes.add(item.task);
    result.push({
      key,
      code: item.task,
      level: item.level,
      title: item.title,
      summary: item.summary || item.riskReason || "",
      part: item.part,
    });
  }

  for (const entity of entities) {
    if (!entity.isPending || entity.closedStatus || !isDecisionLevel(entity.level)) continue;
    if (coveredCodes.has(entity.code)) continue;
    const refToken =
      entity.liveRef?.requestId ??
      entity.liveRef?.letterId ??
      entity.liveRef?.merge?.sha ??
      entity.sha ??
      entity.state;
    const key = `entity:${entity.id}:${entity.level}:${refToken}`;
    if (seenKeys.has(key)) continue;
    seenKeys.add(key);
    result.push({
      key,
      code: entity.code,
      level: entity.level,
      title: entity.title,
      summary: entity.summary || entity.riskReason || "",
      part: entity.part,
    });
  }

  return result;
}

export function extractProjectLabelFromScope(scopeKey: string): string | undefined {
  const match = /^(?:live|demo):([^:]+)(?::.*)?$/.exec(normalizeWhitespace(scopeKey));
  const label = match?.[1]?.trim();
  return label || undefined;
}

export function formatBrowserNotification(
  candidate: PendingNotificationCandidate,
  scopeKey = "default",
  projectLabel?: string,
  branch?: string,
): FormattedBrowserNotification {
  const levelMeta = LEVEL_COLOR[candidate.level];
  const partSuffix = candidate.part ? ` (${candidate.part})` : "";
  const headingPrefix = `${levelMeta?.gateCode ?? candidate.level} · ${candidate.code}${partSuffix}`;
  const cleanTitle = normalizeWhitespace(candidate.title);
  const baseTitle = cleanTitle
    ? `${headingPrefix} — ${cleanTitle}`
    : headingPrefix;
  const cleanProject = projectLabel ? normalizeWhitespace(projectLabel) : "";
  const cleanBranch = branch ? normalizeWhitespace(branch) : "";
  const prefix = [cleanProject, cleanBranch].filter(Boolean).join(" · ");
  const rawTitle = prefix ? `${prefix} · ${baseTitle}` : baseTitle;
  const title = truncateText(rawTitle, 120);
  const cleanSummary = normalizeWhitespace(candidate.summary);
  const body = cleanSummary
    ? truncateText(cleanSummary, 200)
    : levelMeta.label;
  const safeScope = normalizeWhitespace(scopeKey).replace(/\s+/g, "_") || "default";
  const tag = `vrn-desk:${safeScope}:${candidate.key}`;
  return { title, body, tag };
}

export function dispatchBrowserNotification(options: {
  candidate: PendingNotificationCandidate;
  scopeKey: string;
  projectLabel?: string;
  branch?: string;
  notificationApi?: BrowserNotificationConstructor | null;
  focusWindow?: () => void;
  onSelect?: (candidate: PendingNotificationCandidate) => void;
}): DispatchedBrowserNotification | null {
  const api = getNotificationApi(options.notificationApi);
  if (!api || api.permission !== "granted") return null;

  const payload = formatBrowserNotification(
    options.candidate,
    options.scopeKey,
    options.projectLabel,
    options.branch,
  );
  try {
    const instance = new api(payload.title, {
      body: payload.body,
      tag: payload.tag,
    });
    const focus =
      options.focusWindow ??
      (() => {
        if (typeof window !== "undefined") window.focus();
      });
    instance.onclick = () => {
      try {
        focus();
      } catch {}
      options.onSelect?.(options.candidate);
      try {
        instance.close?.();
      } catch {}
    };
    return { candidate: options.candidate, payload, instance };
  } catch {
    return null;
  }
}

export interface BrowserNotificationTracker {
  sync(input: SyncNotificationsInput): SyncNotificationsResult;
  reset(): void;
  getSeenCount(): number;
  getOpenCount(): number;
}

function safeCloseNotification(instance: BrowserNotificationInstance): void {
  try {
    instance.close?.();
  } catch {}
}

function dismissStaleOpenNotifications(
  openNotifications: Map<string, BrowserNotificationInstance>,
  activeKeys?: Set<string>,
): string[] {
  const dismissed: string[] = [];
  for (const [key, instance] of openNotifications) {
    if (activeKeys?.has(key)) continue;
    safeCloseNotification(instance);
    openNotifications.delete(key);
    dismissed.push(key);
  }
  return dismissed;
}

function trackOpenNotification(
  openNotifications: Map<string, BrowserNotificationInstance>,
  key: string,
  instance: BrowserNotificationInstance,
): void {
  const previous = openNotifications.get(key);
  if (previous) safeCloseNotification(previous);
  openNotifications.set(key, instance);
  try {
    const prevOnClose = instance.onclose;
    instance.onclose = (ev?: unknown) => {
      if (openNotifications.get(key) === instance) {
        openNotifications.delete(key);
      }
      return prevOnClose?.(ev);
    };
  } catch {}
}

export function createBrowserNotificationTracker(): BrowserNotificationTracker {
  let bootstrappedScope: string | null = null;
  let seenKeys = new Set<string>();
  const openNotifications = new Map<string, BrowserNotificationInstance>();

  return {
    sync(input: SyncNotificationsInput): SyncNotificationsResult {
      const api = getNotificationApi(input.notificationApi);
      const permission = getNotificationPermission(api);

      if (!input.ready) {
        return {
          bootstrapped: false,
          permission,
          permissionRevoked: input.enabled && permission !== "granted",
          dispatched: [],
          dismissed: [],
        };
      }

      if (bootstrappedScope !== input.scopeKey) {
        const dismissed = dismissStaleOpenNotifications(openNotifications);
        bootstrappedScope = input.scopeKey;
        seenKeys = new Set(input.candidates.map((c) => c.key));
        return {
          bootstrapped: true,
          permission,
          permissionRevoked: input.enabled && permission !== "granted",
          dispatched: [],
          dismissed,
        };
      }

      const activeKeys = new Set(input.candidates.map((c) => c.key));
      const dismissed = dismissStaleOpenNotifications(openNotifications, activeKeys);
      const freshCandidates: PendingNotificationCandidate[] = [];
      for (const candidate of input.candidates) {
        if (!seenKeys.has(candidate.key)) {
          seenKeys.add(candidate.key);
          freshCandidates.push(candidate);
        }
      }

      const permissionRevoked = input.enabled && permission !== "granted";
      if (!input.enabled || permission !== "granted" || freshCandidates.length === 0) {
        return { bootstrapped: false, permission, permissionRevoked, dispatched: [], dismissed };
      }

      const resolvedProjectLabel =
        input.projectLabel !== undefined
          ? input.projectLabel
          : extractProjectLabelFromScope(input.scopeKey);
      const dispatched: DispatchedBrowserNotification[] = [];
      for (const candidate of freshCandidates) {
        const sent = dispatchBrowserNotification({
          candidate,
          scopeKey: input.scopeKey,
          projectLabel: resolvedProjectLabel,
          branch: input.branch,
          notificationApi: api,
          focusWindow: input.focusWindow,
          onSelect: input.onSelect,
        });
        if (sent) {
          trackOpenNotification(openNotifications, candidate.key, sent.instance);
          dispatched.push(sent);
        }
      }

      return { bootstrapped: false, permission, permissionRevoked: false, dispatched, dismissed };
    },

    reset() {
      dismissStaleOpenNotifications(openNotifications);
      bootstrappedScope = null;
      seenKeys = new Set<string>();
    },

    getSeenCount() {
      return seenKeys.size;
    },

    getOpenCount() {
      return openNotifications.size;
    },
  };
}

export function subscribeNotificationPermissionChanges(
  onChange: (permission: BrowserNotificationPermission) => void,
  notificationApi?: BrowserNotificationConstructor | null,
): () => void {
  const sync = () => onChange(getNotificationPermission(notificationApi));
  if (typeof window === "undefined") return () => {};

  window.addEventListener("focus", sync);
  const handleVisibility = () => {
    if (typeof document === "undefined" || document.visibilityState === "visible") {
      sync();
    }
  };
  if (typeof document !== "undefined") {
    document.addEventListener("visibilitychange", handleVisibility);
  }

  let cancelled = false;
  let permStatus: PermissionStatus | null = null;
  if (typeof navigator !== "undefined" && navigator.permissions?.query) {
    navigator.permissions
      .query({ name: "notifications" })
      .then((status) => {
        if (cancelled) return;
        permStatus = status;
        status.addEventListener("change", sync);
      })
      .catch(() => {});
  }

  return () => {
    cancelled = true;
    window.removeEventListener("focus", sync);
    if (typeof document !== "undefined") {
      document.removeEventListener("visibilitychange", handleVisibility);
    }
    permStatus?.removeEventListener("change", sync);
  };
}
