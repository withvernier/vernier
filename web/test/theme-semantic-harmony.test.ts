import { describe, expect, it } from "bun:test";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { THEME_PRESETS, type ThemeId } from "@/app/theme";

const TEST_DIR = dirname(fileURLToPath(import.meta.url));
const STYLES_DIR = resolve(TEST_DIR, "../src/styles");

const LIGHT_THEME_IDS: readonly ThemeId[] = [
  "alabaster",
  "paper",
  "nordic-light",
  "sage-light",
  "rose-light",
];

const DARK_THEME_IDS: readonly ThemeId[] = [
  "graphite",
  "midnight",
  "forest",
  "espresso",
  "velvet",
  "nord",
  "obsidian",
];

const ALL_THEME_IDS: readonly ThemeId[] = [...LIGHT_THEME_IDS, ...DARK_THEME_IDS];

const SURFACE_MIX_TOKENS = [
  "--success-bg",
  "--success-border",
  "--warning-bg",
  "--warning-border",
  "--danger-bg",
  "--danger-border",
  "--info-bg",
  "--info-border",
  "--l1-bg",
  "--l1-border",
  "--l2-bg",
  "--l2-border",
  "--l3-bg",
  "--l3-border",
  "--l4-bg",
  "--l4-border",
  "--c4-bg",
  "--c4-border",
  "--diff-add-bg",
  "--diff-add-gutter",
  "--diff-del-bg",
  "--diff-del-gutter",
] as const;

const FG_AND_BAR_TOKENS = [
  "--success-fg",
  "--warning-fg",
  "--danger-fg",
  "--info-fg",
  "--l1-fg",
  "--l1-bar",
  "--l2-fg",
  "--l2-bar",
  "--l3-fg",
  "--l3-bar",
  "--l4-fg",
  "--l4-bar",
  "--c4-fg",
  "--c4-bar",
] as const;

interface OklchColor {
  l: number;
  c: number;
  h: number;
}

function parseThemeBlocks(css: string): Map<string, Map<string, string>> {
  const blocks = new Map<string, Map<string, string>>();
  const blockRe = /([^{}]+)\{([^{}]*)\}/g;
  for (const match of css.matchAll(blockRe)) {
    const selector = match[1].trim();
    const body = match[2];
    const themeMatch = selector.match(/\[data-theme="([a-z0-9-]+)"\]/);
    if (!themeMatch) continue;
    const themeId = themeMatch[1];
    const tokens = blocks.get(themeId) ?? new Map<string, string>();
    const declRe = /(--[a-z0-9-]+)\s*:\s*([^;]+);/g;
    for (const decl of body.matchAll(declRe)) {
      tokens.set(decl[1].trim(), decl[2].trim());
    }
    blocks.set(themeId, tokens);
  }
  return blocks;
}

function parseSingleSelectorBlock(css: string, selectorPrefix: string): Map<string, string> {
  const tokens = new Map<string, string>();
  const escaped = selectorPrefix.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
  const re = new RegExp(`^${escaped}\\s*\\{([^{}]*)\\}`, "m");
  const match = css.match(re);
  if (!match) return tokens;
  for (const decl of match[1].matchAll(/(--[a-z0-9-]+)\s*:\s*([^;]+);/g)) {
    tokens.set(decl[1].trim(), decl[2].trim());
  }
  return tokens;
}

function parseOklch(raw: string): OklchColor {
  const match = raw.match(
    /oklch\(\s*([0-9.]+)\s+([0-9.]+)\s+([0-9.]+)(?:\s*\/\s*[0-9.]+%?)?\s*\)/,
  );
  if (!match) {
    throw new Error(`Expected oklch() value, got: ${raw}`);
  }
  return {
    l: Number(match[1]),
    c: Number(match[2]),
    h: Number(match[3]),
  };
}

function hueDistance(a: number, b: number): number {
  const delta = Math.abs(a - b) % 360;
  return delta > 180 ? 360 - delta : delta;
}

