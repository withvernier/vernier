import { openAgentChanges, openLiveWorkspace } from "./macos-live-actions";
import * as React from "react";
import { toast } from "sonner";
import { z } from "zod";
import { isRunHeld, useRunHoldStoreVersion } from "@/api/desk/hold";
import { requestOpenAgentChat } from "@/features/coordinator/coordinator-events";
import { workspaceLabels } from "@/features/desk/sheets/workspace-labels";
import { toggleVisibleWorkspace } from "@/features/desk/sheets/workspace-mac";
import type { DeskOverlayMode } from "@/features/desk/desk-overlay-stage";
import { openOnboardingModal } from "@/features/onboarding/onboarding-store";
import { LEVEL_COLOR } from "@/lib/color-coding";
import {
  applyExternalLocale,
  getLocale,
  LOCALE_STORAGE_KEY,
  t,
} from "@/lib/i18n";
import {
  MacosBadgePayloadSchema,
  MacosMenuStatePayloadSchema,
  MacosNotifyControlActionSchema,
  MacosNotifyDismissPayloadSchema,
  MacosNotifyPayloadSchema,
  type MacosToastKind,
  parseMacosNativeCommand,
  parseMacosNotifyStatus,
  safeParseWithSchema,
} from "@/lib/runtime-schemas";
import { parsePriorityPrefix, type StreamEntity } from "@/lib/stream-items";

declare global {
  interface Window {
    webkit?: {
      messageHandlers?: {
        vernierTheme?: {
          postMessage: (
            value:
              | "dark"
              | "light"
              | { mode: "dark" | "light"; theme?: string; backgroundHex?: string },
          ) => void;
        };
        vernierWindow?: { postMessage: (action: "drag" | "zoom") => void };
        vernierBadge?: { postMessage: (count: number) => void };
        vernierSettings?: { postMessage: (action: "open") => void };
        vernierMenuState?: {
          postMessage: (payload: {
            project: string;
            branch?: string;
            pending: { code: string; title: string; level: string }[];
            activeRuns: { code: string; title: string; part: string; holdActive?: boolean; leaseFingerprint?: string }[];
          }) => void;
        };
        vernierNotify?: {
          postMessage: (payload: {
            id: string;
            title: string;
            body: string;
            code?: string;
            branch?: string;
          }) => void;
        };
        vernierNotifyDismiss?: {
          postMessage: (payload: { ids: string[] }) => void;
        };
        vernierNotifyControl?: {
          postMessage: (action: "toggle" | "test" | "status" | "open-settings") => void;
        };
        vernierSetLocale?: {
          postMessage: (locale: string) => void;
        };
        vernierInstallCLI?: {
          postMessage: (
            action: "install" | "status" | { action: "install" | "status" },
          ) => void;
        };
      };
    };
    __VERNIER_LOCALE__?: string;
    __vernierNativeLocale?: (locale: unknown) => void;
    __vernierNativeCommand?: (cmd: unknown) => void;
    __vernierNativeNotifyStatus?: (payload: unknown) => void;
    __vernierNativeCLIStatus?: (payload: unknown) => void;
  }
}

export function extractLocaleFromBridgeEvent(raw: unknown): string | null {
  if (typeof raw === "string") {
    const trimmed = raw.trim();
    return trimmed || null;
  }
  if (raw && typeof raw === "object") {
    const obj = raw as { detail?: unknown; locale?: unknown };
    if (obj.detail !== undefined) {
      return extractLocaleFromBridgeEvent(obj.detail);
    }
    if (typeof obj.locale === "string") {
      const trimmed = obj.locale.trim();
      return trimmed || null;
    }
  }
  return null;
}

export interface MacosNotifyPayload {
  id: string;
  title: string;
  body: string;
  code?: string;
  branch?: string;
}

const MacosNotifyPayloadWithBranchSchema = MacosNotifyPayloadSchema.extend({
  branch: z.string().optional(),
});

