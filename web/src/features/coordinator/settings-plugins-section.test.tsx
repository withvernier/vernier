import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { normalizePluginInfo, type PluginInfo } from "@/api/desk/plugins";
import { t } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { SettingsPluginsSection } from "./settings-plugins-section";

interface Harness {
  dom: JSDOM;
  container: HTMLDivElement;
  unmount: () => Promise<void>;
}

async function mountPlugins(element: React.ReactElement, fetchImpl: typeof fetch): Promise<Harness> {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    HTMLInputElement: dom.window.HTMLInputElement,
    HTMLSelectElement: dom.window.HTMLSelectElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    KeyboardEvent: dom.window.KeyboardEvent,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    fetch: fetchImpl,
  });
  const container = dom.window.document.getElementById("root") as HTMLDivElement;
  const root: Root = createRoot(container);
  await React.act(async () => {
    root.render(element);
    await Promise.resolve();
  });
  return {
    dom,
    container,
    unmount: async () => {
      await React.act(async () => { root.unmount(); });
      restore();
      dom.window.close();
    },
  };
}

function setControlValue(dom: JSDOM, el: HTMLInputElement | HTMLSelectElement, value: string): void {
  const isSelect = el instanceof dom.window.HTMLSelectElement;
  const proto = isSelect ? dom.window.HTMLSelectElement.prototype : dom.window.HTMLInputElement.prototype;
  Object.getOwnPropertyDescriptor(proto, "value")?.set?.call(el, value);
  if (isSelect) {
    el.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
    return;
  }
  const propsKey = Object.keys(el).find((k) => k.startsWith("__reactProps$"));
  const reactProps = propsKey
    ? (el as unknown as Record<string, { onChange?: (ev: unknown) => void }>)[propsKey]
    : undefined;
  if (typeof reactProps?.onChange === "function") {
    reactProps.onChange({ target: el, currentTarget: el, preventDefault: () => {}, stopPropagation: () => {} });
    return;
  }
  el.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
}

function makeFixturePlugins(): PluginInfo[] {
  return [
    {
      id: "vernier.research",
      display_name: "Vernier Research",
      description: "Поиск arXiv и OpenAlex в изолированном процессе.",
      version: "1.0.0",
      origin: "official",
      state: "idle",
      enabled: true,
      capabilities: ["research.search"],
      sandbox_mode: "seatbelt",
      latency_ms: 42,
      last_used_at: "2026-12-25T10:00:00Z",
      config_schema: {
        groups: [
          { id: "connection", label: "Подключение" },
          { id: "advanced", label: "Расширенные", collapsed: true },
        ],
        fields: [
          { key: "base_url", type: "string", label: "Базовый URL", format: "url", required: true, group: "connection" },
          { key: "api_token", type: "secret", label: "API токен", required: true, group: "connection" },
          { key: "timeout_seconds", type: "integer", label: "Таймаут (сек)", min: 1, max: 60, default: 10, group: "connection" },
          { key: "polite_mode", type: "boolean", label: "Вежливый пул", default: true, group: "connection" },
          { key: "mode", type: "enum", label: "Режим", options: ["fast", "balanced", "strict"], default: "balanced", group: "connection" },
          { key: "region", type: "enum", label: "Регион", options: ["eu", "us", "ap", "global"], default: "global", group: "advanced" },
          { key: "allowed_hosts", type: "array<string>", label: "Разрешённые хосты", max_items: 3, group: "advanced" },
        ],
      },
      config: {
        base_url: "https://api.openalex.org",
        timeout_seconds: 15,
        polite_mode: true,
        mode: "balanced",
        region: "global",
        allowed_hosts: ["api.openalex.org"],
      },
      secrets: { api_token: { configured: true, updated_at: "2026-12-24T12:00:00Z" } },
    },
    {
      id: "vrn-plugin-jira",
      display_name: "Vernier Jira",
      description: "Публикация комментариев и приём сигналов Jira.",
      version: "1.0.0",
      origin: "official",
      state: "unconfigured",
      enabled: false,
      capabilities: ["comment.publish", "signal.jira"],
      config_schema: { fields: [] },
      config: {},
      secrets: {},
    },
    {
      id: "repo-semgrep",
      display_name: "Semgrep Sensor",
      description: "Статический сенсор, объявленный в .vernier/plugins.yaml.",
      version: "0.3.1",
      origin: "repo_declared",
      state: "pending_operator_approval",
      enabled: false,
      capabilities: ["sensor.v1"],
      config_schema: { fields: [] },
      config: {},
      secrets: {},
    },
  ];
}