function mixOklch(c1: OklchColor, p1: number, c2: OklchColor, p2: number): OklchColor {
  const w1 = p1 / (p1 + p2);
  const w2 = p2 / (p1 + p2);
  const l = w1 * c1.l + w2 * c2.l;
  const c = w1 * c1.c + w2 * c2.c;
  let h: number;
  if (c1.c === 0) {
    h = c2.h;
  } else if (c2.c === 0) {
    h = c1.h;
  } else {
    const diff = ((c2.h - c1.h + 540) % 360) - 180;
    h = (c1.h + w2 * diff + 360) % 360;
  }
  return { l, c, h };
}

function relativeLuminance(color: OklchColor): number {
  const rad = (color.h * Math.PI) / 180;
  const a = color.c * Math.cos(rad);
  const b = color.c * Math.sin(rad);
  const l_ = color.l + 0.3963377774 * a + 0.2158037573 * b;
  const m_ = color.l - 0.1055613458 * a - 0.0638541728 * b;
  const s_ = color.l - 0.0894841775 * a - 1.291485548 * b;
  const l = l_ * l_ * l_;
  const m = m_ * m_ * m_;
  const s = s_ * s_ * s_;
  const clamp = (v: number) => Math.max(0, Math.min(1, v));
  const r = clamp(+4.0767416621 * l - 3.3077115913 * m + 0.2309699292 * s);
  const g = clamp(-1.2684380046 * l + 2.6097574011 * m - 0.3413193965 * s);
  const bl = clamp(-0.0041960863 * l - 0.7034186147 * m + 1.707614701 * s);
  return 0.2126 * r + 0.7152 * g + 0.0722 * bl;
}

function wcagContrast(c1: OklchColor, c2: OklchColor): number {
  const l1 = relativeLuminance(c1);
  const l2 = relativeLuminance(c2);
  return (Math.max(l1, l2) + 0.05) / (Math.min(l1, l2) + 0.05);
}

function resolveColorMixWithSurface(expr: string, surface: OklchColor): OklchColor {
  const match = expr.match(
    /^color-mix\(\s*in oklch\s*,\s*var\(--surface\)\s+([0-9.]+)%\s*,\s*(oklch\([^)]+\))\s+([0-9.]+)%\s*\)$/,
  );
  if (!match) {
    throw new Error(`Expected color-mix(in oklch, var(--surface) X%, oklch(...) Y%), got: ${expr}`);
  }
  return mixOklch(surface, Number(match[1]), parseOklch(match[2]), Number(match[3]));
}

