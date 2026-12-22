import { afterEach, describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import {
  AUTH_REQUIRED_EVENT,
  buildAuthHeaders,
  clearAuthRequired,
  detectProjectBasePath,
  exchangeTokenForSession,
  getSessionAuthToken,
  isAuthRequired,
  isRemoteServerMode,
  notifyAuthRequired,
  probeAuthSession,
  resetAuthSessionStateForTests,
  resolveDeskUrl,
  setDeskBaseUrl,
  setRemoteServerMode,
  setSessionAuthToken,
} from "@/api/desk/auth-session";
import { verifyBackupArchive } from "@/api/desk/backup";
import {
  fetchCurrentUser,
  fetchServerCapabilities,
  getServerCapabilitiesSnapshot,
  LOCAL_DEFAULT_CAPABILITIES,
  normalizeCapabilities,
  normalizeCurrentUser,
  resetCapabilitiesAndUserForTests,
  resolveCurrentActorSender,
  setCurrentUserSnapshot,
} from "@/api/desk/capabilities";
import { mapDiffComments, mapTaskHistoryEntry } from "@/api/desk/snapshot-work";
import { getLiveFallbackPollMs } from "@/api/desk/sse";
import { computeReconnectDelayMs } from "@/api/desk/sse-resilience";
import { DeskApiError, deskFetch } from "@/api/mutator";
import { shouldRetryDeskQuery } from "@/api/use-desk-data";
import { shouldRegisterServiceWorker } from "@/lib/pwa";
import {
  readScopedStorageItem,
  scopedStorageKey,
  setActiveStorageProjectKey,
  writeScopedStorageItem,
} from "@/lib/scoped-storage";
import { overrideGlobals } from "./with-window";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
  resetAuthSessionStateForTests();
  resetCapabilitiesAndUserForTests();
  setActiveStorageProjectKey("");
});

describe("mutator baseURL, 401 auth interceptor, backup transport, and transient retries", () => {
  it("resolves /p/:slug project prefix and explicit baseURL without double prefixing", () => {
    expect(detectProjectBasePath("/p/acme-core/tasks")).toBe("/p/acme-core");
    expect(detectProjectBasePath("/")).toBe("");

    setDeskBaseUrl("/p/acme-core/");
    expect(resolveDeskUrl("/api/state")).toBe("/p/acme-core/api/state");
    expect(resolveDeskUrl("/p/acme-core/api/state")).toBe("/p/acme-core/api/state");
    expect(resolveDeskUrl("/api/state", "https://vernier.example.com/")).toBe(
      "https://vernier.example.com/api/state",
    );
    expect(resolveDeskUrl("https://other.example.com/api/health")).toBe(
      "https://other.example.com/api/health",
    );
  });

  it("handles 401 Unauthorized without calling fetch('/'), dispatches vernier:auth-required, and skips 403 refresh in remote mode", async () => {
    const dispatched: Array<{ status?: number; url?: string; detail?: string }> = [];
    const restoreWin = overrideGlobals({
      window: {
        location: { origin: "https://vernier.example.com", pathname: "/p/alpha/" },
        dispatchEvent: (ev: Event) => {
          dispatched.push((ev as CustomEvent).detail);
          return true;
        },
      },
    });
    const calls: string[] = [];
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      calls.push(url);
      if (url.includes("/api/state")) {
        return new Response(JSON.stringify({ detail: "session expired" }), {
          status: 401,
          headers: { "Content-Type": "application/json" },
        });
      }
      return new Response(JSON.stringify({ detail: "admin required" }), {
        status: 403,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    try {
      let caught: unknown;
      try {
        await deskFetch("/api/state");
      } catch (err) {
        caught = err;
      }
      expect(caught).toBeInstanceOf(DeskApiError);
      expect((caught as DeskApiError).status).toBe(401);
      expect(calls).toEqual(["/p/alpha/api/state"]);
      expect(isAuthRequired()).toBe(true);
      expect(dispatched).toHaveLength(1);
      expect(dispatched[0]?.status).toBe(401);
      expect(dispatched[0]?.detail).toBe("session expired");

      // Remote 403 must not retry via GET "/"
      clearAuthRequired();
      setRemoteServerMode(true);
      calls.length = 0;
      let err403: unknown;
      try {
        await deskFetch("/api/admin/action");
      } catch (err) {
        err403 = err;
      }
      expect(err403).toBeInstanceOf(DeskApiError);
      expect((err403 as DeskApiError).message).toBe("admin required");
      expect(calls).toEqual(["/p/alpha/api/admin/action"]);
      expect(AUTH_REQUIRED_EVENT).toBe("vernier:auth-required");
    } finally {
      restoreWin();
    }
  });

  it("routes backup requests through deskFetchResponse with baseURL, Bearer token, and 401 handling", async () => {
    setDeskBaseUrl("/p/team-a");
    setSessionAuthToken("vrn_pat_secret123");
    const seen: Array<{ url: string; auth: string | null; desk: string | null; ct: string | null }> = [];
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      seen.push({
        url: String(input),
        auth: headers.get("Authorization"),
        desk: headers.get("X-VRN-Desk"),
        ct: headers.get("Content-Type"),
      });
      return new Response(JSON.stringify({ detail: "unauthorized" }), {
        status: 401,
        headers: { "Content-Type": "application/json" },
      });
    }) as typeof fetch;

    const file = new File(["bytes"], "snap.vrnbak");
    let backupErr: unknown;
    try {
      await verifyBackupArchive(file, "verify failed");
    } catch (err) {
      backupErr = err;
    }
    expect(backupErr).toBeInstanceOf(DeskApiError);
    expect((backupErr as DeskApiError).message).toBe("unauthorized");
    expect(seen).toEqual([
      {
        url: "/p/team-a/api/backup/verify",
        auth: "Bearer vrn_pat_secret123",
        desk: "1",
        ct: null,
      },
    ]);
    expect(isAuthRequired()).toBe(true);
  });

  it("retries transient network and 502/503/504 errors up to 2 times while skipping 4xx client errors", () => {
    for (const status of [400, 401, 403, 404, 409]) {
      expect(shouldRetryDeskQuery(0, new DeskApiError(status, "client"))).toBe(false);
    }
    for (const status of [502, 503, 504]) {
      expect(shouldRetryDeskQuery(0, new DeskApiError(status, "gateway"))).toBe(true);
      expect(shouldRetryDeskQuery(1, new DeskApiError(status, "gateway"))).toBe(true);
      expect(shouldRetryDeskQuery(2, new DeskApiError(status, "gateway"))).toBe(false);
    }
    expect(shouldRetryDeskQuery(0, new TypeError("Failed to fetch"))).toBe(true);
    expect(shouldRetryDeskQuery(2, new TypeError("Failed to fetch"))).toBe(false);
  });
});