const MacosMenuStatePayloadWithBranchSchema = MacosMenuStatePayloadSchema.extend({
  branch: z.string().optional(),
});

export interface MacosNotifyDismissPayload {
  ids: string[];
}

export interface MacosNotifyHandlers {
  notify?: { postMessage: (payload: MacosNotifyPayload) => void } | null;
  dismiss?: { postMessage: (payload: MacosNotifyDismissPayload) => void } | null;
}

export interface SyncMacosNotificationsInput {
  ready: boolean;
  scopeKey: string;
  fallbackBranch?: string;
  entities: StreamEntity[];
  enabled: boolean;
  handlers: MacosNotifyHandlers;
}

export interface SyncMacosNotificationsResult {
  bootstrapped: boolean;
  dispatched: MacosNotifyPayload[];
  dismissed: string[];
}

export interface MacosNotificationTracker {
  sync(input: SyncMacosNotificationsInput): SyncMacosNotificationsResult;
  reset(dismissHandler?: MacosNotifyHandlers["dismiss"]): string[];
  getActiveCount(): number;
}

export function macosNotificationKey(entity: StreamEntity): string {
  const token =
    entity.liveRef?.requestId ??
    entity.liveRef?.letterId ??
    entity.liveRef?.merge?.sha ??
    entity.sha ??
    "";
  return `${entity.code}:${entity.level}:${token}`;
}

function postWebkitMessage<T>(
  handler: { postMessage?: (payload: T) => void } | null | undefined,
  schema: z.ZodType<T>,
  payload: unknown,
): boolean {
  if (!handler || typeof handler.postMessage !== "function") return false;
  const parsed = safeParseWithSchema(schema, payload);
  if (!parsed.ok) return false;
  try {
    handler.postMessage(parsed.data);
    return true;
  } catch {
    return false;
  }
}

function postMacosDismiss(
  handler: MacosNotifyHandlers["dismiss"],
  ids: string[],
): void {
  if (!handler || ids.length === 0) return;
  postWebkitMessage(handler, MacosNotifyDismissPayloadSchema, { ids });
}

export function createMacosNotificationTracker(): MacosNotificationTracker {
  let bootstrappedScope: string | null = null;
  let seenIds = new Set<string>();
  let activeIds = new Set<string>();
  let deliveredIds = new Set<string>();

  return {
    sync(input: SyncMacosNotificationsInput): SyncMacosNotificationsResult {
      if (!input.ready) {
        return { bootstrapped: false, dispatched: [], dismissed: [] };
      }

      const currentPending = input.entities.filter(
        (e) => e.isPending && !e.closedStatus && e.origin === "internal",
      );
      const currentKeyEntries = currentPending.map((entity) => ({
        entity,
        key: macosNotificationKey(entity),
      }));
      const currentPendingKeys = new Set(currentKeyEntries.map((entry) => entry.key));

      if (bootstrappedScope !== input.scopeKey) {
        const dismissed = Array.from(deliveredIds);
        postMacosDismiss(input.handlers.dismiss, dismissed);
        bootstrappedScope = input.scopeKey;
        seenIds = new Set(currentPendingKeys);
        activeIds = new Set(currentPendingKeys);
        deliveredIds = new Set<string>();
        return { bootstrapped: true, dispatched: [], dismissed };
      }

      const dismissed: string[] = [];
      for (const id of activeIds) {
        if (!currentPendingKeys.has(id)) {
          activeIds.delete(id);
          deliveredIds.delete(id);
          dismissed.push(id);
        }
      }
      postMacosDismiss(input.handlers.dismiss, dismissed);

      const dispatched: MacosNotifyPayload[] = [];
      for (const { entity, key } of currentKeyEntries) {
        activeIds.add(key);
        if (seenIds.has(key)) continue;
        seenIds.add(key);
        if (!input.enabled || !input.handlers.notify) continue;
        const cleanTitle = parsePriorityPrefix(entity.taskItem?.title || entity.title).cleanTitle;
        const branch = entity.branch?.trim() || input.fallbackBranch?.trim() || "";
        const payload: MacosNotifyPayload = {
          id: key,
          title: t("common.waitingDecision", {
            code: entity.code,
            level: LEVEL_COLOR[entity.level]?.gateCode ?? entity.level,
          }),
          body: cleanTitle,
          code: entity.code,
          ...(branch ? { branch } : {}),
        };
        if (
          postWebkitMessage(
            input.handlers.notify,
            MacosNotifyPayloadWithBranchSchema,
            payload,
          )
        ) {
          deliveredIds.add(key);
          dispatched.push(payload);
        }
      }

      return { bootstrapped: false, dispatched, dismissed };
    },

    reset(dismissHandler?: MacosNotifyHandlers["dismiss"]): string[] {
      const dismissed = Array.from(deliveredIds);
      postMacosDismiss(dismissHandler, dismissed);
      bootstrappedScope = null;
      seenIds = new Set<string>();
      activeIds = new Set<string>();
      deliveredIds = new Set<string>();
      return dismissed;
    },

    getActiveCount() {
      return activeIds.size;
    },
  };
}