describe("theme semantic harmony across all 12 themes", () => {
  const globalsCss = readFileSync(resolve(STYLES_DIR, "globals.css"), "utf8");
  const themesCss = readFileSync(resolve(STYLES_DIR, "themes.css"), "utf8");
  const themesExtendedCss = readFileSync(resolve(STYLES_DIR, "themes-extended.css"), "utf8");
  const combinedCss = `${themesCss}\n${themesExtendedCss}`;
  const themeBlocks = parseThemeBlocks(combinedCss);

  it("keeps CSS files within the 600-line ceiling and preserves cascade specificity over :root/.dark", () => {
    expect(globalsCss.split("\n").length).toBeLessThanOrEqual(600);
    expect(themesCss.split("\n").length).toBeLessThanOrEqual(600);
    expect(themesExtendedCss.split("\n").length).toBeLessThanOrEqual(600);

    for (const id of LIGHT_THEME_IDS) {
      expect(combinedCss).toContain(`html[data-theme="${id}"]`);
    }
    for (const id of DARK_THEME_IDS) {
      expect(combinedCss).toContain(`html.dark[data-theme="${id}"]`);
      expect(combinedCss).toContain(`html[data-theme="${id}"]`);
    }

    const rootTokens = parseSingleSelectorBlock(globalsCss, ":root");
    const darkTokens = parseSingleSelectorBlock(globalsCss, ".dark");
    const alabaster = themeBlocks.get("alabaster");
    const graphite = themeBlocks.get("graphite");
    expect(alabaster).toBeDefined();
    expect(graphite).toBeDefined();

    for (const token of [...SURFACE_MIX_TOKENS, ...FG_AND_BAR_TOKENS]) {
      expect(rootTokens.get(token)).toBe(alabaster?.get(token));
      expect(darkTokens.get(token)).toBe(graphite?.get(token));
    }
  });

  it("defines the full semantic, L1-L4, C4, and diff token set for all 12 themes", () => {
    expect(THEME_PRESETS.map((p) => p.id)).toEqual([...ALL_THEME_IDS]);
    for (const id of ALL_THEME_IDS) {
      const tokens = themeBlocks.get(id);
      expect(tokens).toBeDefined();
      expect(tokens?.get("--surface")).toBeDefined();
      for (const token of [...SURFACE_MIX_TOKENS, ...FG_AND_BAR_TOKENS]) {
        expect(tokens?.get(token)).toBeDefined();
      }
    }
  });

  it("harmonizes every semantic, L1-L4, C4, and diff bg/border token via color-mix(in oklch, ...) with var(--surface)", () => {
    for (const id of ALL_THEME_IDS) {
      const tokens = themeBlocks.get(id);
      expect(tokens).toBeDefined();
      if (!tokens) continue;
      for (const token of SURFACE_MIX_TOKENS) {
        const value = tokens.get(token) ?? "";
        expect(value).toContain("color-mix(in oklch,");
        expect(value).toContain("var(--surface)");
      }
    }
  });

  it("differentiates semantic hues and chromas across light themes so no preset clones Alabaster", () => {
    const fgTokens = ["--info-fg", "--warning-fg", "--success-fg", "--danger-fg", "--l2-fg"] as const;

    const getHue = (theme: ThemeId, token: string) =>
      parseOklch(themeBlocks.get(theme)?.get(token) ?? "").h;
    const getChroma = (theme: ThemeId, token: string) =>
      parseOklch(themeBlocks.get(theme)?.get(token) ?? "").c;

    for (let i = 0; i < LIGHT_THEME_IDS.length; i += 1) {
      for (let j = i + 1; j < LIGHT_THEME_IDS.length; j += 1) {
        const a = LIGHT_THEME_IDS[i];
        const b = LIGHT_THEME_IDS[j];
        const totalHueSpread = fgTokens.reduce(
          (sum, token) => sum + hueDistance(getHue(a, token), getHue(b, token)),
          0,
        );
        expect(totalHueSpread).toBeGreaterThanOrEqual(45);
      }
    }

    // Paper: muted warm ink-petrol info (not cold Alabaster blue)
    expect(getHue("paper", "--info-fg")).toBeGreaterThanOrEqual(212);
    expect(getHue("paper", "--info-fg")).toBeLessThanOrEqual(218);
    expect(getChroma("paper", "--info-fg")).toBeGreaterThanOrEqual(0.075);
    expect(getChroma("paper", "--info-fg")).toBeLessThanOrEqual(0.09);
    expect(hueDistance(getHue("paper", "--info-fg"), getHue("alabaster", "--info-fg"))).toBeGreaterThanOrEqual(30);
    expect(getHue("paper", "--warning-fg")).toBeLessThanOrEqual(68);
    expect(getHue("paper", "--success-fg")).toBeLessThanOrEqual(138);
    expect(getHue("paper", "--danger-fg")).toBeGreaterThanOrEqual(32);

    // Nordic Light: cool glacial blue, cool mustard, pine/mint, lingonberry
    expect(getHue("nordic-light", "--warning-fg")).toBeGreaterThanOrEqual(90);
    expect(getHue("nordic-light", "--success-fg")).toBeGreaterThanOrEqual(168);
    expect(getHue("nordic-light", "--danger-fg")).toBeLessThanOrEqual(16);

    // Sage Light: deep teal-blue info, honey-olive warning, clay red
    expect(getHue("sage-light", "--info-fg")).toBeGreaterThanOrEqual(204);
    expect(getHue("sage-light", "--info-fg")).toBeLessThanOrEqual(210);
    expect(getHue("sage-light", "--danger-fg")).toBeGreaterThanOrEqual(28);

    // Rose Light: dusty cornflower info, carmine danger, berry orchid l2
    expect(getHue("rose-light", "--info-fg")).toBeGreaterThanOrEqual(262);
    expect(getHue("rose-light", "--danger-fg")).toBeLessThanOrEqual(10);
    expect(getHue("rose-light", "--l2-fg")).toBeGreaterThanOrEqual(324);
  });

  it("gives every dark theme its own semantic temperature, Nord muted chroma, and Obsidian crystal luminance", () => {
    const fgTokens = ["--info-fg", "--warning-fg", "--success-fg", "--danger-fg", "--l2-fg"] as const;

    const getColor = (theme: ThemeId, token: string) =>
      parseOklch(themeBlocks.get(theme)?.get(token) ?? "");

    for (let i = 0; i < DARK_THEME_IDS.length; i += 1) {
      for (let j = i + 1; j < DARK_THEME_IDS.length; j += 1) {
        const a = DARK_THEME_IDS[i];
        const b = DARK_THEME_IDS[j];
        if ((a === "graphite" && b === "obsidian") || (a === "obsidian" && b === "graphite")) {
          // Obsidian differentiates from Graphite primarily via elevated luminance and chroma on OLED black
          expect(getColor("obsidian", "--info-fg").l - getColor("graphite", "--info-fg").l).toBeGreaterThanOrEqual(0.035);
          expect(getColor("obsidian", "--warning-fg").l - getColor("graphite", "--warning-fg").l).toBeGreaterThanOrEqual(0.035);
          continue;
        }
        const totalHueSpread = fgTokens.reduce(
          (sum, token) => sum + hueDistance(getColor(a, token).h, getColor(b, token).h),
          0,
        );
        expect(totalHueSpread).toBeGreaterThanOrEqual(45);
      }
    }

    // Espresso warm patina-petrol & olive, Velvet twilight indigo & ruby, Forest woodland teal & copper
    expect(getColor("espresso", "--info-fg").h).toBeLessThanOrEqual(200);
    expect(getColor("espresso", "--success-fg").h).toBeLessThanOrEqual(130);
    expect(getColor("espresso", "--danger-fg").h).toBeGreaterThanOrEqual(34);
    expect(getColor("velvet", "--info-fg").h).toBeGreaterThanOrEqual(255);
    expect(getColor("velvet", "--danger-fg").h).toBeLessThanOrEqual(10);
    expect(getColor("forest", "--info-fg").h).toBeLessThanOrEqual(208);

    // Nord keeps its signature muted low-chroma frost tones
    expect(getColor("nord", "--info-fg").c).toBeLessThan(getColor("graphite", "--info-fg").c);
    expect(getColor("nord", "--warning-fg").c).toBeLessThan(getColor("graphite", "--warning-fg").c);
    expect(getColor("nord", "--success-fg").c).toBeLessThan(getColor("graphite", "--success-fg").c);
    expect(getColor("nord", "--danger-fg").c).toBeLessThan(getColor("graphite", "--danger-fg").c);
  });

  it("maintains WCAG AA+ (>= 4.5:1) contrast for every semantic foreground against its surface-mixed background", () => {
    const pairs = [
      ["--success-bg", "--success-fg"],
      ["--warning-bg", "--warning-fg"],
      ["--danger-bg", "--danger-fg"],
      ["--info-bg", "--info-fg"],
      ["--l1-bg", "--l1-fg"],
      ["--l2-bg", "--l2-fg"],
      ["--l3-bg", "--l3-fg"],
      ["--l4-bg", "--l4-fg"],
      ["--c4-bg", "--c4-fg"],
    ] as const;

    for (const id of ALL_THEME_IDS) {
      const tokens = themeBlocks.get(id);
      expect(tokens).toBeDefined();
      if (!tokens) continue;
      const surface = parseOklch(tokens.get("--surface") ?? "");
      for (const [bgToken, fgToken] of pairs) {
        const bg = resolveColorMixWithSurface(tokens.get(bgToken) ?? "", surface);
        const fg = parseOklch(tokens.get(fgToken) ?? "");
        const ratio = wcagContrast(bg, fg);
        expect(ratio).toBeGreaterThanOrEqual(4.5);
      }
    }
  });
});
