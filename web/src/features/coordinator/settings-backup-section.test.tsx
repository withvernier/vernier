import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import { getLocale, setLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import {
  type BackupManifestDTO,
  type BackupRestoreResponse,
  type BackupVerifyResponse,
  canTriggerBackupRestore,
  parseBackupFilename,
  SettingsBackupSection,
} from "./settings-backup-section";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

function makeManifest(overrides: Partial<BackupManifestDTO> = {}): BackupManifestDTO {
  return {
    version: 1,
    created_at: "2026-12-22T07:00:00Z",
    schema_version: 14,
    dump_file: "vernier.db",
    sha256: "abcdef1234567890fedcba9876543210abcdef1234567890fedcba9876543210",
    size_bytes: 204800,
    sanitized_dsn: "sqlite://vernier.db",
    project: "vernier-main",
    ...overrides,
  };
}

function makeVerifyResponse(
  overrides: Partial<BackupVerifyResponse> = {},
): BackupVerifyResponse {
  return {
    valid: true,
    manifest: makeManifest(),
    current_project: "vernier-main",
    project_matches: true,
    active_runs: 0,
    can_restore: true,
    archive_size_bytes: 65536,
    ...overrides,
  };
}

interface MountedHarness {
  dom: JSDOM;
  container: HTMLDivElement;
  queryClient: QueryClient;
  unmount: () => Promise<void>;
}

async function mountSection(
  element: React.ReactElement,
  fetchImpl: typeof fetch,
): Promise<MountedHarness> {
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
    HTMLAnchorElement: dom.window.HTMLAnchorElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    fetch: fetchImpl,
  });

  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  });
  const container = dom.window.document.getElementById("root") as HTMLDivElement;
  const root: Root = createRoot(container);

  await React.act(async () => {
    root.render(
      <QueryClientProvider client={queryClient}>{element}</QueryClientProvider>,
    );
  });

  return {
    dom,
    container,
    queryClient,
    unmount: async () => {
      await React.act(async () => {
        root.unmount();
      });
      queryClient.clear();
      restore();
      dom.window.close();
    },
  };
}

async function selectBackupFile(
  container: HTMLElement,
  dom: JSDOM,
  file: File,
): Promise<void> {
  const input = container.querySelector<HTMLInputElement>('[data-backup-file-input="true"]');
  expect(input).not.toBeNull();
  Object.defineProperty(input, "files", {
    value: [file],
    configurable: true,
  });
  await React.act(async () => {
    input?.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
    await Promise.resolve();
  });
}

describe("SettingsBackupSection helpers", () => {
  it("parses Content-Disposition filenames with fallback", () => {
    expect(
      parseBackupFilename('attachment; filename="vernier-backup-2026-12-22.vrnbak"'),
    ).toBe("vernier-backup-2026-12-22.vrnbak");
    expect(parseBackupFilename("attachment; filename=plain-backup.vrnbak")).toBe(
      "plain-backup.vrnbak",
    );
    expect(
      parseBackupFilename("attachment; filename*=UTF-8''vernier%20backup.vrnbak"),
    ).toBe("vernier backup.vrnbak");
    expect(parseBackupFilename(null)).toBe("vernier-backup.vrnbak");
  });

  it("evaluates restore eligibility across active runs and project mismatch", () => {
    expect(canTriggerBackupRestore(makeVerifyResponse(), false)).toBe(true);
    expect(canTriggerBackupRestore(makeVerifyResponse({ active_runs: 2 }), false)).toBe(
      false,
    );
    expect(
      canTriggerBackupRestore(
        makeVerifyResponse({ project_matches: false, can_restore: false }),
        false,
      ),
    ).toBe(false);
    expect(
      canTriggerBackupRestore(
        makeVerifyResponse({ project_matches: false, can_restore: false }),
        true,
      ),
    ).toBe(true);
    expect(
      canTriggerBackupRestore(
        makeVerifyResponse({ project_matches: false, active_runs: 1, can_restore: false }),
        true,
      ),
    ).toBe(false);
  });
});