interface MacosBridgeOptions {
  displayProject: string;
  activeBranch?: string;
  pendingCount: number;
  entities: StreamEntity[];
  notificationsReady: boolean;
  setKitOpen: React.Dispatch<React.SetStateAction<boolean>>;
  setActiveOverlay: React.Dispatch<React.SetStateAction<DeskOverlayMode>>;
  toggleOverlay: (target: Exclude<DeskOverlayMode, null>) => void;
  openPrimaryEntity: (code: string) => void;
  openStreamSheet: () => void;
  setNewTaskOpen: React.Dispatch<React.SetStateAction<boolean>>;
  toggleTheme?: () => void;
  setDark?: React.Dispatch<React.SetStateAction<boolean>>;
  refresh: () => void;
}

export function buildNativeMenuPayload(
  displayProject: string,
  entities: StreamEntity[],
  activeBranch?: string,
) {
  const pending = entities
    .filter((e) => e.isPending && !e.closedStatus && e.origin === "internal")
    .slice(0, 8)
    .map((e) => ({
      code: e.code,
      title: parsePriorityPrefix(e.taskItem?.title || e.title).cleanTitle,
      level: e.level,
    }));
  const activeRuns = entities
    .filter((e) => !e.closedStatus && e.runs.length > 0)
    .flatMap((e) => e.runs.map((run) => ({
      code: e.code,
      title: parsePriorityPrefix(e.taskItem?.title || e.title).cleanTitle,
      // The native queue has one subtitle. Include the run number so a
      // replacement on the same part cannot inherit an old menu action.
      part: run.id ? `${run.part} · #${run.id}` : run.part || "",
      holdActive: isRunHeld(run.id, run.hold_active),
      ...(run.lease_fingerprint ? { leaseFingerprint: run.lease_fingerprint } : {}),
    })));
  const branch = activeBranch?.trim();
  return {
    project: displayProject,
    ...(branch ? { branch } : {}),
    pending,
    activeRuns,
  };
}

export type NativeCommandOptions = Pick<
  MacosBridgeOptions,
  | "setKitOpen"
  | "setActiveOverlay"
  | "toggleOverlay"
  | "openPrimaryEntity"
  | "openStreamSheet"
  | "setNewTaskOpen"
  | "toggleTheme"
  | "setDark"
  | "refresh"
> & { entities?: StreamEntity[] };

