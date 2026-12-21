import * as React from "react";

export type ThemeId =
  | "alabaster"
  | "paper"
  | "nordic-light"
  | "sage-light"
  | "rose-light"
  | "graphite"
  | "midnight"
  | "forest"
  | "espresso"
  | "velvet"
  | "nord"
  | "obsidian";

export type ThemePreference = "system" | ThemeId;

export interface ThemePreset {
  id: ThemeId;
  label: string;
  group: "light" | "dark";
  isDark: boolean;
  description: string;
  canvasHex: string;
  swatches: [string, string, string];
}

export const THEME_STORAGE_KEY = "vernier-theme";
export const LEGACY_THEME_STORAGE_KEY = "vrn-next-ui-theme";
export const LAST_LIGHT_STORAGE_KEY = "vernier-theme-last-light";
export const LAST_DARK_STORAGE_KEY = "vernier-theme-last-dark";

export const DEFAULT_LIGHT_THEME: ThemeId = "alabaster";
export const DEFAULT_DARK_THEME: ThemeId = "graphite";

export const THEME_PRESETS: readonly ThemePreset[] = [
  {
    id: "alabaster",
    label: "Алебастр",
    group: "light",
    isDark: false,
    description: "Светлая бумага, высокий контраст",
    canvasHex: "#f5f4f2",
    swatches: [
      "oklch(0.968 0.003 85)",
      "oklch(1 0 0)",
      "oklch(0.36 0.010 260)",
    ],
  },
  {
    id: "paper",
    label: "Калька",
    group: "light",
    isDark: false,
    description: "Тёплый крем, мягко для глаз",
    canvasHex: "#f5efe6",
    swatches: [
      "oklch(0.955 0.014 82)",
      "oklch(0.985 0.009 84)",
      "oklch(0.46 0.095 62)",
    ],
  },
  {
    id: "nordic-light",
    label: "Север",
    group: "light",
    isDark: false,
    description: "Прохладный сланец и чистые грани",
    canvasHex: "#eef3f7",
    swatches: [
      "oklch(0.962 0.008 242)",
      "oklch(0.996 0.003 240)",
      "oklch(0.44 0.115 248)",
    ],
  },
  {
    id: "sage-light",
    label: "Шалфей",
    group: "light",
    isDark: false,
    description: "Мягкий ботанический мятно-серый",
    canvasHex: "#eaf3ed",
    swatches: [
      "oklch(0.955 0.012 155)",
      "oklch(0.988 0.006 155)",
      "oklch(0.35 0.072 158)",
    ],
  },
  {
    id: "rose-light",
    label: "Розовый кварц",
    group: "light",
    isDark: false,
    description: "Тёплая бумага и сливовый акцент",
    canvasHex: "#fbf0ea",
    swatches: [
      "oklch(0.962 0.014 48)",
      "oklch(0.990 0.008 55)",
      "oklch(0.38 0.095 345)",
    ],
  },
  {
    id: "graphite",
    label: "Графит",
    group: "dark",
    isDark: true,
    description: "Тёмный графит, чёткая иерархия",
    canvasHex: "#090a0d",
    swatches: [
      "oklch(0.145 0.006 260)",
      "oklch(0.192 0.007 260)",
      "oklch(0.75 0.13 248)",
    ],
  },
  {
    id: "midnight",
    label: "Полночь",
    group: "dark",
    isDark: true,
    description: "Глубокий синий сланец",
    canvasHex: "#050a13",
    swatches: [
      "oklch(0.145 0.022 256)",
      "oklch(0.188 0.024 256)",
      "oklch(0.78 0.135 232)",
    ],
  },
  {
    id: "forest",
    label: "Хвоя",
    group: "dark",
    isDark: true,
    description: "Мягкий тёмно-оливковый графит",
    canvasHex: "#070d09",
    swatches: [
      "oklch(0.152 0.014 155)",
      "oklch(0.194 0.016 155)",
      "oklch(0.78 0.12 152)",
    ],
  },
  {
    id: "espresso",
    label: "Эспрессо",
    group: "dark",
    isDark: true,
    description: "Тёплый шоколадно-янтарный без синего",
    canvasHex: "#120a06",
    swatches: [
      "oklch(0.155 0.016 55)",
      "oklch(0.198 0.018 55)",
      "oklch(0.80 0.125 68)",
    ],
  },
  {
    id: "velvet",
    label: "Бархат",
    group: "dark",
    isDark: true,
    description: "Глубокий сливово-индиго и мягкий коралл",
    canvasHex: "#0c0a16",
    swatches: [
      "oklch(0.155 0.026 292)",
      "oklch(0.198 0.028 292)",
      "oklch(0.80 0.115 352)",
    ],
  },
  {
    id: "nord",
    label: "Фьорд",
    group: "dark",
    isDark: true,
    description: "Классический арктический сланец",
    canvasHex: "#151c24",
    swatches: [
      "oklch(0.225 0.018 250)",
      "oklch(0.268 0.020 250)",
      "oklch(0.80 0.095 220)",
    ],
  },
  {
    id: "obsidian",
    label: "Обсидиан",
    group: "dark",
    isDark: true,
    description: "Глубокий высококонтрастный OLED-чёрный",
    canvasHex: "#030404",
    swatches: [
      "oklch(0.102 0.003 260)",
      "oklch(0.145 0.004 260)",
      "oklch(0.955 0.003 85)",
    ],
  },
] as const;

