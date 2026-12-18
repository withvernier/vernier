import { withWindow } from "./with-window";
import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  applyThemeToDocument,
  DARK_THEME_PRESETS,
  LIGHT_THEME_PRESETS,
  normalizeThemePreference,
  resolveTheme,
  THEME_PRESET_BY_ID,
  THEME_PRESETS,
  toggleLightDarkPreference,
  type ThemeId,
} from "@/app/theme";
import { ThemeMenu, ThemeMenuBody } from "@/app/theme-menu";
import { Menu } from "@/components/ui/menu";
import { TooltipProvider } from "@/components/ui/tooltip";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));

describe("theme presets, preference normalization, and document sync", () => {
  it("normalizes legacy light/dark values, all 6 presets, system, and unknown inputs", () => {
    expect(normalizeThemePreference("light")).toBe("alabaster");
    expect(normalizeThemePreference("LIGHT")).toBe("alabaster");
    expect(normalizeThemePreference("dark")).toBe("graphite");
    expect(normalizeThemePreference("  Dark  ")).toBe("graphite");
    expect(normalizeThemePreference("system")).toBe("system");

    const allIds: ThemeId[] = [
      "alabaster",
      "paper",
      "nordic-light",
      "sage-light",
      "rose-light",
      "graphite",
      "midnight",
      "forest",
      "espresso",
      "velvet",
      "nord",
      "obsidian",
    ];
    for (const id of allIds) {
      expect(normalizeThemePreference(id)).toBe(id);
    }

    expect(normalizeThemePreference("unknown-theme")).toBe("system");
    expect(normalizeThemePreference("")).toBe("system");
    expect(normalizeThemePreference(null)).toBe("system");
    expect(normalizeThemePreference(undefined)).toBe("system");
  });

  it("resolves system and all 6 presets with valid dark flags and 3 OKLCH swatches", () => {
    expect(resolveTheme("system", false).id).toBe("alabaster");
    expect(resolveTheme("system", false).isDark).toBe(false);
    expect(resolveTheme("system", true).id).toBe("graphite");
    expect(resolveTheme("system", true).isDark).toBe(true);

    expect(THEME_PRESETS).toHaveLength(12);
    expect(LIGHT_THEME_PRESETS).toHaveLength(5);
    expect(DARK_THEME_PRESETS).toHaveLength(7);
    for (const preset of THEME_PRESETS) {
      const resolved = resolveTheme(preset.id, !preset.isDark);
      expect(resolved.id).toBe(preset.id);
      expect(resolved.isDark).toBe(preset.group === "dark");
      expect(resolved.canvasHex).toMatch(/^#[0-9a-f]{6}$/i);
      expect(resolved.swatches).toHaveLength(3);
      for (const swatch of resolved.swatches) {
        expect(swatch.startsWith("oklch(")).toBe(true);
      }
    }
  });

  it("toggles between light and dark presets cleanly with optional remembered choices", () => {
    expect(toggleLightDarkPreference("system", true)).toBe("alabaster");
    expect(toggleLightDarkPreference("system", false)).toBe("graphite");
    expect(toggleLightDarkPreference("midnight", true)).toBe("alabaster");
    expect(toggleLightDarkPreference("paper", false)).toBe("graphite");

    expect(
      toggleLightDarkPreference("midnight", true, { light: "nordic-light" }),
    ).toBe("nordic-light");
    expect(
      toggleLightDarkPreference("paper", false, { dark: "forest" }),
    ).toBe("forest");
    expect(
      toggleLightDarkPreference("obsidian", true, { light: "rose-light" }),
    ).toBe("rose-light");
    expect(
      toggleLightDarkPreference("sage-light", false, { dark: "espresso" }),
    ).toBe("espresso");
  });

  it("applies dataset.theme, dark class, colorScheme, and native macOS bridge message", () => {
    const prevDocument = Object.getOwnPropertyDescriptor(globalThis, "document");
    const classes = new Set<string>();
    const posted: Array<
      | "dark"
      | "light"
      | { mode: "dark" | "light"; theme?: string; backgroundHex?: string }
    > = [];
    const root = {
      dataset: {} as Record<string, string>,
      style: { colorScheme: "" },
      classList: {
        toggle(name: string, force?: boolean) {
          if (force) classes.add(name);
          else classes.delete(name);
          return classes.has(name);
        },
      },
    };

    Object.defineProperty(globalThis, "document", {
      value: { documentElement: root },
      configurable: true,
    });
    const vernierTheme = { postMessage: (value: (typeof posted)[number]) => posted.push(value) };
    try {
      withWindow({ webkit: { messageHandlers: { vernierTheme } } }, () => {
        applyThemeToDocument(THEME_PRESET_BY_ID.midnight);
        expect(root.dataset.theme).toBe("midnight");
        expect(classes.has("dark")).toBe(true);
        expect(root.style.colorScheme).toBe("dark");
        expect(posted).toEqual([
          {
            mode: "dark",
            theme: "midnight",
            backgroundHex: THEME_PRESET_BY_ID.midnight.canvasHex,
          },
        ]);

        applyThemeToDocument(THEME_PRESET_BY_ID.paper);
        expect(root.dataset.theme).toBe("paper");
        expect(classes.has("dark")).toBe(false);
        expect(root.style.colorScheme).toBe("light");
        expect(posted).toEqual([
          {
            mode: "dark",
            theme: "midnight",
            backgroundHex: THEME_PRESET_BY_ID.midnight.canvasHex,
          },
          {
            mode: "light",
            theme: "paper",
            backgroundHex: THEME_PRESET_BY_ID.paper.canvasHex,
          },
        ]);
      });
    } finally {
      if (prevDocument) Object.defineProperty(globalThis, "document", prevDocument);
      else Reflect.deleteProperty(globalThis, "document");
    }
  });

  it("declares all 6 theme selectors in themes.css and imports themes.css from globals.css", () => {
    const globalsCss = readFileSync(
      resolve(TEST_DIR, "../src/styles/globals.css"),
      "utf8",
    );
    const themesCss = readFileSync(
      resolve(TEST_DIR, "../src/styles/themes.css"),
      "utf8",
    );
    const themesExtendedCss = readFileSync(
      resolve(TEST_DIR, "../src/styles/themes-extended.css"),
      "utf8",
    );

    expect(globalsCss).toContain('@import "./themes.css";');
    expect(themesCss).toContain('@import "./themes-extended.css";');

    const extendedIds: ThemeId[] = [
      "sage-light",
      "rose-light",
      "espresso",
      "velvet",
      "nord",
      "obsidian",
    ];
    for (const id of extendedIds) {
      expect(themesExtendedCss).toContain(`[data-theme="${id}"]`);
    }

    const combinedCss = `${themesCss}\n${themesExtendedCss}`;
    for (const preset of THEME_PRESETS) {
      expect(combinedCss).toContain(`[data-theme="${preset.id}"]`);
    }
  });

  it("syncs all 12 themes in boot-init.js and index.html splash styles", () => {
    const bootInitJs = readFileSync(
      resolve(TEST_DIR, "../public/boot-init.js"),
      "utf8",
    );
    const indexHtml = readFileSync(
      resolve(TEST_DIR, "../index.html"),
      "utf8",
    );

    expect(bootInitJs).toContain('"vernier-theme"');
    expect(bootInitJs).toContain('"vrn-next-ui-theme"');
    for (const preset of THEME_PRESETS) {
      expect(bootInitJs).toContain(preset.id);
      expect(indexHtml).toContain(
        `html[data-theme="${preset.id}"] #vrn-boot-splash`,
      );
    }

    const runBoot = (opts: {
      search?: string;
      storage?: Record<string, string>;
      systemDark?: boolean;
    }) => {
      const classes = new Set<string>();
      const root = {
        dataset: {} as Record<string, string>,
        style: { colorScheme: "" },
        classList: {
          toggle(name: string, force?: boolean) {
            if (force) classes.add(name);
            else classes.delete(name);
            return classes.has(name);
          },
        },
      };
      const store = opts.storage ?? {};
      const mockWindow = {
        matchMedia: () => ({ matches: Boolean(opts.systemDark) }),
      };
      const fn = new Function(
        "window",
        "document",
        "location",
        "localStorage",
        "performance",
        bootInitJs,
      );
      fn(
        mockWindow,
        { documentElement: root },
        { search: opts.search ?? "" },
        { getItem: (k: string) => (k in store ? store[k] : null) },
        { now: () => 0 },
      );
      return {
        theme: root.dataset.theme,
        dark: classes.has("dark"),
        colorScheme: root.style.colorScheme,
      };
    };

    expect(runBoot({ search: "?theme=velvet" })).toEqual({
      theme: "velvet",
      dark: true,
      colorScheme: "dark",
    });
    expect(runBoot({ storage: { "vernier-theme": "rose-light" } })).toEqual({
      theme: "rose-light",
      dark: false,
      colorScheme: "light",
    });
    expect(
      runBoot({
        storage: {
          "vernier-theme": "system",
          "vrn-next-ui-theme": "light",
        },
        systemDark: true,
      }),
    ).toEqual({
      theme: "graphite",
      dark: true,
      colorScheme: "dark",
    });
    expect(
      runBoot({ storage: { "vrn-next-ui-theme": "dark" }, systemDark: false }),
    ).toEqual({
      theme: "graphite",
      dark: true,
      colorScheme: "dark",
    });
    expect(
      runBoot({ storage: { "vrn-next-ui-theme": "light" }, systemDark: true }),
    ).toEqual({
      theme: "alabaster",
      dark: false,
      colorScheme: "light",
    });
    expect(
      runBoot({ storage: { "vernier-theme": "unknown" }, systemDark: false }),
    ).toEqual({
      theme: "alabaster",
      dark: false,
      colorScheme: "light",
    });
  });

  it("avoids hardcoded neutral dark overlays in sheet tabs, theme menu, and menu primitives", () => {
    const files = [
      "../src/app/workspace-sheet-tabs.tsx",
      "../src/app/theme-menu.tsx",
      "../src/components/ui/menu.tsx",
    ];
    for (const rel of files) {
      const content = readFileSync(resolve(TEST_DIR, rel), "utf8");
      expect(content).not.toContain("dark:bg-black/25");
      expect(content).not.toContain("dark:bg-white/");
      expect(content).not.toContain("dark:border-white/");
      expect(content).not.toContain("dark:data-[highlighted]:bg-white/");
    }
  });
});

describe("ThemeMenu rendering", () => {
  it("renders trigger button with data-theme-menu-trigger and active theme metadata", () => {
    const html = renderToStaticMarkup(
      React.createElement(
        TooltipProvider,
        null,
        React.createElement(ThemeMenu, {
          preference: "midnight",
          activePreset: THEME_PRESET_BY_ID.midnight,
          systemPreset: THEME_PRESET_BY_ID.graphite,
          onSelect: () => {},
        }),
      ),
    );

    expect(html).toContain('data-theme-menu-trigger="true"');
    expect(html).toContain('aria-label="Выбор темы"');
    expect(html).toContain('data-active-theme="midnight"');
  });

  it("renders Системная, Светлые, Тёмные groups and all 6 presets in ThemeMenuBody", () => {
    const html = renderToStaticMarkup(
      React.createElement(
        Menu,
        { open: true },
        React.createElement(ThemeMenuBody, {
          preference: "forest",
          activePreset: THEME_PRESET_BY_ID.forest,
          systemPreset: THEME_PRESET_BY_ID.alabaster,
          onSelect: () => {},
        }),
      ),
    );

    expect(html).toContain("Системная");
    expect(html).toContain("Светлые");
    expect(html).toContain("Тёмные");
    expect(html).toContain("Алебастр");
    expect(html).toContain("Калька");
    expect(html).toContain("Север");
    expect(html).toContain("Шалфей");
    expect(html).toContain("Розовый кварц");
    expect(html).toContain("Графит");
    expect(html).toContain("Полночь");
    expect(html).toContain("Хвоя");
    expect(html).toContain("Эспрессо");
    expect(html).toContain("Бархат");
    expect(html).toContain("Фьорд");
    expect(html).toContain("Обсидиан");

    expect(html).toContain('data-theme-option="system"');
    for (const preset of THEME_PRESETS) {
      expect(html).toContain(`data-theme-option="${preset.id}"`);
    }
    expect(html).toContain('data-theme-option="forest" data-selected="true"');
  });
});