export function dispatchNativeCommand(
  rawCmd: unknown,
  opts: NativeCommandOptions,
): boolean {
  if (typeof rawCmd === "string" && rawCmd.trim() === "onboarding") {
    opts.setKitOpen(false);
    opts.setActiveOverlay(null);
    openOnboardingModal();
    return true;
  }
  const parsed = parseMacosNativeCommand(rawCmd);
  if (!parsed.ok) return false;
  const cmd = parsed.data;

  if (cmd.startsWith("live:changes:")) {
    const code = cmd.slice("live:changes:".length);
    opts.setKitOpen(false);
    opts.setActiveOverlay(null);
    opts.openPrimaryEntity(code);
    openAgentChanges(code);
    return true;
  }
  if (cmd.startsWith("live:")) {
    openLiveWorkspace(cmd, opts.entities ?? [], opts.refresh);
    return true;
  }
  if (cmd.startsWith("open:")) {
    const code = cmd.slice(5).trim();
    if (code.toLowerCase() === "coordinator") {
      opts.setKitOpen(false);
      opts.setActiveOverlay(null);
      requestOpenAgentChat();
      return true;
    }
    if (code) {
      opts.setKitOpen(false);
      opts.setActiveOverlay(null);
      opts.openPrimaryEntity(code);
      return true;
    }
    return false;
  }
  switch (cmd) {
    case "coordinator":
      opts.setKitOpen(false);
      opts.setActiveOverlay(null);
      requestOpenAgentChat();
      return true;
    case "stream":
      opts.setActiveOverlay(null);
      opts.openStreamSheet();
      return true;
    case "today":
      opts.toggleOverlay({ kind: "today" });
      return true;
    case "knowledge":
      opts.toggleOverlay({ kind: "knowledge", tab: "catalog" });
      return true;
    case "graph":
      opts.toggleOverlay({ kind: "graph" });
      return true;
    case "expose":
      opts.toggleOverlay({ kind: "expose" });
      return true;
    case "search":
      opts.setActiveOverlay(null);
      return true;
    case "agent-workspace":
      if (!toggleVisibleWorkspace()) toast.info(workspaceLabels[getLocale()].pickTask);
      return true;
    case "new-task":
      opts.setNewTaskOpen(true);
      return true;
    case "toggle-theme":
      if (opts.toggleTheme) opts.toggleTheme();
      else opts.setDark?.((v) => !v);
      return true;
    case "refresh":
      opts.refresh();
      return true;
    default:
      return false;
  }
}

export interface NativeNotifyStatusCallbacks {
  setEnabled: (enabled: boolean) => void;
  notifyToast?: (kind: MacosToastKind, message: string) => void;
}

export function applyNativeNotifyStatus(
  rawPayload: unknown,
  callbacks: NativeNotifyStatusCallbacks,
): boolean {
  const parsed = parseMacosNotifyStatus(rawPayload);
  if (!parsed.ok) return false;
  callbacks.setEnabled(parsed.data.enabled);
  if (parsed.data.toastMessage) {
    const kind: MacosToastKind = parsed.data.toastKind ?? "info";
    if (callbacks.notifyToast) {
      callbacks.notifyToast(kind, parsed.data.toastMessage);
    } else if (kind === "success") {
      toast.success(parsed.data.toastMessage);
    } else if (kind === "warning") {
      toast.warning(parsed.data.toastMessage);
    } else if (kind === "error") {
      toast.error(parsed.data.toastMessage);
    } else {
      toast.info(parsed.data.toastMessage);
    }
  }
  return true;
}

function useMacosLocaleBridge() {
  React.useEffect(() => {
    if (typeof document !== "undefined" && document.documentElement) {
      document.documentElement.lang = getLocale();
    }
    const nativeInitial = window.__VERNIER_LOCALE__;
    let hasStoredPreference = false;
    try {
      hasStoredPreference = Boolean(window.localStorage?.getItem(LOCALE_STORAGE_KEY));
    } catch {
      hasStoredPreference = false;
    }
    if (!hasStoredPreference && typeof nativeInitial === "string" && nativeInitial.trim()) {
      applyExternalLocale(nativeInitial);
    }

    const handleLocaleInbound = (raw: unknown) => {
      const next = extractLocaleFromBridgeEvent(raw);
      if (next) {
        applyExternalLocale(next);
      }
    };
    const onCustomEvent = (event: Event) => handleLocaleInbound(event);
    window.__vernierNativeLocale = handleLocaleInbound;
    window.addEventListener("vernierLocale", onCustomEvent);
    return () => {
      delete window.__vernierNativeLocale;
      window.removeEventListener("vernierLocale", onCustomEvent);
    };
  }, []);
}

