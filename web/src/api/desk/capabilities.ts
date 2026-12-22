import { useQuery } from "@tanstack/react-query";
import * as React from "react";
import { DeskApiError, deskFetch } from "@/api/mutator";
import { setRemoteServerMode } from "./auth-session";

export interface AuthProviderInfo {
  id: string;
  name: string;
  login_url?: string;
}

export interface ServerCapabilities {
  mode: "local" | "remote";
  local_workspace_tools: boolean;
  can_admin: boolean;
  can_backup: boolean;
  can_manage_rag: boolean;
  auth_required: boolean;
  auth_providers: AuthProviderInfo[];
  token_login_enabled: boolean;
  project_prefix?: string;
}

export interface CurrentUser {
  authenticated: boolean;
  actor_id: string;
  display_name: string;
  login?: string;
  email?: string;
  avatar_url?: string;
  provider?: string;
  role?: string;
}

export const LOCAL_DEFAULT_CAPABILITIES: ServerCapabilities = Object.freeze({
  mode: "local",
  local_workspace_tools: true,
  can_admin: true,
  can_backup: true,
  can_manage_rag: true,
  auth_required: false,
  auth_providers: [],
  token_login_enabled: false,
});

export const CAPABILITIES_QUERY_KEY = ["/api/capabilities"] as const;
export const CURRENT_USER_QUERY_KEY = ["/api/auth/me"] as const;

let capabilitiesSnapshot: ServerCapabilities = LOCAL_DEFAULT_CAPABILITIES;
let currentUserSnapshot: CurrentUser | null = null;
const capabilityListeners = new Set<() => void>();
const userListeners = new Set<() => void>();

function emitCapabilities(): void {
  for (const listener of Array.from(capabilityListeners)) listener();
}

function emitCurrentUser(): void {
  for (const listener of Array.from(userListeners)) listener();
}

export function normalizeCapabilities(
  raw: Partial<ServerCapabilities> | null | undefined,
): ServerCapabilities {
  if (!raw || typeof raw !== "object") return LOCAL_DEFAULT_CAPABILITIES;
  const mode = raw.mode === "remote" ? "remote" : "local";
  const isRemote = mode === "remote";
  const canAdmin =
    typeof raw.can_admin === "boolean" ? raw.can_admin : !isRemote;
  const providers: AuthProviderInfo[] = Array.isArray(raw.auth_providers)
    ? raw.auth_providers
        .filter((p): p is AuthProviderInfo => Boolean(p && typeof p.id === "string"))
        .map((p) => ({
          id: p.id.trim(),
          name: (p.name || p.id).trim(),
          login_url: p.login_url?.trim() || undefined,
        }))
        .filter((p) => p.id.length > 0)
    : [];

  return {
    mode,
    local_workspace_tools:
      typeof raw.local_workspace_tools === "boolean"
        ? raw.local_workspace_tools
        : !isRemote,
    can_admin: canAdmin,
    can_backup: typeof raw.can_backup === "boolean" ? raw.can_backup : canAdmin,
    can_manage_rag:
      typeof raw.can_manage_rag === "boolean" ? raw.can_manage_rag : canAdmin,
    auth_required: Boolean(raw.auth_required),
    auth_providers: providers,
    token_login_enabled: Boolean(raw.token_login_enabled),
    project_prefix: raw.project_prefix?.trim() || undefined,
  };
}

export function normalizeCurrentUser(
  raw: Partial<CurrentUser> | null | undefined,
): CurrentUser | null {
  if (!raw || typeof raw !== "object") return null;
  if (raw.authenticated === false) return null;
  const actorId = (raw.actor_id ?? "").trim();
  const displayName = (raw.display_name ?? raw.login ?? "").trim();
  if (!actorId && !displayName) return null;
  return {
    authenticated: raw.authenticated ?? true,
    actor_id: actorId || displayName,
    display_name: displayName || actorId,
    login: raw.login?.trim() || undefined,
    email: raw.email?.trim() || undefined,
    avatar_url: raw.avatar_url?.trim() || undefined,
    provider: raw.provider?.trim() || undefined,
    role: raw.role?.trim() || undefined,
  };
}

export function setServerCapabilitiesSnapshot(next: ServerCapabilities): void {
  capabilitiesSnapshot = next;
  setRemoteServerMode(next.mode === "remote");
  emitCapabilities();
}

export function getServerCapabilitiesSnapshot(): ServerCapabilities {
  return capabilitiesSnapshot;
}

