import { useQuery } from "@tanstack/react-query";
import * as React from "react";
import { subscribeWithSelector } from "zustand/middleware";
import { createStore } from "zustand/vanilla";
import { getCapabilities } from "@/api/generated/desk";
import type { CapabilitiesResponse } from "@/api/generated/model/capabilitiesResponse";
import { setRemoteServerMode } from "./auth-session";
import { deskFetch, getDeskApiError } from "./http-helpers";

export interface AuthProviderInfo {
  id: string;
  name: string;
  login_url?: string;
}

export type RawAuthProviderInput = string | Partial<AuthProviderInfo>;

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

export type RawServerCapabilities = Partial<Omit<ServerCapabilities, "auth_providers">> & {
  auth_providers?: ReadonlyArray<RawAuthProviderInput> | null;
};

export interface CurrentUser {
  authenticated: boolean;
  actor_id: string;
  display_name: string;
  login?: string;
  email?: string;
  git_name?: string;
  git_email?: string;
  avatar_url?: string;
  provider?: string;
  role?: string;
  mode?: string;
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

export interface ServerCapabilitiesStoreState {
  capabilities: ServerCapabilities;
  currentUser: CurrentUser | null;
  capabilitiesRev: number;
  currentUserRev: number;
  setCapabilities: (next: ServerCapabilities) => void;
  setCurrentUser: (next: CurrentUser | null) => void;
  reset: () => void;
}

export const serverCapabilitiesStore =
  createStore<ServerCapabilitiesStoreState>()(
    subscribeWithSelector((set) => ({
      capabilities: LOCAL_DEFAULT_CAPABILITIES,
      currentUser: null,
      capabilitiesRev: 0,
      currentUserRev: 0,
      setCapabilities: (next) =>
        set((state) => ({
          capabilities: next,
          capabilitiesRev: state.capabilitiesRev + 1,
        })),
      setCurrentUser: (next) =>
        set((state) => ({
          currentUser: next,
          currentUserRev: state.currentUserRev + 1,
        })),
      reset: () =>
        set((state) => ({
          capabilities: LOCAL_DEFAULT_CAPABILITIES,
          currentUser: null,
          capabilitiesRev: state.capabilitiesRev + 1,
          currentUserRev: state.currentUserRev + 1,
        })),
    })),
  );

const PROVIDER_LABELS: Record<string, string> = {
  github: "GitHub",
  gitlab: "GitLab",
  gitea: "Gitea",
};

export function formatAuthProviderName(id: string): string {
  const cleaned = id.trim();
  if (!cleaned) return "";
  const known = PROVIDER_LABELS[cleaned.toLowerCase()];
  if (known) return known;
  return cleaned.charAt(0).toUpperCase() + cleaned.slice(1);
}

function normalizeAuthProvider(raw: RawAuthProviderInput): AuthProviderInfo | null {
  if (typeof raw === "string") {
    const id = raw.trim().toLowerCase();
    if (!id) return null;
    return {
      id,
      name: formatAuthProviderName(id),
      login_url: `/api/auth/login/${encodeURIComponent(id)}`,
    };
  }
  if (!raw || typeof raw !== "object" || typeof raw.id !== "string") {
    return null;
  }
  const id = raw.id.trim();
  if (!id) return null;
  const name = raw.name?.trim() || formatAuthProviderName(id);
  const loginUrl = raw.login_url?.trim() || undefined;
  return loginUrl ? { id, name, login_url: loginUrl } : { id, name };
}

export function normalizeCapabilities(
  raw: RawServerCapabilities | CapabilitiesResponse | null | undefined,
): ServerCapabilities {
  if (!raw || typeof raw !== "object") return LOCAL_DEFAULT_CAPABILITIES;
  const mode = raw.mode === "remote" ? "remote" : "local";
  const isRemote = mode === "remote";
  const canAdmin =
    typeof raw.can_admin === "boolean" ? raw.can_admin : !isRemote;
  const providers: AuthProviderInfo[] = [];
  if (Array.isArray(raw.auth_providers)) {
    const seen = new Set<string>();
    for (const item of raw.auth_providers) {
      const normalized = normalizeAuthProvider(item);
      if (!normalized) continue;
      const key = normalized.id.toLowerCase();
      if (seen.has(key)) continue;
      seen.add(key);
      providers.push(normalized);
    }
  }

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
    auth_required:
      typeof raw.auth_required === "boolean" ? raw.auth_required : isRemote,
    auth_providers: providers,
    token_login_enabled:
      typeof raw.token_login_enabled === "boolean"
        ? raw.token_login_enabled
        : isRemote,
    project_prefix:
      typeof raw.project_prefix === "string" && raw.project_prefix.trim()
        ? raw.project_prefix.trim()
        : undefined,
  };
}