export function useMacosBridge({
  displayProject,
  activeBranch,
  pendingCount,
  entities,
  notificationsReady,
  setKitOpen,
  setActiveOverlay,
  toggleOverlay,
  openPrimaryEntity,
  openStreamSheet,
  setNewTaskOpen,
  toggleTheme,
  setDark,
  refresh,
}: MacosBridgeOptions) {
  const trimmedBranch = activeBranch?.trim() ?? "";
  const isNativeMacApp =
    typeof window !== "undefined" &&
    typeof window.webkit?.messageHandlers?.vernierNotifyControl?.postMessage ===
      "function";
  const [nativeNotifyEnabled, setNativeNotifyEnabled] = React.useState<boolean>(false);
  const holdVersion = useRunHoldStoreVersion();

  React.useEffect(() => {
    document.title =
      pendingCount > 0
        ? `(${pendingCount}) ${displayProject} — Vernier Desk`
        : `${displayProject} — Vernier Desk`;
    postWebkitMessage(
      window.webkit?.messageHandlers?.vernierBadge,
      MacosBadgePayloadSchema,
      pendingCount,
    );
  }, [pendingCount, displayProject]);

  React.useEffect(() => {
    void holdVersion;
    postWebkitMessage(
      window.webkit?.messageHandlers?.vernierMenuState,
      MacosMenuStatePayloadWithBranchSchema,
      buildNativeMenuPayload(displayProject, entities, trimmedBranch),
    );
  }, [entities, displayProject, trimmedBranch, holdVersion]);

  useMacosLocaleBridge();

  React.useEffect(() => {
    window.__vernierNativeCommand = (rawCmd: unknown) => {
      dispatchNativeCommand(rawCmd, {
        entities,
        setKitOpen,
        setActiveOverlay,
        toggleOverlay,
        openPrimaryEntity,
        openStreamSheet,
        setNewTaskOpen,
        toggleTheme,
        setDark,
        refresh,
      });
    };
    return () => {
      delete window.__vernierNativeCommand;
    };
  }, [entities, refresh, openPrimaryEntity, openStreamSheet, toggleOverlay, setKitOpen, setActiveOverlay, setNewTaskOpen, toggleTheme, setDark]);

  React.useEffect(() => {
    if (!isNativeMacApp) return;
    window.__vernierNativeNotifyStatus = (rawPayload: unknown) => {
      applyNativeNotifyStatus(rawPayload, {
        setEnabled: setNativeNotifyEnabled,
      });
    };
    postWebkitMessage(
      window.webkit?.messageHandlers?.vernierNotifyControl,
      MacosNotifyControlActionSchema,
      "status",
    );
    return () => {
      delete window.__vernierNativeNotifyStatus;
    };
  }, [isNativeMacApp]);

  const macNotifyTrackerRef = React.useRef<MacosNotificationTracker | null>(null);
  if (!macNotifyTrackerRef.current) {
    macNotifyTrackerRef.current = createMacosNotificationTracker();
  }
  const macScopeKey = `${displayProject}:${trimmedBranch}`;
  React.useEffect(() => {
    const notifyHandler = window.webkit?.messageHandlers?.vernierNotify;
    const dismissHandler = window.webkit?.messageHandlers?.vernierNotifyDismiss;
    if (!notifyHandler && !dismissHandler) return;
    macNotifyTrackerRef.current!.sync({
      ready: notificationsReady,
      scopeKey: macScopeKey,
      fallbackBranch: trimmedBranch || undefined,
      entities,
      enabled: nativeNotifyEnabled,
      handlers: { notify: notifyHandler, dismiss: dismissHandler },
    });
  }, [macScopeKey, trimmedBranch, entities, notificationsReady, nativeNotifyEnabled]);

  return { isNativeMacApp, nativeNotifyEnabled };
}