describe("capabilities, current user profile, and actor attribution", () => {
  it("falls back gracefully to local defaults on 404 from /api/capabilities and /api/auth/me", async () => {
    globalThis.fetch = (async () => new Response("Not found", { status: 404 })) as typeof fetch;

    const caps = await fetchServerCapabilities();
    expect(caps).toEqual(LOCAL_DEFAULT_CAPABILITIES);
    const user = await fetchCurrentUser();
    expect(user).toBeNull();
    expect(resolveCurrentActorSender()).toBe("Вы");
  });

  it("preserves remote capabilities snapshot on 502/503/network errors and falls back to local defaults only on 404", async () => {
    globalThis.fetch = (async () =>
      Response.json({
        mode: "remote",
        local_workspace_tools: false,
        can_admin: false,
        auth_required: true,
        auth_providers: ["github"],
        token_login_enabled: true,
      })) as typeof fetch;

    const remoteCaps = await fetchServerCapabilities();
    expect(remoteCaps.mode).toBe("remote");
    expect(isRemoteServerMode()).toBe(true);

    // 502 Bad Gateway must NOT downgrade an active remote client to local defaults
    globalThis.fetch = (async () => new Response("Bad Gateway", { status: 502 })) as typeof fetch;
    const after502 = await fetchServerCapabilities();
    expect(after502).toEqual(remoteCaps);
    expect(getServerCapabilitiesSnapshot()).toEqual(remoteCaps);
    expect(isRemoteServerMode()).toBe(true);

    // 503 Service Unavailable must preserve remote capabilities
    globalThis.fetch = (async () =>
      new Response("Service Unavailable", { status: 503 })) as typeof fetch;
    const after503 = await fetchServerCapabilities();
    expect(after503).toEqual(remoteCaps);
    expect(getServerCapabilitiesSnapshot()).toEqual(remoteCaps);
    expect(isRemoteServerMode()).toBe(true);

    // Network outage must preserve remote capabilities
    globalThis.fetch = (async () => {
      throw new TypeError("Failed to fetch");
    }) as typeof fetch;
    const afterNetwork = await fetchServerCapabilities();
    expect(afterNetwork).toEqual(remoteCaps);
    expect(getServerCapabilitiesSnapshot()).toEqual(remoteCaps);
    expect(isRemoteServerMode()).toBe(true);

    // Only explicit 404 falls back to LOCAL_DEFAULT_CAPABILITIES
    globalThis.fetch = (async () => new Response("Not Found", { status: 404 })) as typeof fetch;
    const after404 = await fetchServerCapabilities();
    expect(after404).toEqual(LOCAL_DEFAULT_CAPABILITIES);
    expect(getServerCapabilitiesSnapshot()).toEqual(LOCAL_DEFAULT_CAPABILITIES);
    expect(isRemoteServerMode()).toBe(false);

    setSessionAuthToken("vrn_pat_hdr");
    const hdrs = buildAuthHeaders();
    expect(hdrs.get("X-VRN-Desk")).toBe("1");
    expect(hdrs.get("Authorization")).toBe("Bearer vrn_pat_hdr");
    const overrideHdrs = buildAuthHeaders("vrn_pat_override");
    expect(overrideHdrs.get("Authorization")).toBe("Bearer vrn_pat_override");
  });

  it("normalizes remote capabilities, current user, and replaces hardcoded Вы with actor_name/actor_id", async () => {
    globalThis.fetch = (async (input: RequestInfo | URL) => {
      const url = String(input);
      if (url === "/api/capabilities") {
        return Response.json({
          mode: "remote",
          local_workspace_tools: false,
          can_admin: false,
          auth_required: true,
          auth_providers: [
            { id: "github", name: "GitHub" },
            { id: "gitlab", name: "GitLab" },
            { id: "gitea", name: "Gitea" },
          ],
          token_login_enabled: true,
        });
      }
      return Response.json({
        authenticated: true,
        actor_id: "usr:0195",
        display_name: "Елена Смирнова",
        login: "esmirnova",
        role: "maintainer",
      });
    }) as typeof fetch;

    const caps = await fetchServerCapabilities();
    expect(caps.mode).toBe("remote");
    expect(caps.local_workspace_tools).toBe(false);
    expect(caps.can_admin).toBe(false);
    expect(caps.can_backup).toBe(false);
    expect(caps.auth_providers.map((p) => p.id)).toEqual(["github", "gitlab", "gitea"]);

    const user = await fetchCurrentUser();
    expect(user?.display_name).toBe("Елена Смирнова");
    expect(resolveCurrentActorSender()).toBe("Елена Смирнова");

    setCurrentUserSnapshot(null);
    expect(resolveCurrentActorSender()).toBe("Вы");

    const comments = mapDiffComments([
      { id: 1, file_path: "a.ts", line_number: 5, body: "fix", actor_name: "Иван Петров" },
      { id: 2, file_path: "b.ts", line_number: 6, body: "ok", actor_id: "local" },
    ]);
    expect(comments?.map((c) => c.author)).toEqual(["Иван Петров", "Вы"]);

    const hist = mapTaskHistoryEntry({
      id: 9,
      plan: 1,
      key: "R1",
      body: "",
      ref: "abc1234",
      at: "2026-12-22T10:00:00Z",
      decision: "approve",
      reason: "ok",
      actor_id: "usr:42",
      actor_name: "Елена Смирнова",
    });
    expect(hist.actorId).toBe("usr:42");
    expect(hist.actorName).toBe("Елена Смирнова");
  });

  it("parses auth_providers as string[] and AuthProviderInfo[], plus token_login_enabled, can_manage_rag, project_prefix, and git_email", () => {
    const fromStrings = normalizeCapabilities({
      mode: "remote",
      auth_required: true,
      auth_providers: ["github", "gitlab", "gitea", "github"],
      can_admin: false,
      can_manage_rag: true,
      token_login_enabled: false,
      project_prefix: "/p/alpha",
    });
    expect(fromStrings.auth_providers).toEqual([
      { id: "github", name: "GitHub", login_url: "/api/auth/login/github" },
      { id: "gitlab", name: "GitLab", login_url: "/api/auth/login/gitlab" },
      { id: "gitea", name: "Gitea", login_url: "/api/auth/login/gitea" },
    ]);
    expect(fromStrings.can_manage_rag).toBe(true);
    expect(fromStrings.token_login_enabled).toBe(false);
    expect(fromStrings.project_prefix).toBe("/p/alpha");

    const fromObjects = normalizeCapabilities({
      mode: "remote",
      auth_providers: [
        { id: "github", name: "GitHub Enterprise", login_url: "/p/core/api/auth/login/github" },
        { id: "gitea" },
      ],
    });
    expect(fromObjects.auth_providers).toEqual([
      { id: "github", name: "GitHub Enterprise", login_url: "/p/core/api/auth/login/github" },
      { id: "gitea", name: "Gitea" },
    ]);
    expect(fromObjects.token_login_enabled).toBe(true);
    expect(fromObjects.can_manage_rag).toBe(false);

    const localFallback = normalizeCapabilities({ mode: "local" });
    expect(localFallback.token_login_enabled).toBe(false);
    expect(localFallback.can_manage_rag).toBe(true);
    expect(localFallback.project_prefix).toBeUndefined();

    const userFromGo = normalizeCurrentUser({
      authenticated: true,
      actor_id: "usr:0195",
      display_name: "Елена Смирнова",
      git_name: "Elena Smirnova",
      git_email: "elena@example.com",
      login: "esmirnova",
      provider: "github",
      role: "admin",
      mode: "remote",
    });
    expect(userFromGo).toEqual({
      authenticated: true,
      actor_id: "usr:0195",
      display_name: "Елена Смирнова",
      email: "elena@example.com",
      git_name: "Elena Smirnova",
      git_email: "elena@example.com",
      avatar_url: undefined,
      login: "esmirnova",
      provider: "github",
      role: "admin",
      mode: "remote",
    });
  });

  it("exchanges PAT via POST /api/auth/session for HttpOnly cookie and gracefully falls back on 404 to Bearer + /api/auth/me", async () => {
    const calls: Array<{ url: string; method?: string; auth: string | null; desk: string | null; creds?: RequestCredentials }> = [];
    notifyAuthRequired({ status: 401 });
    setSessionAuthToken("stale_token");

    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const headers = new Headers(init?.headers);
      calls.push({
        url: String(input),
        method: init?.method,
        auth: headers.get("Authorization"),
        desk: headers.get("X-VRN-Desk"),
        creds: init?.credentials,
      });
      return Response.json({ ok: true }, { status: 200 });
    }) as typeof fetch;

    const cookieResult = await exchangeTokenForSession("vrn_pat_demo1");
    expect(cookieResult).toEqual({ ok: true, mode: "cookie" });
    expect(calls).toEqual([
      {
        url: "/api/auth/session",
        method: "POST",
        auth: "Bearer vrn_pat_demo1",
        desk: "1",
        creds: "same-origin",
      },
    ]);
    expect(getSessionAuthToken()).toBe("");
    expect(isAuthRequired()).toBe(false);

    // Legacy server returning 404 on POST /api/auth/session -> fallback to GET /api/auth/me + sessionStorage Bearer
    calls.length = 0;
    notifyAuthRequired({ status: 401 });
    globalThis.fetch = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const headers = new Headers(init?.headers);
      calls.push({
        url,
        method: init?.method,
        auth: headers.get("Authorization"),
        desk: headers.get("X-VRN-Desk"),
        creds: init?.credentials,
      });
      if (url === "/api/auth/session") {
        return new Response("Not Found", { status: 404 });
      }
      return Response.json({ authenticated: true, actor_id: "usr:1" }, { status: 200 });
    }) as typeof fetch;

    const bearerResult = await exchangeTokenForSession("vrn_pat_legacy");
    expect(bearerResult).toEqual({ ok: true, mode: "bearer" });
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      "POST /api/auth/session",
      "GET /api/auth/me",
    ]);
    expect(getSessionAuthToken()).toBe("vrn_pat_legacy");
    expect(isAuthRequired()).toBe(false);

    // Invalid token -> rejected without saving
    setSessionAuthToken(null);
    globalThis.fetch = (async () =>
      Response.json({ detail: "Неверный токен" }, { status: 401 })) as typeof fetch;
    const failed = await exchangeTokenForSession("vrn_pat_bad");
    expect(failed).toEqual({ ok: false, status: 401, detail: "Неверный токен" });
    expect(getSessionAuthToken()).toBe("");
  });
});

