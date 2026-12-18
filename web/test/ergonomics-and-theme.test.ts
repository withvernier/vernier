import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, resolve } from "node:path";
import { DeskApiError, deskFetch, hasUIUpdate, subscribeToUIVersion } from "@/api/mutator";
import { LEVEL_COLOR, RISK_COLOR } from "@/lib/color-coding";
import { formatWaitAge } from "@/lib/ergonomics";
import { normalizeShortcutKey } from "@/lib/keyboard";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));

describe("theme tokens, keyboard layout normalization, and desk mutator", () => {
  it("defines OKLCH perceptual surface ladder and C4 tokens in both light and dark modes", () => {
    const css = readFileSync(resolve(TEST_DIR, "../src/styles/globals.css"), "utf8");
    expect(css).toContain(":root {");
    expect(css).toContain(".dark {");
    expect(css).toContain("--c4-bg:");
    expect(css).toContain("--c4-bar:");
    expect(css).toContain("--surface:");
    expect(css).toContain("oklch(");
    expect(css).toContain("--desk-right-fade");
  });

  it("normalizes keyboard shortcuts identically across English and Russian layouts", () => {
    const fakeEvent = (key: string, code: string, shiftKey = false) =>
      ({ key, code, shiftKey }) as KeyboardEvent;

    expect(normalizeShortcutKey(fakeEvent("п", "KeyG"))).toBe("g");
    expect(normalizeShortcutKey(fakeEvent("щ", "KeyO"))).toBe("o");
    expect(normalizeShortcutKey(fakeEvent("р", "KeyH"))).toBe("h");
    expect(normalizeShortcutKey(fakeEvent("с", "KeyC"))).toBe("c");
    expect(normalizeShortcutKey(fakeEvent("е", "KeyT"))).toBe("t");
    expect(normalizeShortcutKey(fakeEvent("х", "BracketLeft"))).toBe("[");
    expect(normalizeShortcutKey(fakeEvent("ъ", "BracketRight"))).toBe("]");
    expect(normalizeShortcutKey(fakeEvent("?", "Slash", true))).toBe("?");
    expect(normalizeShortcutKey(fakeEvent("1", "Digit1"))).toBe("1");
  });

  it("formats wait age urgency and exposes semantic L1-L4 and risk tokens", () => {
    const twoDaysAgo = new Date(Date.now() - 50 * 3_600_000).toISOString();
    const wait = formatWaitAge(twoDaysAgo);
    expect(wait?.urgent).toBe(true);
    expect(wait?.label).toBe("Ждёт 2д");

    expect(LEVEL_COLOR.L1.label).toBeTruthy();
    expect(LEVEL_COLOR.L4.label).toBeTruthy();
    expect(RISK_COLOR.high.label).toBeTruthy();
  });

  it("attaches X-VRN-Desk header, detects UI version drift, and throws typed DeskApiError", async () => {
    const prevFetch = globalThis.fetch;
    let seenDeskHeader = "";
    let callCount = 0;

    globalThis.fetch = (async (_input: RequestInfo | URL, init?: RequestInit) => {
      callCount += 1;
      const headers = new Headers(init?.headers);
      seenDeskHeader = headers.get("X-VRN-Desk") ?? "";
      if (callCount === 1) {
        return new Response(JSON.stringify({ ok: true }), {
          status: 200,
          headers: { "Content-Type": "application/json", "X-VRN-UI-Version": "v-1" },
        });
      }
      if (callCount === 2) {
        return new Response(JSON.stringify({ title: "Conflict", detail: "stale revision" }), {
          status: 409,
          headers: { "Content-Type": "application/json", "X-VRN-UI-Version": "v-2" },
        });
      }
      return new Response(null, { status: 204 });
    }) as typeof fetch;

    let notified = false;
    const unsub = subscribeToUIVersion(() => {
      notified = true;
    });

    try {
      const ok = await deskFetch<{ ok: boolean }>("/api/revision");
      expect(ok.ok).toBe(true);
      expect(seenDeskHeader).toBe("1");

      let caught: unknown;
      try {
        await deskFetch("/api/action", { method: "POST", body: JSON.stringify({ action: "decide" }) });
      } catch (err) {
        caught = err;
      }
      expect(caught).toBeInstanceOf(DeskApiError);
      expect((caught as DeskApiError).status).toBe(409);
      expect((caught as DeskApiError).detail).toBe("stale revision");
      expect(notified || hasUIUpdate()).toBe(true);
    } finally {
      unsub();
      globalThis.fetch = prevFetch;
    }
  });
});