export function subscribeServerCapabilities(listener: () => void): () => void {
  capabilityListeners.add(listener);
  return () => {
    capabilityListeners.delete(listener);
  };
}

export function useServerCapabilitiesSnapshot(): ServerCapabilities {
  return React.useSyncExternalStore(
    subscribeServerCapabilities,
    getServerCapabilitiesSnapshot,
    getServerCapabilitiesSnapshot,
  );
}

export function setCurrentUserSnapshot(next: CurrentUser | null): void {
  currentUserSnapshot = next;
  emitCurrentUser();
}

export function getCurrentUserSnapshot(): CurrentUser | null {
  return currentUserSnapshot;
}

export function subscribeCurrentUser(listener: () => void): () => void {
  userListeners.add(listener);
  return () => {
    userListeners.delete(listener);
  };
}

export function useCurrentUserSnapshot(): CurrentUser | null {
  return React.useSyncExternalStore(
    subscribeCurrentUser,
    getCurrentUserSnapshot,
    getCurrentUserSnapshot,
  );
}

export function resolveCurrentActorSender(fallback = "Вы"): string {
  const user = currentUserSnapshot;
  if (!user?.authenticated) return fallback;
  const label = user.display_name.trim() || user.login?.trim() || "";
  if (!label || label === "local" || label === "operator" || label === "developer") {
    return fallback;
  }
  return label;
}

export async function fetchServerCapabilities(): Promise<ServerCapabilities> {
  try {
    const raw = await deskFetch<Partial<ServerCapabilities>>("/api/capabilities", {
      method: "GET",
      credentials: "same-origin",
    });
    const normalized = normalizeCapabilities(raw);
    setServerCapabilitiesSnapshot(normalized);
    return normalized;
  } catch (err) {
    if (err instanceof DeskApiError && err.status === 401) {
      const remoteUnauth = normalizeCapabilities({
        mode: "remote",
        local_workspace_tools: false,
        can_admin: false,
        can_backup: false,
        can_manage_rag: false,
        auth_required: true,
        token_login_enabled: true,
      });
      setServerCapabilitiesSnapshot(remoteUnauth);
      return remoteUnauth;
    }
    setServerCapabilitiesSnapshot(LOCAL_DEFAULT_CAPABILITIES);
    return LOCAL_DEFAULT_CAPABILITIES;
  }
}

export async function fetchCurrentUser(): Promise<CurrentUser | null> {
  try {
    const raw = await deskFetch<Partial<CurrentUser>>("/api/auth/me", {
      method: "GET",
      credentials: "same-origin",
    });
    const user = normalizeCurrentUser(raw);
    setCurrentUserSnapshot(user);
    return user;
  } catch (err) {
    if (err instanceof DeskApiError && err.status === 401) {
      setCurrentUserSnapshot(null);
      return null;
    }
    setCurrentUserSnapshot(null);
    return null;
  }
}

export function useServerCapabilities(enabled = true) {
  const query = useQuery({
    queryKey: CAPABILITIES_QUERY_KEY,
    queryFn: fetchServerCapabilities,
    enabled,
    staleTime: 60_000,
    retry: false,
    refetchOnWindowFocus: false,
    placeholderData: LOCAL_DEFAULT_CAPABILITIES,
  });

  React.useEffect(() => {
    if (!enabled) {
      setServerCapabilitiesSnapshot(LOCAL_DEFAULT_CAPABILITIES);
    }
  }, [enabled]);

  return {
    capabilities: enabled
      ? (query.data ?? LOCAL_DEFAULT_CAPABILITIES)
      : LOCAL_DEFAULT_CAPABILITIES,
    isLoading: enabled && query.isPending,
    refetch: query.refetch,
  };
}

export function useCurrentUser(enabled = true) {
  const query = useQuery({
    queryKey: CURRENT_USER_QUERY_KEY,
    queryFn: fetchCurrentUser,
    enabled,
    staleTime: 30_000,
    retry: false,
    refetchOnWindowFocus: false,
  });

  React.useEffect(() => {
    if (!enabled) {
      setCurrentUserSnapshot(null);
    }
  }, [enabled]);

  return {
    user: enabled ? (query.data ?? null) : null,
    isLoading: enabled && query.isPending,
    refetch: query.refetch,
  };
}

export function resetCapabilitiesAndUserForTests(): void {
  capabilitiesSnapshot = LOCAL_DEFAULT_CAPABILITIES;
  currentUserSnapshot = null;
  setRemoteServerMode(false);
  emitCapabilities();
  emitCurrentUser();
}
