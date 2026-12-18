import {
  extractProjectLabelFromScope,
  getNotificationApi,
  getNotificationPermission,
  type BrowserNotificationConstructor,
  type BrowserNotificationInstance,
  type BrowserNotificationPermission,
} from "@/lib/browser-notifications";
import {
  normalizeDispatches,
  type CoordinatorStatusResponse,
} from "./types";

export type CoordinatorNotificationKind =
  | "stalled"
  | "breaker_paused"
  | "suggested";

export interface CoordinatorNotificationEvent {
  key: string;
  kind: CoordinatorNotificationKind;
  title: string;
  body: string;
  tag: string;
  dispatchId?: number;
  taskKey?: string;
}

export interface CoordinatorNativeNotifyPayload {
  id: string;
  title: string;
  body: string;
  code?: string;
  branch?: string;
}

export interface SyncCoordinatorNotificationsInput {
  ready: boolean;
  scopeKey: string;
  projectLabel?: string;
  branch?: string;
  status: CoordinatorStatusResponse | null | undefined;
  enabled: boolean;
  isNativeMacApp?: boolean;
  notificationApi?: BrowserNotificationConstructor | null;
  nativePostMessage?: (payload: CoordinatorNativeNotifyPayload) => void;
  focusWindow?: () => void;
  onSelect?: (event: CoordinatorNotificationEvent) => void;
}

export interface DispatchedCoordinatorNotification {
  event: CoordinatorNotificationEvent;
  via: "browser" | "macos";
  instance?: BrowserNotificationInstance;
}

export interface SyncCoordinatorNotificationsResult {
  bootstrapped: boolean;
  permission: BrowserNotificationPermission;
  dispatched: DispatchedCoordinatorNotification[];
}

export interface CoordinatorNotificationTracker {
  sync(input: SyncCoordinatorNotificationsInput): SyncCoordinatorNotificationsResult;
  reset(): void;
  getSeenCount(): number;
}

function normalizeText(value: string): string {
  return value.replace(/\s+/g, " ").trim();
}

function truncateText(value: string, maxLen: number): string {
  const clean = normalizeText(value);
  if (clean.length <= maxLen) return clean;
  return `${clean.slice(0, Math.max(1, maxLen - 1)).trimEnd()}…`;
}

export function extractCoordinatorNotificationEvents(
  status: CoordinatorStatusResponse | null | undefined,
  scopeKey = "default",
): CoordinatorNotificationEvent[] {
  if (!status) return [];
  const safeScope = normalizeText(scopeKey).replace(/\s+/g, "_") || "default";
  const events: CoordinatorNotificationEvent[] = [];

  if (status.paused_by_breaker) {
    const reason = normalizeText(
      status.pause_reason || "Сработал предохранитель координатора",
    );
    const key = `breaker:${reason}`;
    events.push({
      key,
      kind: "breaker_paused",
      title: "Координатор поставлен на паузу",
      body: truncateText(reason, 180),
      tag: `vrn-coord:${safeScope}:${key}`,
    });
  }

  const dispatches = normalizeDispatches(status);
  for (const d of dispatches) {
    if (d.status === "stalled") {
      const key = `stalled:${d.id}`;
      const titleSuffix = d.task_title ? ` — ${d.task_title}` : "";
      events.push({
        key,
        kind: "stalled",
        title: truncateText(
          `Завис запуск ${d.task_key} (${d.part_key})${titleSuffix}`,
          120,
        ),
        body: truncateText(
          `Агент ${d.profile_id || "CLI"} не проявляет активности. Откройте #coordinator для проверки.`,
          180,
        ),
        tag: `vrn-coord:${safeScope}:${key}`,
        dispatchId: d.id,
        taskKey: d.task_key,
      });
    } else if (d.status === "pending_confirm") {
      const key = `suggested:${d.id}:${d.plan_version}`;
      const titleSuffix = d.task_title ? ` — ${d.task_title}` : "";
      events.push({
        key,
        kind: "suggested",
        title: truncateText(
          `Координатор предлагает ${d.task_key} (${d.part_key})${titleSuffix}`,
          120,
        ),
        body: truncateText(
          `Подтвердите запуск задачи в панели координатора${d.profile_id ? ` (профиль: ${d.profile_id})` : ""}.`,
          180,
        ),
        tag: `vrn-coord:${safeScope}:${key}`,
        dispatchId: d.id,
        taskKey: d.task_key,
      });
    }
  }

  return events;
}

