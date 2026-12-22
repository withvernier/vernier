import { afterEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { isAuthRequired, resetAuthSessionStateForTests } from "@/api/desk/auth-session";
import {
  normalizeCapabilities,
  resetCapabilitiesAndUserForTests,
  setServerCapabilitiesSnapshot,
} from "@/api/desk/capabilities";
import { AuthLoginScreen } from "@/app/auth-login-screen";
import { UserAccountBadgeMenuBody } from "@/app/user-account-badge";
import { Menu } from "@/components/ui/menu";
import { SettingsAuthTokensSection } from "@/features/coordinator/settings-auth-tokens-section";
import { overrideGlobals } from "./with-window";

const ORIGINAL_FETCH = globalThis.fetch;

afterEach(() => {
  globalThis.fetch = ORIGINAL_FETCH;
  resetAuthSessionStateForTests();
  resetCapabilitiesAndUserForTests();
});

interface Harness {
  dom: JSDOM;
  container: HTMLDivElement;
  unmount: () => Promise<void>;
}

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 8; i += 1) {
    await Promise.resolve();
  }
}

async function mountComponent(
  element: React.ReactElement,
  fetchImpl: typeof fetch,
  clipboardTexts?: string[],
): Promise<Harness> {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "https://vernier.corp.example/",
  });
  if (clipboardTexts) {
    Object.defineProperty(dom.window.navigator, "clipboard", {
      value: {
        writeText: async (text: string) => {
          clipboardTexts.push(text);
        },
      },
      configurable: true,
    });
  }
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    HTMLInputElement: dom.window.HTMLInputElement,
    HTMLSelectElement: dom.window.HTMLSelectElement,
    HTMLFormElement: dom.window.HTMLFormElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    fetch: fetchImpl,
  });

  const container = dom.window.document.getElementById("root") as HTMLDivElement;
  const root: Root = createRoot(container);

  await React.act(async () => {
    root.render(element);
    await flushMicrotasks();
  });

  return {
    dom,
    container,
    unmount: async () => {
      await React.act(async () => {
        root.unmount();
      });
      restore();
      dom.window.close();
    },
  };
}

function setControlValue(
  dom: JSDOM,
  el: HTMLInputElement | HTMLSelectElement,
  value: string,
): void {
  const isSelect = el instanceof dom.window.HTMLSelectElement;
  const proto = isSelect
    ? dom.window.HTMLSelectElement.prototype
    : dom.window.HTMLInputElement.prototype;
  const setter = Object.getOwnPropertyDescriptor(proto, "value")?.set;
  setter?.call(el, value);
  if (isSelect) {
    el.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
    return;
  }
  const propsKey = Object.keys(el).find((k) => k.startsWith("__reactProps$"));
  const reactProps = propsKey
    ? (el as unknown as Record<string, { onChange?: (ev: unknown) => void }>)[propsKey]
    : undefined;
  if (typeof reactProps?.onChange === "function") {
    reactProps.onChange({
      target: el,
      currentTarget: el,
      preventDefault: () => {},
      stopPropagation: () => {},
    });
    return;
  }
  el.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
}