describe("plugins API normalization", () => {
  it("normalizes pkg/pluginapi Manifest wire fields and strips secret keys from config", () => {
    const info = normalizePluginInfo({
      id: "vrn-plugin-jira",
      name: "Vernier Jira Plugin",
      version: "1.0.0",
      origin: "official",
      state: "idle",
      enabled: true,
      capabilities: ["comment.publish"],
      config_schema: {
        fields: [
          { name: "base_url", type: "url", required: true },
          { name: "timeout_seconds", type: "int", min: 1, max: 120 },
          { name: "dry_run", type: "bool" },
          { name: "projects", type: "string_list" },
          { name: "api_token", type: "string", secret: true, required: true },
        ],
      },
      config: { base_url: "https://jira.example.com", api_token: "SHOULD_NEVER_LEAK" },
      secrets: { api_token: { configured: true, updated_at: "2026-12-24T12:00:00Z" } },
    });
    expect(info?.config_schema.fields.map((f) => `${f.key}:${f.type}`)).toEqual([
      "base_url:string", "timeout_seconds:integer", "dry_run:boolean", "projects:array<string>", "api_token:secret",
    ]);
    expect(info?.config_schema.fields[0]?.format).toBe("url");
    expect(info?.config).toEqual({ base_url: "https://jira.example.com" });
    expect("api_token" in (info?.config ?? {})).toBe(false);
  });
});