describe("resilient SSE backoff, auth probe, fallback polling, storage scoping, and PWA", () => {
  it("computes exponential backoff with jitter capped at 30s and gates fallback polling on online/visible/auth", async () => {
    // At random=0.5, jitter factor is 1.0 -> exact sequence 1500, 3000, 6000, 12000, 24000, 30000
    expect(computeReconnectDelayMs(0, 0.5)).toBe(1500);
    expect(computeReconnectDelayMs(1, 0.5)).toBe(3000);
    expect(computeReconnectDelayMs(2, 0.5)).toBe(6000);
    expect(computeReconnectDelayMs(3, 0.5)).toBe(12000);
    expect(computeReconnectDelayMs(4, 0.5)).toBe(24000);
    expect(computeReconnectDelayMs(5, 0.5)).toBe(30000);
    expect(computeReconnectDelayMs(9, 1)).toBe(30000);
    expect(computeReconnectDelayMs(1, 0)).toBe(2400);
    expect(computeReconnectDelayMs(1, 1)).toBe(3600);

    expect(getLiveFallbackPollMs("live", false, { online: false, visible: true, authRequired: false })).toBe(false);
    expect(getLiveFallbackPollMs("live", false, { online: true, visible: false, authRequired: false })).toBe(false);
    expect(getLiveFallbackPollMs("live", false, { online: true, visible: true, authRequired: true })).toBe(false);
    expect(getLiveFallbackPollMs("live", false, { online: true, visible: true, authRequired: false })).toBe(5000);

    globalThis.fetch = (async () => new Response("Not found", { status: 404 })) as typeof fetch;
    expect(await probeAuthSession({ force: true })).toBe("unavailable");
    expect(isAuthRequired()).toBe(false);

    globalThis.fetch = (async () =>
      new Response(JSON.stringify({ detail: "token expired" }), { status: 401 })) as typeof fetch;
    expect(await probeAuthSession({ force: true })).toBe("unauthorized");
    expect(isAuthRequired()).toBe(true);

    notifyAuthRequired({ status: 401 });
    expect(getLiveFallbackPollMs("live", false, { online: true, visible: true })).toBe(false);
  });

  it("scopes localStorage keys by origin + projectKey with legacy fallback on read", () => {
    const store = new Map<string, string>();
    const storage: Storage = {
      length: 0,
      clear: () => store.clear(),
      key: () => null,
      getItem: (k) => store.get(k) ?? null,
      setItem: (k, v) => {
        store.set(k, v);
      },
      removeItem: (k) => {
        store.delete(k);
      },
    };

    const keyA = scopedStorageKey("vrn-hidden-claims-v1", "proj-a", "https://a.example");
    const keyB = scopedStorageKey("vrn-hidden-claims-v1", "proj-b", "https://a.example");
    const keyOrigin2 = scopedStorageKey("vrn-hidden-claims-v1", "proj-a", "https://b.example");
    expect(keyA).not.toBe(keyB);
    expect(keyA).not.toBe(keyOrigin2);

    // Legacy migration fallback
    store.set("vrn.coordinator.chief_profile", "claude");
    expect(readScopedStorageItem("vrn.coordinator.chief_profile", "proj-a", storage)).toBe("claude");

    // Project-scoped write overrides legacy only for that project
    writeScopedStorageItem("vrn.coordinator.chief_profile", "codex", "proj-a", storage);
    expect(readScopedStorageItem("vrn.coordinator.chief_profile", "proj-a", storage)).toBe("codex");
    expect(readScopedStorageItem("vrn.coordinator.chief_profile", "proj-b", storage)).toBe("claude");
  });

  it("ships valid PWA manifest, safe SW bypass rules, index.html link, and WKWebView guard", () => {
    const manifestRaw = readFileSync(new URL("../public/manifest.webmanifest", import.meta.url), "utf8");
    const manifest = JSON.parse(manifestRaw) as {
      name: string;
      short_name: string;
      display: string;
      theme_color: string;
      background_color: string;
      icons: Array<{ src: string }>;
    };
    expect(manifest.name).toBe("Vernier");
    expect(manifest.short_name).toBe("Vernier");
    expect(manifest.display).toBe("standalone");
    expect(manifest.theme_color).toBeTruthy();
    expect(manifest.background_color).toBeTruthy();
    expect(manifest.icons.some((i) => i.src === "/mark.svg")).toBe(true);

    const indexHtml = readFileSync(new URL("../index.html", import.meta.url), "utf8");
    expect(indexHtml).toContain('rel="manifest" href="/manifest.webmanifest"');

    const swSrc = readFileSync(new URL("../public/sw.js", import.meta.url), "utf8");
    expect(swSrc).toContain('"/api/"');
    expect(swSrc).toContain('"/mcp"');
    expect(swSrc).toContain('"/files/"');

    const fakeNav = { serviceWorker: { register: async () => ({}) } };
    expect(shouldRegisterServiceWorker({ location: { protocol: "https:", hostname: "vernier.corp" } }, fakeNav)).toBe(true);
    expect(shouldRegisterServiceWorker({ location: { protocol: "http:", hostname: "localhost" } }, fakeNav)).toBe(true);
    expect(shouldRegisterServiceWorker({ location: { protocol: "http:", hostname: "vernier.corp" } }, fakeNav)).toBe(false);
    expect(
      shouldRegisterServiceWorker(
        { location: { protocol: "https:", hostname: "vernier.corp" }, webkit: { messageHandlers: { vernierWindow: {} } } },
        fakeNav,
      ),
    ).toBe(false);
  });
});
