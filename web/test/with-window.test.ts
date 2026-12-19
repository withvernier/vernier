import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { MacosRebuildButton } from "@/app/binary-stale-banner";
import { parseDeepLinkOpenParam } from "@/app/deep-links";
import { overrideGlobals, withGlobalProperty, withWindow } from "./with-window";

describe("withWindow and overrideGlobals isolation", () => {
  it("deletes globalThis.window after sync return and after throw when previously absent", () => {
    const initial = Object.getOwnPropertyDescriptor(globalThis, "window");
    if (initial) Reflect.deleteProperty(globalThis, "window");

    try {
      expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();
      expect("window" in globalThis).toBe(false);

      const seen = withWindow({ marker: "ok" }, () => {
        expect((globalThis as { window?: { marker?: string } }).window?.marker).toBe("ok");
        return 42;
      });
      expect(seen).toBe(42);
      expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();
      expect("window" in globalThis).toBe(false);

      expect(() =>
        withWindow({ marker: "boom" }, () => {
          expect((globalThis as { window?: { marker?: string } }).window?.marker).toBe("boom");
          throw new Error("forced failure");
        }),
      ).toThrow("forced failure");
      expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();
      expect("window" in globalThis).toBe(false);
    } finally {
      if (initial) Object.defineProperty(globalThis, "window", initial);
      else Reflect.deleteProperty(globalThis, "window");
    }
  });

  it("restores exact pre-existing data and accessor descriptors on return and throw", () => {
    const initial = Object.getOwnPropertyDescriptor(globalThis, "window");

    try {
      const originalValue = { id: "orig-data" };
      Object.defineProperty(globalThis, "window", {
        value: originalValue,
        writable: false,
        enumerable: false,
        configurable: true,
      });

      withWindow({ id: "override-1" }, () => {
        expect((globalThis as { window?: { id?: string } }).window?.id).toBe("override-1");
        withWindow({ id: "override-2" }, () => {
          expect((globalThis as { window?: { id?: string } }).window?.id).toBe("override-2");
        });
        expect((globalThis as { window?: { id?: string } }).window?.id).toBe("override-1");
      });

      const restoredData = Object.getOwnPropertyDescriptor(globalThis, "window");
      expect(restoredData).toEqual({
        value: originalValue,
        writable: false,
        enumerable: false,
        configurable: true,
      });

      const getter = () => ({ id: "orig-getter" });
      Object.defineProperty(globalThis, "window", {
        get: getter,
        enumerable: true,
        configurable: true,
      });

      expect(() =>
        withWindow({ id: "override-throw" }, () => {
          throw new Error("accessor failure");
        }),
      ).toThrow("accessor failure");

      const restoredAccessor = Object.getOwnPropertyDescriptor(globalThis, "window");
      expect(restoredAccessor?.get).toBe(getter);
      expect(restoredAccessor?.enumerable).toBe(true);
      expect(restoredAccessor?.configurable).toBe(true);
    } finally {
      if (initial) Object.defineProperty(globalThis, "window", initial);
      else Reflect.deleteProperty(globalThis, "window");
    }
  });

  it("keeps window active until async callback resolves or rejects and restores cleanly", async () => {
    const initial = Object.getOwnPropertyDescriptor(globalThis, "window");
    if (initial) Reflect.deleteProperty(globalThis, "window");

    try {
      const resolved = await withWindow({ asyncTag: "resolve" }, async () => {
        await Promise.resolve();
        return (globalThis as { window?: { asyncTag?: string } }).window?.asyncTag;
      });
      expect(resolved).toBe("resolve");
      expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();

      let caught: unknown;
      try {
        await withWindow({ asyncTag: "reject" }, async () => {
          await Promise.resolve();
          expect((globalThis as { window?: { asyncTag?: string } }).window?.asyncTag).toBe("reject");
          throw new Error("async boom");
        });
      } catch (err) {
        caught = err;
      }
      expect(caught).toBeInstanceOf(Error);
      expect((caught as Error).message).toBe("async boom");
      expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();
    } finally {
      if (initial) Object.defineProperty(globalThis, "window", initial);
      else Reflect.deleteProperty(globalThis, "window");
    }
  });

  it("restores multiple globals idempotently via overrideGlobals and withGlobalProperty", () => {
    const restore = overrideGlobals({
      __vrnTestGlobalA: "a",
      __vrnTestGlobalB: 123,
    });
    expect((globalThis as Record<string, unknown>).__vrnTestGlobalA).toBe("a");
    expect((globalThis as Record<string, unknown>).__vrnTestGlobalB).toBe(123);

    restore();
    expect("__vrnTestGlobalA" in globalThis).toBe(false);
    expect("__vrnTestGlobalB" in globalThis).toBe(false);

    // Calling restore a second time must not clobber a newer property.
    withGlobalProperty("__vrnTestGlobalA", "next", () => {
      restore();
      expect((globalThis as Record<string, unknown>).__vrnTestGlobalA).toBe("next");
    });
    expect("__vrnTestGlobalA" in globalThis).toBe(false);
  });

  it("prevents order dependence between coordinator deep-link parsing and MacosRebuildButton", () => {
    expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();

    withWindow({ location: { search: "?open=coordinator" } }, () => {
      expect(parseDeepLinkOpenParam([])).toBeNull();
    });
    expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();

    const outsideHtml = renderToStaticMarkup(React.createElement(MacosRebuildButton, { rebuilding: false }));
    expect(outsideHtml).toBe("");

    const vernierRebuildApp = { postMessage: () => {} };
    withWindow({ webkit: { messageHandlers: { vernierRebuildApp } } }, () => {
      const insideHtml = renderToStaticMarkup(React.createElement(MacosRebuildButton, { rebuilding: false }));
      expect(insideHtml).toContain('data-macos-rebuild-trigger="true"');
    });
    expect(Object.getOwnPropertyDescriptor(globalThis, "window")).toBeUndefined();
  });
});