export const LIGHT_THEME_PRESETS: readonly ThemePreset[] = THEME_PRESETS.filter(
  (preset) => preset.group === "light",
);

export const DARK_THEME_PRESETS: readonly ThemePreset[] = THEME_PRESETS.filter(
  (preset) => preset.group === "dark",
);

export const THEME_PRESET_BY_ID: Record<ThemeId, ThemePreset> =
  Object.fromEntries(
    THEME_PRESETS.map((preset) => [preset.id, preset]),
  ) as Record<ThemeId, ThemePreset>;

export function isThemeId(value: string): value is ThemeId {
  return Object.hasOwn(THEME_PRESET_BY_ID, value);
}

export function normalizeThemePreference(
  raw: string | null | undefined,
): ThemePreference {
  if (!raw) return "system";
  const normalized = raw.trim().toLowerCase();
  if (normalized === "light") return DEFAULT_LIGHT_THEME;
  if (normalized === "dark") return DEFAULT_DARK_THEME;
  if (normalized === "system") return "system";
  if (isThemeId(normalized)) return normalized;
  return "system";
}

export function resolveTheme(
  pref: ThemePreference,
  systemPrefersDark: boolean,
): ThemePreset {
  if (pref === "system") {
    return THEME_PRESET_BY_ID[
      systemPrefersDark ? DEFAULT_DARK_THEME : DEFAULT_LIGHT_THEME
    ];
  }
  return THEME_PRESET_BY_ID[pref] ?? THEME_PRESET_BY_ID[DEFAULT_LIGHT_THEME];
}

export function applyThemeToDocument(preset: ThemePreset): void {
  if (typeof document !== "undefined") {
    const root = document.documentElement;
    root.dataset.theme = preset.id;
    root.classList.toggle("dark", preset.isDark);
    root.style.colorScheme = preset.isDark ? "dark" : "light";
  }
  if (typeof window !== "undefined") {
    window.webkit?.messageHandlers?.vernierTheme?.postMessage({
      mode: preset.isDark ? "dark" : "light",
      theme: preset.id,
      backgroundHex: preset.canvasHex,
    });
  }
}

export function toggleLightDarkPreference(
  pref: ThemePreference,
  currentDark: boolean,
  lastChoices?: { light?: ThemeId; dark?: ThemeId },
): ThemeId {
  if (currentDark) {
    const candidate = lastChoices?.light;
    if (candidate && !THEME_PRESET_BY_ID[candidate].isDark) {
      return candidate;
    }
    if (pref !== "system" && !THEME_PRESET_BY_ID[pref].isDark) {
      return pref;
    }
    return DEFAULT_LIGHT_THEME;
  }
  const candidate = lastChoices?.dark;
  if (candidate && THEME_PRESET_BY_ID[candidate].isDark) {
    return candidate;
  }
  if (pref !== "system" && THEME_PRESET_BY_ID[pref].isDark) {
    return pref;
  }
  return DEFAULT_DARK_THEME;
}

function readSystemPrefersDark(): boolean {
  if (typeof window === "undefined" || typeof window.matchMedia !== "function") {
    return false;
  }
  return window.matchMedia("(prefers-color-scheme: dark)").matches;
}

function readStoredThemeByGroup(group: "light" | "dark"): ThemeId | undefined {
  if (typeof window === "undefined") return undefined;
  try {
    const key =
      group === "dark" ? LAST_DARK_STORAGE_KEY : LAST_LIGHT_STORAGE_KEY;
    const raw = localStorage.getItem(key);
    if (!raw) return undefined;
    const normalized = normalizeThemePreference(raw);
    if (
      normalized !== "system" &&
      THEME_PRESET_BY_ID[normalized].group === group
    ) {
      return normalized;
    }
  } catch {}
  return undefined;
}