describe("SettingsPluginsSection UI", () => {
  it("renders Day-1 progressive disclosure groups with zero nagging banners", async () => {
    const fetchMock = (async () => Response.json({ plugins: makeFixturePlugins() })) as typeof fetch;
    const harness = await mountPlugins(<SettingsPluginsSection enabled canAdmin />, fetchMock);
    try {
      const activeGroup = harness.container.querySelector('[data-plugins-group="active"]');
      const availableGroup = harness.container.querySelector('[data-plugins-group="available"]');
      expect(activeGroup?.textContent).toContain(t("plugins.activeGroup"));
      expect(activeGroup?.textContent).toContain("Vernier Research");
      expect(activeGroup?.textContent).toContain("Semgrep Sensor");
      expect(activeGroup?.textContent).not.toContain("Vernier Jira");

      const availableToggle = availableGroup?.querySelector<HTMLButtonElement>('[data-plugins-available-toggle="true"]');
      expect(availableToggle?.getAttribute("aria-expanded")).toBe("false");
      expect(availableToggle?.textContent).toContain(t("plugins.availableGroup", { count: 1 }));
      expect(harness.container.querySelectorAll('[role="alert"]')).toHaveLength(0);

      await React.act(async () => { availableToggle?.click(); });
      expect(availableToggle?.getAttribute("aria-expanded")).toBe("true");
      expect(availableGroup?.textContent).toContain("Vernier Jira");
    } finally {
      await harness.unmount();
    }
  });

  it("renders all 6 schema field types, masks AEAD secrets, validates, and excludes secrets from PATCH config", async () => {
    const calls: Array<{ url: string; method?: string; body?: unknown }> = [];
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const parsedBody = typeof init?.body === "string" && init.body ? JSON.parse(init.body) : undefined;
      calls.push({ url, method: init?.method, body: parsedBody });
      if (url === "/api/plugins/vernier.research/secrets/api_token" && init?.method === "PUT") {
        return Response.json({ configured: true, updated_at: "2026-12-26T10:00:00Z" });
      }
      if (url === "/api/plugins/vernier.research/secrets/api_token" && init?.method === "DELETE") {
        return new Response(null, { status: 204 });
      }
      if (url === "/api/plugins/vernier.research/config" && init?.method === "PATCH") {
        return Response.json({ plugin: { ...makeFixturePlugins()[0], config: parsedBody } });
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[makeFixturePlugins()[0]]} />,
      fetchMock,
    );
    try {
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-configure="vernier.research"]')?.click();
      });

      expect(harness.container.querySelector('[data-plugin-string-input="base_url"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-plugin-integer-input="timeout_seconds"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-plugin-bool-input="polite_mode"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-plugin-enum-segmented="mode"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-plugin-enum-select="region"]')).not.toBeNull();
      expect(harness.container.querySelector('[data-plugin-array-input="allowed_hosts"]')).not.toBeNull();

      expect(harness.container.querySelector('[data-plugin-secret-masked="api_token"]')?.textContent).toBe("••••••");
      expect(harness.container.querySelector('[data-plugin-secret-input="api_token"]')).toBeNull();

      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-secret-replace="api_token"]')?.click();
      });
      const secretInput = harness.container.querySelector<HTMLInputElement>('[data-plugin-secret-input="api_token"]');
      expect(secretInput?.type).toBe("password");
      expect(secretInput?.getAttribute("autocomplete")).toBe("new-password");

      await React.act(async () => {
        if (secretInput) setControlValue(harness.dom, secretInput, "super-secret-pat-123");
      });
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-secret-save="api_token"]')?.click();
        await Promise.resolve();
      });

      expect(calls[0]).toEqual({
        url: "/api/plugins/vernier.research/secrets/api_token",
        method: "PUT",
        body: { value: "super-secret-pat-123" },
      });
      expect(harness.container.innerHTML).not.toContain("super-secret-pat-123");

      const advToggle = harness.container.querySelector<HTMLButtonElement>('[data-plugin-group-toggle="advanced"]');
      expect(advToggle?.getAttribute("aria-expanded")).toBe("false");
      await React.act(async () => { advToggle?.click(); });
      const arrayInput = harness.container.querySelector<HTMLInputElement>('[data-plugin-array-input="allowed_hosts"]');
      await React.act(async () => {
        if (arrayInput) setControlValue(harness.dom, arrayInput, "export.arxiv.org");
      });
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-array-add="allowed_hosts"]')?.click();
      });

      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-bool-input="polite_mode"]')?.click();
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-enum-option="mode:strict"]')?.click();
      });
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-config-save="vernier.research"]')?.click();
        await Promise.resolve();
      });

      const patchCall = calls.find((c) => c.method === "PATCH");
      expect(patchCall?.url).toBe("/api/plugins/vernier.research/config");
      expect(patchCall?.body).toEqual({
        base_url: "https://api.openalex.org",
        timeout_seconds: 15,
        polite_mode: false,
        mode: "strict",
        region: "global",
        allowed_hosts: ["api.openalex.org", "export.arxiv.org"],
      });
      expect("api_token" in ((patchCall?.body as Record<string, unknown>) ?? {})).toBe(false);

      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-secret-delete="api_token"]')?.click();
        await Promise.resolve();
      });
      expect(calls.some((c) => c.method === "DELETE" && c.url.endsWith("/secrets/api_token"))).toBe(true);
      expect(harness.container.querySelector('[data-plugin-secret-input="api_token"]')).not.toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("handles enable/disable toggle, pending approval trust, and health test pass/error states", async () => {
    const calls: Array<{ url: string; method?: string }> = [];
    let testAttempt = 0;
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push({ url, method: init?.method });
      if (url.endsWith("/disable")) return Response.json({ plugin: { ...makeFixturePlugins()[0], enabled: false, state: "disabled" } });
      if (url.endsWith("/trust")) return Response.json({ plugin: { ...makeFixturePlugins()[2], state: "disabled", enabled: false } });
      if (url.endsWith("/test")) {
        testAttempt += 1;
        if (testAttempt === 1) return Response.json({ ok: true, status: "ok", latency_ms: 19, detail: "healthy" });
        return new Response(JSON.stringify({ detail: "upstream timeout" }), { status: 502, headers: { "Content-Type": "application/json" } });
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[makeFixturePlugins()[0], makeFixturePlugins()[2]]} />,
      fetchMock,
    );
    try {
      const toggle = harness.container.querySelector<HTMLButtonElement>('[data-plugin-toggle="vernier.research"]');
      expect(toggle?.getAttribute("aria-checked")).toBe("true");
      await React.act(async () => { toggle?.click(); await Promise.resolve(); });
      expect(calls[0]).toEqual({ url: "/api/plugins/vernier.research/disable", method: "POST" });

      const trustBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-trust="repo-semgrep"]');
      expect(trustBtn).not.toBeNull();
      await React.act(async () => { trustBtn?.click(); await Promise.resolve(); });
      expect(calls[1]).toEqual({ url: "/api/plugins/repo-semgrep/trust", method: "POST" });
      expect(harness.container.querySelector('[data-plugin-trust="repo-semgrep"]')).toBeNull();

      const testBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="repo-semgrep"]');
      await React.act(async () => { testBtn?.click(); await Promise.resolve(); });
      let strip = harness.container.querySelector('[data-plugin-health-result="repo-semgrep"]');
      expect(strip?.getAttribute("data-plugin-health-ok")).toBe("true");
      expect(strip?.textContent).toContain(t("plugins.health.latencyMs", { ms: 19 }));

      await React.act(async () => { testBtn?.click(); await Promise.resolve(); });
      strip = harness.container.querySelector('[data-plugin-health-result="repo-semgrep"]');
      expect(strip?.getAttribute("data-plugin-health-ok")).toBe("false");
      expect(strip?.textContent).toContain("upstream timeout");
    } finally {
      await harness.unmount();
    }
  });

  it("renders calm read-only capability summary when canAdmin is false", async () => {
    const fetchMock = (async () => Response.json({ plugins: makeFixturePlugins() })) as typeof fetch;
    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin={false} initialPlugins={makeFixturePlugins()} />,
      fetchMock,
    );
    try {
      expect(harness.container.querySelector('[data-plugins-readonly="true"]')).not.toBeNull();
      expect(harness.container.textContent).toContain("Vernier Research");
      expect(harness.container.textContent).toContain("research.search");
      expect(harness.container.querySelectorAll('[role="switch"]')).toHaveLength(0);
      expect(harness.container.querySelectorAll('[data-plugin-configure]')).toHaveLength(0);
      expect(harness.container.querySelectorAll('[data-plugin-trust]')).toHaveLength(0);
      expect(harness.container.querySelectorAll('[data-plugin-test]')).toHaveLength(0);
      expect(harness.container.querySelectorAll('input[type="password"]')).toHaveLength(0);
    } finally {
      await harness.unmount();
    }
  });

  it("validates string url format and integer bounds client-side before PATCH", async () => {
    const calls: string[] = [];
    const fetchMock = (async (input: RequestInfo | URL) => {
      calls.push(String(input));
      return Response.json({});
    }) as typeof fetch;
    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[makeFixturePlugins()[0]]} />,
      fetchMock,
    );
    try {
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-configure="vernier.research"]')?.click();
      });
      const urlInput = harness.container.querySelector<HTMLInputElement>('[data-plugin-string-input="base_url"]');
      const intInput = harness.container.querySelector<HTMLInputElement>('[data-plugin-integer-input="timeout_seconds"]');
      await React.act(async () => {
        if (urlInput) setControlValue(harness.dom, urlInput, "not-a-url");
        if (intInput) setControlValue(harness.dom, intInput, "999");
      });
      await React.act(async () => {
        harness.container.querySelector<HTMLButtonElement>('[data-plugin-config-save="vernier.research"]')?.click();
        await Promise.resolve();
      });
      expect(calls).toHaveLength(0);
      expect(harness.container.querySelector('[data-plugin-field-error="base_url"]')?.textContent).toContain("URL");
      expect(harness.container.querySelector('[data-plugin-field-error="timeout_seconds"]')?.textContent).toContain("60");
    } finally {
      await harness.unmount();
    }
  });

  it("renders trust recovery for paused_drift, disables toggle/test, and clears stale errors on trust", async () => {
    const calls: Array<{ url: string; method?: string }> = [];
    const drifted: PluginInfo = {
      ...makeFixturePlugins()[0],
      id: "custom-drift",
      display_name: "Custom Drift",
      origin: "custom",
      state: "paused_drift",
      enabled: true,
      error: "binary sha256 pin mismatch",
    };
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push({ url, method: init?.method });
      if (url === "/api/plugins/custom-drift/trust" && init?.method === "POST") {
        return Response.json({ plugin: { ...drifted, state: "idle", error: undefined } });
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[drifted]} />,
      fetchMock,
    );
    try {
      const trustBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-trust="custom-drift"]');
      const toggleBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-toggle="custom-drift"]');
      const testBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="custom-drift"]');
      expect(trustBtn?.textContent).toContain(t("plugins.actions.retrust"));
      expect(harness.container.textContent).toContain(t("plugins.state.paused_drift"));
      expect(toggleBtn?.disabled).toBe(true);
      expect(testBtn?.disabled).toBe(true);
      expect(harness.container.querySelector('[data-plugin-error="custom-drift"]')?.textContent).toContain("binary sha256 pin mismatch");

      await React.act(async () => { trustBtn?.click(); await Promise.resolve(); });
      expect(calls).toEqual([{ url: "/api/plugins/custom-drift/trust", method: "POST" }]);
      expect(harness.container.querySelector('[data-plugin-card="custom-drift"]')?.getAttribute("data-plugin-state")).toBe("idle");
      expect(harness.container.querySelector('[data-plugin-trust="custom-drift"]')).toBeNull();
      expect(harness.container.querySelector('[data-plugin-error="custom-drift"]')).toBeNull();
      expect(harness.container.querySelector<HTMLButtonElement>('[data-plugin-toggle="custom-drift"]')?.disabled).toBe(false);
      expect(harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="custom-drift"]')?.disabled).toBe(false);
    } finally {
      await harness.unmount();
    }
  });

  it("refreshes plugin state after failed test to surface paused_drift trust recovery and clears health error on trust", async () => {
    const calls: Array<{ url: string; method?: string }> = [];
    const basePlugin: PluginInfo = {
      ...makeFixturePlugins()[0],
      id: "custom-drift",
      display_name: "Custom Drift",
      origin: "custom",
      state: "idle",
      enabled: true,
    };
    const driftedPlugin: PluginInfo = {
      ...basePlugin,
      state: "paused_drift",
      error: "binary sha256 pin mismatch",
    };
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push({ url, method: init?.method });
      if (url === "/api/plugins/custom-drift/test" && init?.method === "POST") {
        return new Response(JSON.stringify({ detail: "binary sha256 pin mismatch" }), {
          status: 500,
          headers: { "Content-Type": "application/json" },
        });
      }
      if (url === "/api/plugins" && init?.method === "GET") {
        return Response.json({ plugins: [driftedPlugin] });
      }
      if (url === "/api/plugins/custom-drift/trust" && init?.method === "POST") {
        return Response.json({ plugin: { ...basePlugin, state: "idle", error: undefined } });
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[basePlugin]} />,
      fetchMock,
    );
    try {
      const testBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="custom-drift"]');
      await React.act(async () => {
        testBtn?.click();
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });

      expect(calls).toEqual([
        { url: "/api/plugins/custom-drift/test", method: "POST" },
        { url: "/api/plugins", method: "GET" },
      ]);
      expect(harness.container.querySelector('[data-plugin-card="custom-drift"]')?.getAttribute("data-plugin-state")).toBe("paused_drift");
      expect(harness.container.textContent).toContain(t("plugins.state.paused_drift"));
      expect(harness.container.querySelector('[data-plugin-trust="custom-drift"]')?.textContent).toContain(t("plugins.actions.retrust"));
      expect(harness.container.querySelector<HTMLButtonElement>('[data-plugin-toggle="custom-drift"]')?.disabled).toBe(true);
      expect(harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="custom-drift"]')?.disabled).toBe(true);
      expect(harness.container.querySelector('[data-plugin-health-result="custom-drift"]')?.textContent).toContain("binary sha256 pin mismatch");
      expect(harness.container.querySelector('[data-plugin-error="custom-drift"]')).toBeNull();
      expect(harness.container.querySelectorAll('[role="alert"]')).toHaveLength(1);

      const trustBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-trust="custom-drift"]');
      await React.act(async () => { trustBtn?.click(); await Promise.resolve(); });
      expect(harness.container.querySelector('[data-plugin-card="custom-drift"]')?.getAttribute("data-plugin-state")).toBe("idle");
      expect(harness.container.querySelector('[data-plugin-health-result="custom-drift"]')).toBeNull();
      expect(harness.container.querySelector('[data-plugin-error="custom-drift"]')).toBeNull();
      expect(harness.container.querySelector('[data-plugin-trust="custom-drift"]')).toBeNull();
    } finally {
      await harness.unmount();
    }
  });

  it("deduplicates matching plugin.error with non-ok healthResult.detail but keeps distinct errors", async () => {
    let attempt = 0;
    const basePlugin: PluginInfo = { ...makeFixturePlugins()[0], error: "  binary sha256 pin mismatch  " };
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url.endsWith("/test") && init?.method === "POST") {
        attempt += 1;
        return Response.json({
          ok: false,
          status: "error",
          latency_ms: 7,
          detail: attempt === 1 ? "binary sha256 pin mismatch" : "connection refused",
        });
      }
      if (url === "/api/plugins" && init?.method === "GET") {
        return Response.json({ plugins: [basePlugin] });
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const harness = await mountPlugins(
      <SettingsPluginsSection enabled canAdmin initialPlugins={[basePlugin]} />,
      fetchMock,
    );
    try {
      const testBtn = harness.container.querySelector<HTMLButtonElement>('[data-plugin-test="vernier.research"]');
      await React.act(async () => {
        testBtn?.click();
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(harness.container.querySelector('[data-plugin-health-result="vernier.research"]')?.textContent).toContain("binary sha256 pin mismatch");
      expect(harness.container.querySelector('[data-plugin-error="vernier.research"]')).toBeNull();
      expect(harness.container.querySelectorAll('[role="alert"]')).toHaveLength(1);

      await React.act(async () => {
        testBtn?.click();
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
      });
      expect(harness.container.querySelector('[data-plugin-health-result="vernier.research"]')?.textContent).toContain("connection refused");
      expect(harness.container.querySelector('[data-plugin-error="vernier.research"]')?.textContent).toContain("binary sha256 pin mismatch");
      expect(harness.container.querySelectorAll('[role="alert"]')).toHaveLength(2);
    } finally {
      await harness.unmount();
    }
  });
});