describe("SettingsAuthTokensSection and PAT cookie login", () => {
  it("hides settings auth section in local mode and hides admin members block when can_admin=false", async () => {
    const requestedUrls: string[] = [];
    const fetchMock = (async (input: RequestInfo | URL) => {
      const url = String(input);
      requestedUrls.push(url);
      if (url === "/api/auth/tokens") return Response.json({ tokens: [] });
      if (url === "/api/auth/git-secrets") return Response.json({ secrets: [] });
      return new Response("Forbidden", { status: 403 });
    }) as typeof fetch;

    setServerCapabilitiesSnapshot(normalizeCapabilities({ mode: "local" }));
    const localHarness = await mountComponent(<SettingsAuthTokensSection enabled />, fetchMock);
    try {
      expect(
        localHarness.container.querySelector('[data-settings-auth-tokens-section="true"]'),
      ).toBeNull();
      expect(requestedUrls).toEqual([]);
    } finally {
      await localHarness.unmount();
    }

    setServerCapabilitiesSnapshot(
      normalizeCapabilities({ mode: "remote", can_admin: false }),
    );
    const memberHarness = await mountComponent(<SettingsAuthTokensSection enabled />, fetchMock);
    try {
      expect(
        memberHarness.container.querySelector('[data-settings-tokens-block="true"]'),
      ).not.toBeNull();
      expect(
        memberHarness.container.querySelector('[data-settings-git-secrets-block="true"]'),
      ).not.toBeNull();
      expect(
        memberHarness.container.querySelector('[data-settings-members-block="true"]'),
      ).toBeNull();
      expect(requestedUrls).toEqual(["/api/auth/tokens", "/api/auth/git-secrets"]);
    } finally {
      await memberHarness.unmount();
    }
  });

  it("creates, copies, and revokes access tokens with ready vrn login CLI hint", async () => {
    const calls: Array<{ method: string; url: string; body?: string }> = [];
    const copied: string[] = [];
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push({ method, url, body: typeof init?.body === "string" ? init.body : undefined });
      if (method === "GET" && url === "/api/auth/tokens") {
        return Response.json({
          tokens: [
            {
              id: 10,
              prefix: "vrn_pat_",
              actor_id: "usr:1",
              role: "maintainer",
              project_ids: [],
              scopes: [],
              label: "old-laptop",
              created_at: "2026-12-20T10:00:00Z",
              expires_at: "2027-01-20T10:00:00Z",
            },
            {
              id: 11,
              prefix: "vrn_pat_",
              actor_id: "usr:1",
              role: "member",
              project_ids: [],
              scopes: [],
              label: "revoked-key",
              created_at: "2026-12-19T10:00:00Z",
              revoked_at: "2026-12-21T10:00:00Z",
            },
          ],
        });
      }
      if (method === "POST" && url === "/api/auth/tokens") {
        return Response.json(
          {
            token: ["vrn_agt", "sample", "42"].join("_"),
            record: {
              id: 42,
              prefix: "vrn_agt_",
              actor_id: "usr:1",
              role: "agent",
              project_ids: [],
              scopes: [],
              label: "ci-worker",
              created_at: "2026-12-22T12:00:00Z",
            },
          },
          { status: 201 },
        );
      }
      if (method === "DELETE" && url === "/api/auth/tokens/10") {
        return Response.json({ revoked: true, id: 10 });
      }
      if (url === "/api/auth/git-secrets") return Response.json({ secrets: [] });
      return Response.json({});
    }) as typeof fetch;

    const harness = await mountComponent(
      <SettingsAuthTokensSection
        enabled
        isRemote
        canAdmin={false}
        serverOrigin="https://vernier.corp.example"
      />,
      fetchMock,
      copied,
    );

    try {
      expect(harness.container.querySelector('[data-token-row="10"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-token-row="11"]')).toBeNull();

      const labelInput = harness.container.querySelector<HTMLInputElement>(
        '[data-token-label-input="true"]',
      );
      const roleSelect = harness.container.querySelector<HTMLSelectElement>(
        '[data-token-role-select="true"]',
      );
      const submitBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-token-create-submit="true"]',
      );
      expect(labelInput).not.toBeNull();
      expect(roleSelect).not.toBeNull();
      expect(submitBtn).not.toBeNull();

      await React.act(async () => {
        setControlValue(harness.dom, labelInput as HTMLInputElement, "ci-worker");
        setControlValue(harness.dom, roleSelect as HTMLSelectElement, "agent");
      });
      expect(submitBtn?.disabled).toBe(false);
      await React.act(async () => {
        submitBtn?.click();
        await flushMicrotasks();
      });

      const postCall = calls.find((c) => c.method === "POST" && c.url === "/api/auth/tokens");
      expect(postCall).toBeDefined();
      expect(JSON.parse(postCall?.body ?? "{}")).toEqual({
        label: "ci-worker",
        kind: "agent",
        role: "agent",
        expires_in_days: 30,
      });

      expect(
        harness.container.querySelector('[data-auth-created-token-value="true"]')?.textContent,
      ).toBe("vrn_agt_sample_42");
      expect(
        harness.container.querySelector('[data-auth-cli-command="true"]')?.textContent,
      ).toBe("vrn login --server https://vernier.corp.example --token vrn_agt_sample_42");

      const copyBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-auth-copy-token="true"]',
      );
      await React.act(async () => {
        copyBtn?.click();
        await flushMicrotasks();
      });
      expect(copied).toContain("vrn_agt_sample_42");

      const revokeBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-token-revoke="10"]',
      );
      await React.act(async () => {
        revokeBtn?.click();
        await flushMicrotasks();
      });
      expect(calls.some((c) => c.method === "DELETE" && c.url === "/api/auth/tokens/10")).toBe(true);
      expect(harness.container.querySelector('[data-token-row="10"]')).toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("manages Git secrets (including 503 VRN_MASTER_KEY message) and admin-only project members", async () => {
    const calls: Array<{ method: string; url: string; body?: string }> = [];
    let secrets503 = false;

    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push({ method, url, body: typeof init?.body === "string" ? init.body : undefined });

      if (url === "/api/auth/tokens") return Response.json({ tokens: [] });
      if (method === "GET" && url === "/api/auth/git-secrets") {
        return Response.json({
          secrets: [
            {
              provider: "github",
              host: "github.com",
              scope_kind: "pr_publish",
              updated_at: "2026-12-21T10:00:00Z",
            },
          ],
        });
      }
      if (method === "PUT" && url === "/api/auth/git-secrets") {
        if (secrets503) {
          return Response.json({ detail: "encryption unavailable" }, { status: 503 });
        }
        return Response.json({
          provider: "gitlab",
          host: "gitlab.corp.local",
          scope_kind: "pr_publish",
          updated_at: "2026-12-22T12:00:00Z",
        });
      }
      if (method === "DELETE" && url.startsWith("/api/auth/git-secrets?")) {
        return Response.json({ deleted: true });
      }
      if (method === "GET" && url === "/api/auth/members") {
        return Response.json({
          members: [
            {
              actor_id: "usr:2",
              display_name: "Иван Петров",
              login: "ipetrov",
              role: "member",
            },
          ],
        });
      }
      if (method === "POST" && url === "/api/auth/members") {
        return Response.json({ ok: true });
      }
      if (method === "DELETE" && url === "/api/auth/members/usr%3A2") {
        return Response.json({ deleted: true });
      }
      return Response.json({});
    }) as typeof fetch;

    const harness = await mountComponent(
      <SettingsAuthTokensSection enabled isRemote canAdmin />,
      fetchMock,
    );

    try {
      expect(
        harness.container.querySelector('[data-git-secret-row="github:github.com:pr_publish"]'),
      ).not.toBeNull();

      const providerSelect = harness.container.querySelector<HTMLSelectElement>(
        '[data-git-secret-provider="true"]',
      );
      const hostInput = harness.container.querySelector<HTMLInputElement>(
        '[data-git-secret-host="true"]',
      );
      const tokenInput = harness.container.querySelector<HTMLInputElement>(
        '[data-git-secret-token="true"]',
      );
      const secretSubmitBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-git-secret-submit="true"]',
      );

      await React.act(async () => {
        setControlValue(harness.dom, providerSelect as HTMLSelectElement, "gitlab");
      });
      await React.act(async () => {
        setControlValue(harness.dom, hostInput as HTMLInputElement, "gitlab.corp.local");
        setControlValue(harness.dom, tokenInput as HTMLInputElement, "sample-provider-val");
      });
      await React.act(async () => {
        secretSubmitBtn?.click();
        await flushMicrotasks();
      });

      const putCall = calls.find((c) => c.method === "PUT" && c.url === "/api/auth/git-secrets");
      expect(JSON.parse(putCall?.body ?? "{}")).toEqual({
        provider: "gitlab",
        host: "gitlab.corp.local",
        scope_kind: "pr_publish",
        token: "sample-provider-val",
      });
      expect(
        harness.container.querySelector('[data-git-secret-row="gitlab:gitlab.corp.local:pr_publish"]'),
      ).not.toBeNull();
      // Saved plaintext secret must never appear in the rendered DOM
      expect(harness.container.textContent).not.toContain("sample-provider-val");

      // 503 explains missing VRN_MASTER_KEY
      secrets503 = true;
      await React.act(async () => {
        setControlValue(harness.dom, tokenInput as HTMLInputElement, "another-sample-val");
      });
      await React.act(async () => {
        secretSubmitBtn?.click();
        await flushMicrotasks();
      });
      const err503 = harness.container.querySelector('[data-auth-section-error="git-secrets"]');
      expect(err503?.textContent).toContain("VRN_MASTER_KEY");

      // Delete existing git secret
      const delSecretBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-git-secret-delete="github:github.com:pr_publish"]',
      );
      await React.act(async () => {
        delSecretBtn?.click();
        await flushMicrotasks();
      });
      expect(
        calls.some(
          (c) =>
            c.method === "DELETE" &&
            c.url === "/api/auth/git-secrets?provider=github&host=github.com&scope_kind=pr_publish",
        ),
      ).toBe(true);

      // Admin members block: change role and delete member
      const roleSelect = harness.container.querySelector<HTMLSelectElement>(
        '[data-member-role-select="usr:2"]',
      );
      expect(roleSelect?.value).toBe("member");
      await React.act(async () => {
        setControlValue(harness.dom, roleSelect as HTMLSelectElement, "maintainer");
        await flushMicrotasks();
      });
      const memberPost = calls.find((c) => c.method === "POST" && c.url === "/api/auth/members");
      expect(JSON.parse(memberPost?.body ?? "{}")).toEqual({
        actor_id: "usr:2",
        role: "maintainer",
      });

      const delMemberBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-member-delete="usr:2"]',
      );
      await React.act(async () => {
        delMemberBtn?.click();
        await flushMicrotasks();
      });
      expect(
        calls.some((c) => c.method === "DELETE" && c.url === "/api/auth/members/usr%3A2"),
      ).toBe(true);
      expect(harness.container.querySelector('[data-member-row="usr:2"]')).toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("submits PAT through POST /api/auth/session from AuthLoginScreen and surfaces 401 errors", async () => {
    let authedCount = 0;
    let rejectNext = true;
    const seen: Array<{ url: string; method?: string; auth: string | null }> = [];
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      seen.push({
        url: String(input),
        method: init?.method,
        auth: new Headers(init?.headers).get("Authorization"),
      });
      if (rejectNext) {
        return Response.json({ detail: "Токен отозван" }, { status: 401 });
      }
      return Response.json({ ok: true }, { status: 200 });
    }) as typeof fetch;

    const caps = normalizeCapabilities({
      mode: "remote",
      auth_required: true,
      token_login_enabled: true,
      auth_providers: ["github"],
    });
    const harness = await mountComponent(
      <AuthLoginScreen
        capabilities={caps}
        onAuthenticated={() => {
          authedCount += 1;
        }}
        onOpenDemo={() => {}}
      />,
      fetchMock,
    );

    try {
      const input = harness.container.querySelector<HTMLInputElement>("#vrn-auth-token");
      const submitBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-auth-token-submit="true"]',
      );
      await React.act(async () => {
        setControlValue(harness.dom, input as HTMLInputElement, "vrn_pat_revoked");
      });
      await React.act(async () => {
        submitBtn?.click();
        await flushMicrotasks();
      });
      expect(authedCount).toBe(0);
      expect(
        harness.container.querySelector('[data-auth-token-error="true"]')?.textContent,
      ).toContain("Токен отозван");

      rejectNext = false;
      await React.act(async () => {
        setControlValue(harness.dom, input as HTMLInputElement, "vrn_pat_valid");
      });
      await React.act(async () => {
        submitBtn?.click();
        await flushMicrotasks();
      });
      expect(authedCount).toBe(1);
      expect(seen[seen.length - 1]).toEqual({
        url: "/api/auth/session",
        method: "POST",
        auth: "Bearer vrn_pat_valid",
      });
      expect(isAuthRequired()).toBe(false);
    } finally {
      await harness.unmount();
    }
  });

  it("displays display_name, login, git_email, provider, and role in UserAccountBadge menu", () => {
    const html = renderToStaticMarkup(
      <Menu open>
        <UserAccountBadgeMenuBody
          user={{
            authenticated: true,
            actor_id: "usr:99",
            display_name: "Елена Смирнова",
            login: "esmirnova",
            git_email: "elena@example.com",
            provider: "github",
            role: "maintainer",
          }}
          onLogout={() => {}}
        />
      </Menu>,
    );
    expect(html).toContain("Елена Смирнова");
    expect(html).toContain("@esmirnova");
    expect(html).toContain("elena@example.com");
    expect(html).toContain("GitHub");
    expect(html).toContain('data-user-provider="github"');
    expect(html).toContain('data-user-role="maintainer"');
    expect(html).toContain('data-user-email="true"');
  });

  it("ignores late list responses after SettingsAuthTokensSection unmounts", async () => {
    const resolvers: Array<(res: Response) => void> = [];
    const fetchMock = (async () =>
      await new Promise<Response>((resolve) => {
        resolvers.push(resolve);
      })) as typeof fetch;

    const harness = await mountComponent(
      <SettingsAuthTokensSection enabled isRemote canAdmin />,
      fetchMock,
    );
    expect(resolvers).toHaveLength(3);

    await harness.unmount();

    await React.act(async () => {
      for (const resolve of resolvers) {
        resolve(Response.json({ tokens: [], secrets: [], members: [] }));
      }
      await flushMicrotasks();
    });
  });
});