function readInitialThemePreference(): ThemePreference {
  if (typeof window === "undefined") return "system";
  const queryTheme = new URLSearchParams(window.location.search).get("theme");
  if (queryTheme) {
    return normalizeThemePreference(queryTheme);
  }
  try {
    const saved = localStorage.getItem(THEME_STORAGE_KEY);
    if (saved !== null) return normalizeThemePreference(saved);
    const legacy = localStorage.getItem(LEGACY_THEME_STORAGE_KEY);
    if (legacy !== null) return normalizeThemePreference(legacy);
  } catch {}
  return "system";
}

function persistThemePreference(
  preference: ThemePreference,
  preset: ThemePreset,
): void {
  if (typeof window === "undefined") return;
  try {
    localStorage.setItem(THEME_STORAGE_KEY, preference);
    if (preference === "system") {
      localStorage.removeItem(LEGACY_THEME_STORAGE_KEY);
    } else {
      localStorage.setItem(
        LEGACY_THEME_STORAGE_KEY,
        preset.isDark ? "dark" : "light",
      );
      localStorage.setItem(
        preset.isDark ? LAST_DARK_STORAGE_KEY : LAST_LIGHT_STORAGE_KEY,
        preset.id,
      );
    }
  } catch {}
}

export interface UseThemePreferenceResult {
  preference: ThemePreference;
  preset: ThemePreset;
  systemPreset: ThemePreset;
  dark: boolean;
  setPreference: (next: ThemePreference) => void;
  toggleLightDark: () => void;
}

export function useThemePreference(): UseThemePreferenceResult {
  const [systemPrefersDark, setSystemPrefersDark] = React.useState<boolean>(
    readSystemPrefersDark,
  );
  const [preference, setPreferenceState] = React.useState<ThemePreference>(
    () => {
      const initial = readInitialThemePreference();
      if (typeof document !== "undefined") {
        applyThemeToDocument(resolveTheme(initial, readSystemPrefersDark()));
      }
      return initial;
    },
  );

  const lastLightRef = React.useRef<ThemeId>(
    (preference !== "system" && !THEME_PRESET_BY_ID[preference].isDark
      ? preference
      : readStoredThemeByGroup("light")) ?? DEFAULT_LIGHT_THEME,
  );
  const lastDarkRef = React.useRef<ThemeId>(
    (preference !== "system" && THEME_PRESET_BY_ID[preference].isDark
      ? preference
      : readStoredThemeByGroup("dark")) ?? DEFAULT_DARK_THEME,
  );

  React.useEffect(() => {
    if (
      typeof window === "undefined" ||
      typeof window.matchMedia !== "function"
    ) {
      return;
    }
    const media = window.matchMedia("(prefers-color-scheme: dark)");
    const onChange = (event: MediaQueryListEvent) => {
      setSystemPrefersDark(event.matches);
    };
    setSystemPrefersDark(media.matches);
    media.addEventListener("change", onChange);
    return () => media.removeEventListener("change", onChange);
  }, []);

  const preset = React.useMemo(
    () => resolveTheme(preference, systemPrefersDark),
    [preference, systemPrefersDark],
  );
  const systemPreset = React.useMemo(
    () => resolveTheme("system", systemPrefersDark),
    [systemPrefersDark],
  );

  React.useEffect(() => {
    if (preference !== "system") {
      if (preset.isDark) lastDarkRef.current = preset.id;
      else lastLightRef.current = preset.id;
    }
    applyThemeToDocument(preset);
    persistThemePreference(preference, preset);
  }, [preference, preset]);

  const setPreference = React.useCallback((next: ThemePreference) => {
    const normalized = normalizeThemePreference(next);
    if (normalized !== "system") {
      if (THEME_PRESET_BY_ID[normalized].isDark) {
        lastDarkRef.current = normalized;
      } else {
        lastLightRef.current = normalized;
      }
    }
    setPreferenceState(normalized);
  }, []);

  const toggleLightDark = React.useCallback(() => {
    setPreferenceState((prev) => {
      const currentDark = resolveTheme(prev, readSystemPrefersDark()).isDark;
      const next = toggleLightDarkPreference(prev, currentDark, {
        light: lastLightRef.current,
        dark: lastDarkRef.current,
      });
      if (THEME_PRESET_BY_ID[next].isDark) lastDarkRef.current = next;
      else lastLightRef.current = next;
      return next;
    });
  }, []);

  return {
    preference,
    preset,
    systemPreset,
    dark: preset.isDark,
    setPreference,
    toggleLightDark,
  };
}