function formatCoordinatorBrowserTitle(
  baseTitle: string,
  scopeKey: string,
  projectLabel?: string,
  branch?: string,
): string {
  const resolvedProject =
    projectLabel !== undefined
      ? projectLabel
      : extractProjectLabelFromScope(scopeKey);
  const cleanProject = resolvedProject ? normalizeText(resolvedProject) : "";
  const cleanBranch = branch ? normalizeText(branch) : "";
  const prefix = [cleanProject, cleanBranch].filter(Boolean).join(" · ");
  if (!prefix) return baseTitle;
  return truncateText(`${prefix} · ${baseTitle}`, 120);
}

function dispatchNativeCoordinatorNotifications(
  events: CoordinatorNotificationEvent[],
  input: SyncCoordinatorNotificationsInput,
): DispatchedCoordinatorNotification[] {
  const notifyHandler =
    typeof window !== "undefined"
      ? window.webkit?.messageHandlers?.vernierNotify
      : undefined;
  const hasNativePost = typeof input.nativePostMessage === "function";
  const hasHostHandler = typeof notifyHandler?.postMessage === "function";
  if (!hasNativePost && !hasHostHandler) return [];

  const branch = input.branch?.trim();
  const dispatched: DispatchedCoordinatorNotification[] = [];
  for (const ev of events) {
    const payload: CoordinatorNativeNotifyPayload = {
      id: ev.tag,
      title: ev.title,
      body: ev.body,
      code: "coordinator",
      ...(branch ? { branch } : {}),
    };
    try {
      if (input.nativePostMessage) {
        input.nativePostMessage(payload);
      } else if (notifyHandler) {
        notifyHandler.postMessage(payload);
      }
      dispatched.push({ event: ev, via: "macos" });
    } catch {}
  }
  return dispatched;
}

function dispatchBrowserCoordinatorNotifications(
  events: CoordinatorNotificationEvent[],
  input: SyncCoordinatorNotificationsInput,
  api: BrowserNotificationConstructor,
): DispatchedCoordinatorNotification[] {
  const focus =
    input.focusWindow ??
    (() => {
      if (typeof window !== "undefined") window.focus();
    });
  const dispatched: DispatchedCoordinatorNotification[] = [];
  for (const ev of events) {
    try {
      const title = formatCoordinatorBrowserTitle(
        ev.title,
        input.scopeKey,
        input.projectLabel,
        input.branch,
      );
      const instance = new api(title, { body: ev.body, tag: ev.tag });
      instance.onclick = () => {
        try {
          focus();
        } catch {}
        input.onSelect?.(ev);
        try {
          instance.close?.();
        } catch {}
      };
      dispatched.push({ event: ev, via: "browser", instance });
    } catch {}
  }
  return dispatched;
}

export function createCoordinatorNotificationTracker(): CoordinatorNotificationTracker {
  let bootstrappedScope: string | null = null;
  let seenKeys = new Set<string>();
  let activeBreakerKeys = new Set<string>();

  return {
    sync(input: SyncCoordinatorNotificationsInput): SyncCoordinatorNotificationsResult {
      const api = getNotificationApi(input.notificationApi);
      const permission = getNotificationPermission(api);

      if (!input.ready || !input.status) {
        return { bootstrapped: false, permission, dispatched: [] };
      }

      const events = extractCoordinatorNotificationEvents(
        input.status,
        input.scopeKey,
      );

      // Allow future circuit-breaker trips to notify again after operator unpauses.
      const currentBreakerKeys = new Set(
        events.filter((e) => e.kind === "breaker_paused").map((e) => e.key),
      );
      for (const prevKey of activeBreakerKeys) {
        if (!currentBreakerKeys.has(prevKey)) {
          seenKeys.delete(prevKey);
        }
      }
      activeBreakerKeys = currentBreakerKeys;

      if (bootstrappedScope !== input.scopeKey) {
        bootstrappedScope = input.scopeKey;
        seenKeys = new Set(events.map((e) => e.key));
        return { bootstrapped: true, permission, dispatched: [] };
      }

      const fresh: CoordinatorNotificationEvent[] = [];
      for (const ev of events) {
        if (!seenKeys.has(ev.key)) {
          seenKeys.add(ev.key);
          fresh.push(ev);
        }
      }

      if (!input.enabled || fresh.length === 0) {
        return { bootstrapped: false, permission, dispatched: [] };
      }

      if (input.isNativeMacApp) {
        const dispatched = dispatchNativeCoordinatorNotifications(fresh, input);
        return { bootstrapped: false, permission, dispatched };
      }

      if (!api || permission !== "granted") {
        return { bootstrapped: false, permission, dispatched: [] };
      }

      const dispatched = dispatchBrowserCoordinatorNotifications(fresh, input, api);
      return { bootstrapped: false, permission, dispatched };
    },

    reset() {
      bootstrappedScope = null;
      seenKeys = new Set<string>();
      activeBreakerKeys = new Set<string>();
    },

    getSeenCount() {
      return seenKeys.size;
    },
  };
}