describe("SettingsBackupSection UI flows", () => {
  it("exports .vrnbak via GET /api/backup/export with X-VRN-Desk header and parses Content-Disposition", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const calls: Array<{ url: string; init?: RequestInit }> = [];
    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      calls.push({ url: String(input), init });
      return new Response(new Uint8Array([0x1f, 0x8b, 0x08]), {
        status: 200,
        headers: {
          "Content-Type": "application/gzip",
          "Content-Disposition":
            'attachment; filename="vernier-backup-20261222.vrnbak"',
          "X-Vernier-Backup-SHA256": "deadbeef1234567890",
          "X-Vernier-Backup-Project": "vernier-main",
        },
      });
    }) as typeof fetch;

    const createdUrls: string[] = [];
    const revokedUrls: string[] = [];
    const scheduledTimeouts: Array<{ fn: () => void; delay: number }> = [];
    const origCreateObjectURL = URL.createObjectURL;
    const origRevokeObjectURL = URL.revokeObjectURL;
    const origSetTimeout = globalThis.setTimeout;
    URL.createObjectURL = (() => {
      const next = "blob:http://127.0.0.1:8791/mock-backup-1";
      createdUrls.push(next);
      return next;
    }) as typeof URL.createObjectURL;
    URL.revokeObjectURL = ((url: string) => {
      revokedUrls.push(url);
    }) as typeof URL.revokeObjectURL;
    globalThis.setTimeout = ((fn: TimerHandler, delay?: number) => {
      if (typeof fn === "function") {
        scheduledTimeouts.push({ fn: fn as () => void, delay: Number(delay ?? 0) });
      }
      return 0 as unknown as ReturnType<typeof setTimeout>;
    }) as unknown as typeof setTimeout;

    const harness = await mountSection(<SettingsBackupSection enabled />, fetchMock);
    const downloads: Array<{ href: string; download: string }> = [];
    const origAnchorClick = harness.dom.window.HTMLAnchorElement.prototype.click;
    harness.dom.window.HTMLAnchorElement.prototype.click = function clickSpy() {
      downloads.push({ href: this.href, download: this.download });
    };

    try {
      const exportBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-backup-export="true"]',
      );
      expect(exportBtn).not.toBeNull();

      await React.act(async () => {
        exportBtn?.click();
        await Promise.resolve();
      });

      expect(calls).toHaveLength(1);
      expect(calls[0]?.url).toBe("/api/backup/export");
      expect(calls[0]?.init?.method).toBe("GET");
      expect(calls[0]?.init?.credentials).toBe("same-origin");
      expect(
        new Headers(calls[0]?.init?.headers).get("X-VRN-Desk"),
      ).toBe("1");

      expect(createdUrls).toEqual(["blob:http://127.0.0.1:8791/mock-backup-1"]);
      expect(revokedUrls).toEqual([]);
      expect(scheduledTimeouts.some((t) => t.delay >= 60_000)).toBe(true);
      for (const timer of scheduledTimeouts) {
        timer.fn();
      }
      expect(revokedUrls).toEqual(["blob:http://127.0.0.1:8791/mock-backup-1"]);
      expect(downloads).toEqual([
        {
          href: "blob:http://127.0.0.1:8791/mock-backup-1",
          download: "vernier-backup-20261222.vrnbak",
        },
      ]);

      const statusEl = harness.container.querySelector(
        '[data-backup-export-status="success"]',
      );
      expect(statusEl?.textContent).toContain("vernier-backup-20261222.vrnbak");
      expect(statusEl?.textContent).toContain("deadbeef1234");
    } finally {
      harness.dom.window.HTMLAnchorElement.prototype.click = origAnchorClick;
      URL.createObjectURL = origCreateObjectURL;
      URL.revokeObjectURL = origRevokeObjectURL;
      globalThis.setTimeout = origSetTimeout;
      await harness.unmount();
    }
  });

  it("verifies uploaded archive, displays metadata, restores with safety_backup_path and invalidates queries", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const calls: Array<{ url: string; init?: RequestInit }> = [];
    const verifyPayload = makeVerifyResponse();
    const restorePayload: BackupRestoreResponse = {
      restored: true,
      verified: true,
      schema_version: 14,
      manifest: verifyPayload.manifest,
      safety_backup_path: "/var/lib/vernier/safety-20261222.vrnbak",
      project: "vernier-main",
    };

    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push({ url, init });
      if (url === "/api/backup/verify") {
        return Response.json(verifyPayload);
      }
      if (url === "/api/backup/restore") {
        return Response.json(restorePayload);
      }
      return new Response("Not found", { status: 404 });
    }) as typeof fetch;

    const restoredResults: BackupRestoreResponse[] = [];
    const harness = await mountSection(
      <SettingsBackupSection
        enabled
        onRestored={(res) => {
          restoredResults.push(res);
        }}
      />,
      fetchMock,
    );

    let invalidateCalls = 0;
    const origInvalidate = harness.queryClient.invalidateQueries.bind(
      harness.queryClient,
    );
    harness.queryClient.invalidateQueries = ((...args: Parameters<typeof origInvalidate>) => {
      invalidateCalls += 1;
      return origInvalidate(...args);
    }) as typeof harness.queryClient.invalidateQueries;

    try {
      const file = new File(["archive-bytes"], "snapshot.vrnbak", {
        type: "application/gzip",
      });
      await selectBackupFile(harness.container, harness.dom, file);

      expect(calls).toHaveLength(1);
      expect(calls[0]?.url).toBe("/api/backup/verify");
      expect(calls[0]?.init?.method).toBe("POST");
      expect(calls[0]?.init?.credentials).toBe("same-origin");
      expect(new Headers(calls[0]?.init?.headers).get("X-VRN-Desk")).toBe("1");
      expect(calls[0]?.init?.body).toBeInstanceOf(FormData);
      const verifyForm = calls[0]?.init?.body as FormData | undefined;
      const verifyUploaded = verifyForm?.get("file");
      expect(verifyUploaded).toBeInstanceOf(File);
      expect((verifyUploaded as File).name).toBe("snapshot.vrnbak");
      expect((verifyUploaded as File).size).toBe(file.size);

      const verifyCard = harness.container.querySelector('[data-backup-verify-card="true"]');
      expect(verifyCard).not.toBeNull();
      expect(verifyCard?.textContent).toContain("snapshot.vrnbak");
      expect(
        harness.container.querySelector('[data-backup-verify-sha256="true"]')?.textContent,
      ).toBe("abcdef123456");
      expect(
        harness.container.querySelector('[data-backup-verify-created="true"]')?.textContent
          ?.trim().length,
      ).toBeGreaterThan(0);

      const restoreBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-backup-restore="true"]',
      );
      expect(restoreBtn).not.toBeNull();
      expect(restoreBtn?.disabled).toBe(false);

      await React.act(async () => {
        restoreBtn?.click();
        await Promise.resolve();
      });

      expect(calls).toHaveLength(2);
      expect(calls[1]?.url).toBe("/api/backup/restore");
      expect(calls[1]?.init?.method).toBe("POST");
      expect(calls[1]?.init?.credentials).toBe("same-origin");
      expect(new Headers(calls[1]?.init?.headers).get("X-VRN-Desk")).toBe("1");
      const restoreForm = calls[1]?.init?.body as FormData | undefined;
      const restoreUploaded = restoreForm?.get("file");
      expect(restoreUploaded).toBeInstanceOf(File);
      expect((restoreUploaded as File).name).toBe("snapshot.vrnbak");
      expect(restoreForm?.get("allow_project_mismatch")).toBeNull();

      const safetyEl = harness.container.querySelector('[data-backup-safety-path="true"]');
      expect(safetyEl?.textContent).toContain("/var/lib/vernier/safety-20261222.vrnbak");
      expect(invalidateCalls).toBe(1);
      expect(restoredResults).toEqual([restorePayload]);
    } finally {
      await harness.unmount();
    }
  });

  it("blocks restore and shows warning when active_runs > 0", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const fetchMock = (async () =>
      Response.json(
        makeVerifyResponse({
          active_runs: 3,
          can_restore: false,
        }),
      )) as typeof fetch;

    const harness = await mountSection(<SettingsBackupSection enabled />, fetchMock);
    try {
      const file = new File(["archive"], "busy.vrnbak");
      await selectBackupFile(harness.container, harness.dom, file);

      const warning = harness.container.querySelector(
        '[data-backup-active-runs-warning="true"]',
      );
      expect(warning).not.toBeNull();
      expect(warning?.textContent).toContain("3");

      const restoreBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-backup-restore="true"]',
      );
      expect(restoreBtn?.disabled).toBe(true);
    } finally {
      await harness.unmount();
    }
  });

  it("requires explicit override checkbox on project_matches=false and sends allow_project_mismatch=true", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const calls: Array<{ url: string; init?: RequestInit }> = [];
    const verifyPayload = makeVerifyResponse({
      manifest: makeManifest({ project: "other-project" }),
      current_project: "vernier-main",
      project_matches: false,
      active_runs: 0,
      can_restore: false,
    });
    const restorePayload: BackupRestoreResponse = {
      restored: true,
      verified: true,
      schema_version: 14,
      manifest: verifyPayload.manifest,
      project: "vernier-main",
    };

    const fetchMock = (async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      calls.push({ url, init });
      if (url === "/api/backup/verify") return Response.json(verifyPayload);
      return Response.json(restorePayload);
    }) as typeof fetch;

    const harness = await mountSection(<SettingsBackupSection enabled />, fetchMock);
    try {
      const file = new File(["archive"], "foreign.vrnbak");
      await selectBackupFile(harness.container, harness.dom, file);

      expect(
        harness.container.querySelector('[data-backup-project-mismatch-warning="true"]'),
      ).not.toBeNull();

      const restoreBtn = harness.container.querySelector<HTMLButtonElement>(
        '[data-backup-restore="true"]',
      );
      expect(restoreBtn?.disabled).toBe(true);

      const checkbox = harness.container.querySelector<HTMLInputElement>(
        '[data-backup-allow-mismatch="true"]',
      );
      expect(checkbox).not.toBeNull();
      expect(checkbox?.checked).toBe(false);

      await React.act(async () => {
        checkbox?.click();
      });

      expect(checkbox?.checked).toBe(true);
      expect(restoreBtn?.disabled).toBe(false);

      await React.act(async () => {
        restoreBtn?.click();
        await Promise.resolve();
      });

      expect(calls).toHaveLength(2);
      expect(calls[1]?.url).toBe("/api/backup/restore?allow_project_mismatch=true");
      const sentForm = calls[1]?.init?.body as FormData;
      const sentFile = sentForm.get("file");
      expect(sentFile).toBeInstanceOf(File);
      expect((sentFile as File).name).toBe("foreign.vrnbak");
      expect(sentForm.get("allow_project_mismatch")).toBe("true");
    } finally {
      await harness.unmount();
    }
  });

  it("displays server error message when /api/backup/verify rejects a corrupted archive", async () => {
    setLocale("en", { persist: false, notifyBridge: false });
    const fetchMock = (async () =>
      new Response(
        JSON.stringify({
          error: "corrupted_archive",
          detail: "Archive checksum mismatch: corrupted .vrnbak file",
        }),
        {
          status: 422,
          headers: { "Content-Type": "application/json" },
        },
      )) as typeof fetch;

    const harness = await mountSection(<SettingsBackupSection enabled />, fetchMock);
    try {
      const file = new File(["not-a-valid-gzip"], "broken.vrnbak");
      await selectBackupFile(harness.container, harness.dom, file);

      const errorAlert = harness.container.querySelector('[data-backup-error="true"]');
      expect(errorAlert).not.toBeNull();
      expect(errorAlert?.textContent).toContain(
        "Archive checksum mismatch: corrupted .vrnbak file",
      );
      expect(
        harness.container.querySelector('[data-backup-verify-card="true"]'),
      ).toBeNull();
    } finally {
      await harness.unmount();
    }
  });
});
