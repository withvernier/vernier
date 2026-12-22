import * as React from "react";
import { t } from "@/lib/i18n";
import { scopedStorageKey } from "@/lib/scoped-storage";

export const AUTH_REQUIRED_EVENT = "vernier:auth-required";
const SESSION_TOKEN_BASE_KEY = "vernier.auth.session_token";
const CUSTOM_SERVER_BASE_KEY = "vernier.remote.base_url";

export interface AuthRequiredDetail {
  status: number;
  url?: string;
  detail?: string;
  at: number;
}

let customBaseUrl: string | null = null;
let remoteServerMode = false;
let authRequiredDetail: AuthRequiredDetail | null = null;
let inMemoryToken = "";
const authListeners = new Set<() => void>();

function notifyAuthListeners(): void {
  for (const listener of Array.from(authListeners)) {
    listener();
  }
}

export function normalizeBaseUrl(raw: string | null | undefined): string {
  const trimmed = (raw ?? "").trim();
  if (!trimmed || trimmed === "/") return "";
  return trimmed.replace(/\/+$/, "");
}

export function detectProjectBasePath(pathname?: string): string {
  const path =
    pathname ??
    (typeof window !== "undefined" ? window.location?.pathname ?? "" : "");
  const match = /^(\/p\/[^/?#]+)(?:\/|$)/.exec(path);
  return match?.[1] ? match[1].replace(/\/+$/, "") : "";
}

function readStoredBaseUrl(): string {
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return "";
    return normalizeBaseUrl(window.sessionStorage.getItem(CUSTOM_SERVER_BASE_KEY));
  } catch {
    return "";
  }
}

export function getDeskBaseUrl(): string {
  if (customBaseUrl !== null) return customBaseUrl;
  const stored = readStoredBaseUrl();
  if (stored) return stored;
  return detectProjectBasePath();
}

export function setDeskBaseUrl(next: string | null): void {
  const normalized = next === null ? null : normalizeBaseUrl(next);
  customBaseUrl = normalized;
  try {
    if (typeof window !== "undefined" && window.sessionStorage) {
      if (normalized) {
        window.sessionStorage.setItem(CUSTOM_SERVER_BASE_KEY, normalized);
      } else {
        window.sessionStorage.removeItem(CUSTOM_SERVER_BASE_KEY);
      }
    }
  } catch {
    // Ignore restricted sessionStorage contexts.
  }
}

export function resolveDeskUrl(path: string, baseUrlOverride?: string): string {
  if (/^https?:\/\//i.test(path)) return path;
  const base =
    baseUrlOverride !== undefined
      ? normalizeBaseUrl(baseUrlOverride)
      : getDeskBaseUrl();
  if (!base) return path;
  const normalizedPath = path.startsWith("/") ? path : `/${path}`;
  if (normalizedPath === base || normalizedPath.startsWith(`${base}/`)) {
    return normalizedPath;
  }
  return `${base}${normalizedPath}`;
}

export function isApiDeskPath(url: string): boolean {
  if (url.startsWith("/api/")) return true;
  if (/^\/p\/[^/?#]+\/api\//.test(url)) return true;
  if (/^https?:\/\//i.test(url)) {
    try {
      const parsed = new URL(url);
      return (
        parsed.pathname.startsWith("/api/") ||
        /^\/p\/[^/?#]+\/api\//.test(parsed.pathname)
      );
    } catch {
      return false;
    }
  }
  return false;
}

export function isRemoteServerMode(): boolean {
  return remoteServerMode;
}

export function setRemoteServerMode(remote: boolean): void {
  remoteServerMode = Boolean(remote);
}

export function getSessionAuthToken(): string {
  if (inMemoryToken) return inMemoryToken;
  try {
    if (typeof window === "undefined" || !window.sessionStorage) return "";
    const key = scopedStorageKey(SESSION_TOKEN_BASE_KEY);
    return (window.sessionStorage.getItem(key) ?? "").trim();
  } catch {
    return "";
  }
}

export function setSessionAuthToken(token: string | null): void {
  const trimmed = (token ?? "").trim();
  inMemoryToken = trimmed;
  try {
    if (typeof window !== "undefined" && window.sessionStorage) {
      const key = scopedStorageKey(SESSION_TOKEN_BASE_KEY);
      if (trimmed) window.sessionStorage.setItem(key, trimmed);
      else window.sessionStorage.removeItem(key);
    }
  } catch {
    // Ignore restricted sessionStorage contexts.
  }
}

export function isAuthRequired(): boolean {
  return authRequiredDetail !== null;
}

export function getAuthRequiredDetail(): AuthRequiredDetail | null {
  return authRequiredDetail;
}

export function subscribeAuthRequired(listener: () => void): () => void {
  authListeners.add(listener);
  return () => {
    authListeners.delete(listener);
  };
}

export function notifyAuthRequired(
  detail?: Partial<Omit<AuthRequiredDetail, "at">>,
): void {
  const next: AuthRequiredDetail = {
    status: detail?.status ?? 401,
    url: detail?.url,
    detail: detail?.detail,
    at: Date.now(),
  };
  const changed =
    authRequiredDetail === null ||
    authRequiredDetail.status !== next.status ||
    authRequiredDetail.detail !== next.detail ||
    authRequiredDetail.url !== next.url;
  authRequiredDetail = next;
  if (changed) notifyAuthListeners();
  if (typeof window !== "undefined" && typeof CustomEvent !== "undefined") {
    try {
      window.dispatchEvent(new CustomEvent(AUTH_REQUIRED_EVENT, { detail: next }));
    } catch {
      // Ignore synthetic environments without dispatchEvent support.
    }
  }
}

export function clearAuthRequired(): void {
  if (authRequiredDetail === null) return;
  authRequiredDetail = null;
  notifyAuthListeners();
}

export function useAuthRequired() {
  const detail = React.useSyncExternalStore(
    subscribeAuthRequired,
    getAuthRequiredDetail,
    getAuthRequiredDetail,
  );
  return {
    authRequired: detail !== null,
    detail,
    clear: clearAuthRequired,
  };
}

export type AuthProbeResult = "ok" | "unauthorized" | "unavailable";

const AUTH_PROBE_THROTTLE_MS = 2_000;
let probeInFlight: Promise<AuthProbeResult> | null = null;
let lastProbeAt = 0;
let lastProbeResult: AuthProbeResult = "unavailable";

export function buildAuthHeaders(tokenOverride?: string): Headers {
  const headers = new Headers({ "X-VRN-Desk": "1" });
  const token =
    tokenOverride !== undefined ? tokenOverride.trim() : getSessionAuthToken();
  if (token) headers.set("Authorization", `Bearer ${token}`);
  return headers;
}

export async function probeAuthSession(
  opts: { force?: boolean; baseURL?: string } = {},
): Promise<AuthProbeResult> {
  if (isAuthRequired() && !opts.force) return "unauthorized";
  const now = Date.now();
  if (!opts.force && probeInFlight) return probeInFlight;
  if (!opts.force && now - lastProbeAt < AUTH_PROBE_THROTTLE_MS) {
    return lastProbeResult;
  }

  const run = (async (): Promise<AuthProbeResult> => {
    try {
      const headers = buildAuthHeaders();
      const url = resolveDeskUrl("/api/auth/me", opts.baseURL);
      const res = await fetch(url, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers,
      });
      if (res.status === 401) {
        let detail: string | undefined;
        try {
          const payload = (await res.json()) as { detail?: string; error?: string };
          detail = payload.detail || payload.error;
        } catch {
          // Ignore non-JSON body.
        }
        notifyAuthRequired({ status: 401, url, detail });
        lastProbeResult = "unauthorized";
        return "unauthorized";
      }
      if (res.ok) {
        clearAuthRequired();
        lastProbeResult = "ok";
        return "ok";
      }
      lastProbeResult = "unavailable";
      return "unavailable";
    } catch {
      lastProbeResult = "unavailable";
      return "unavailable";
    } finally {
      lastProbeAt = Date.now();
      probeInFlight = null;
    }
  })();

  probeInFlight = run;
  return run;
}

export type TokenSessionExchangeResult =
  | { ok: true; mode: "cookie" | "bearer" }
  | { ok: false; status: number; detail: string };

async function readAuthErrorDetail(res: Response, fallback: string): Promise<string> {
  try {
    const payload = (await res.json()) as {
      detail?: string;
      error?: string;
      title?: string;
    };
    const msg = payload.detail || payload.error || payload.title;
    if (msg && msg.trim()) return msg.trim();
  } catch {
    const text = await res.text().catch(() => "");
    if (text.trim()) return text.trim();
  }
  return fallback;
}

export async function exchangeTokenForSession(
  rawToken: string,
  baseURL?: string,
): Promise<TokenSessionExchangeResult> {
  const token = rawToken.trim();
  if (!token) {
    return { ok: false, status: 400, detail: t("auth.errorTokenEmpty") };
  }
  const headers = buildAuthHeaders(token);

  try {
    const sessionUrl = resolveDeskUrl("/api/auth/session", baseURL);
    const res = await fetch(sessionUrl, {
      method: "POST",
      credentials: "same-origin",
      cache: "no-store",
      headers,
    });

    if (res.ok) {
      setSessionAuthToken(null);
      clearAuthRequired();
      return { ok: true, mode: "cookie" };
    }

    if (res.status === 404 || res.status === 405) {
      const meUrl = resolveDeskUrl("/api/auth/me", baseURL);
      const meRes = await fetch(meUrl, {
        method: "GET",
        credentials: "same-origin",
        cache: "no-store",
        headers,
      });
      if (meRes.ok || meRes.status === 404) {
        setSessionAuthToken(token);
        clearAuthRequired();
        return { ok: true, mode: "bearer" };
      }
      const detail = await readAuthErrorDetail(
        meRes,
        t("auth.errorTokenRejected"),
      );
      return { ok: false, status: meRes.status, detail };
    }

    const detail = await readAuthErrorDetail(
      res,
      t("auth.errorTokenLoginFailed"),
    );
    return { ok: false, status: res.status, detail };
  } catch {
    return {
      ok: false,
      status: 0,
      detail: t("auth.errorServerUnreachable"),
    };
  }
}

export async function logoutSession(baseURL?: string): Promise<void> {
  const headers = buildAuthHeaders();
  setSessionAuthToken(null);
  try {
    await fetch(resolveDeskUrl("/api/auth/logout", baseURL), {
      method: "POST",
      credentials: "same-origin",
      headers,
    });
  } catch {
    // Ignore network or 404 failures on logout.
  }
  if (remoteServerMode) {
    notifyAuthRequired({ status: 401, url: resolveDeskUrl("/api/auth/logout", baseURL) });
  }
}

export function resetAuthSessionStateForTests(): void {
  customBaseUrl = null;
  remoteServerMode = false;
  authRequiredDetail = null;
  inMemoryToken = "";
  probeInFlight = null;
  lastProbeAt = 0;
  lastProbeResult = "unavailable";
  notifyAuthListeners();
}