export function normalizeCurrentUser(
  raw: Partial<CurrentUser> | null | undefined,
): CurrentUser | null {
  if (!raw || typeof raw !== "object") return null;
  if (raw.authenticated === false) return null;
  const actorId = (raw.actor_id ?? "").trim();
  const gitName = raw.git_name?.trim() || undefined;
  const gitEmail = raw.git_email?.trim() || undefined;
  const login = raw.login?.trim() || undefined;
  const email = raw.email?.trim() || gitEmail || undefined;
  const displayName = (raw.display_name ?? gitName ?? login ?? "").trim();
  if (!actorId && !displayName) return null;
  return {
    authenticated: raw.authenticated ?? true,
    actor_id: actorId || displayName,
    display_name: displayName || actorId,
    login,
    email,
    git_name: gitName,
    git_email: gitEmail,
    avatar_url: raw.avatar_url?.trim() || undefined,
    provider: raw.provider?.trim() || undefined,
    role: raw.role?.trim() || undefined,
    mode: raw.mode?.trim() || undefined,
  };
}

export function setServerCapabilitiesSnapshot(next: ServerCapabilities): void {
  setRemoteServerMode(next.mode === "remote");
  serverCapabilitiesStore.getState().setCapabilities(next);
}

export function getServerCapabilitiesSnapshot(): ServerCapabilities {
  return serverCapabilitiesStore.getState().capabilities;
}

export function subscribeServerCapabilities(listener: () => void): () => void {
  return serverCapabilitiesStore.subscribe(
    (state) => state.capabilitiesRev,
    () => listener(),
  );
}

export function useServerCapabilitiesSnapshot(): ServerCapabilities {
  return React.useSyncExternalStore(
    subscribeServerCapabilities,
    getServerCapabilitiesSnapshot,
    getServerCapabilitiesSnapshot,
  );
}

export function setCurrentUserSnapshot(next: CurrentUser | null): void {
  serverCapabilitiesStore.getState().setCurrentUser(next);
}

export function getCurrentUserSnapshot(): CurrentUser | null {
  return serverCapabilitiesStore.getState().currentUser;
}

export function subscribeCurrentUser(listener: () => void): () => void {
  return serverCapabilitiesStore.subscribe(
    (state) => state.currentUserRev,
    () => listener(),
  );
}

export function useCurrentUserSnapshot(): CurrentUser | null {
  return React.useSyncExternalStore(
    subscribeCurrentUser,
    getCurrentUserSnapshot,
    getCurrentUserSnapshot,
  );
}

export function resolveCurrentActorSender(fallback = "Вы"): string {
  const user = serverCapabilitiesStore.getState().currentUser;
  if (!user?.authenticated) return fallback;
  const label = user.display_name.trim() || user.login?.trim() || "";
  if (!label || label === "local" || label === "operator" || label === "developer") {
    return fallback;
  }
  return label;
}

export async function fetchServerCapabilities(): Promise<ServerCapabilities> {
  try {
    const raw = await getCapabilities({ credentials: "same-origin" });
    const normalized = normalizeCapabilities(raw);
    setServerCapabilitiesSnapshot(normalized);
    return normalized;
  } catch (err) {
    const status = getDeskApiError(err)?.status;
    if (status === 401) {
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
    if (status === 404) {
      setServerCapabilitiesSnapshot(LOCAL_DEFAULT_CAPABILITIES);
      return LOCAL_DEFAULT_CAPABILITIES;
    }
    return serverCapabilitiesStore.getState().capabilities;
  }
}

export async function fetchCurrentUser(): Promise<CurrentUser | null> {
  try {
    const raw = await deskFetch<Partial<CurrentUser>>("/api/auth/me", {
      method: "GET",
    });
    const user = normalizeCurrentUser(raw);
    setCurrentUserSnapshot(user);
    return user;
  } catch {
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
  setRemoteServerMode(false);
  serverCapabilitiesStore.getState().reset();
}
