import * as React from "react";
import DOMPurify, { type DOMPurify as DOMPurifyInstance, type WindowLike } from "dompurify";
import { AlertTriangle, Check, Code2, Copy, Eye, Loader2, Workflow } from "lucide-react";
import type { Mermaid, MermaidConfig } from "mermaid";
import { Badge } from "@/components/ui/badge";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
import { useClipboard } from "@/components/ui/use-clipboard";
import { cn } from "@/lib/cn";

export type MermaidTheme = "light" | "dark";
export type MermaidViewMode = "diagram" | "code";
export type MermaidRenderStatus = "loading" | "ready" | "error";

export interface MermaidRuntime {
  initialize: (config: MermaidConfig) => void;
  render: (id: string, text: string) => Promise<{ svg: string }>;
}

export type MermaidLoader = () => Promise<MermaidRuntime>;

const MERMAID_FONT_STACK = 'Inter, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif';
const MERMAID_SECURE_KEYS = [
  "secure", "securityLevel", "startOnLoad", "maxTextSize", "htmlLabels", "suppressErrorRendering",
];

type MermaidPaletteKey =
  | "bg" | "nodeBg" | "nodeBorder" | "text" | "textMuted"
  | "secBg" | "secBorder" | "clusterBg" | "clusterBorder"
  | "line" | "actorLine" | "noteBg" | "noteBorder";

const TOKEN_VAR_MAP: Record<MermaidPaletteKey, string> = {
  bg: "--surface",
  nodeBg: "--surface-subtle",
  nodeBorder: "--border-strong",
  text: "--foreground",
  textMuted: "--foreground-secondary",
  secBg: "--c4-bg",
  secBorder: "--c4-border",
  clusterBg: "--canvas",
  clusterBorder: "--border",
  line: "--muted-foreground",
  actorLine: "--border-strong",
  noteBg: "--warning-bg",
  noteBorder: "--warning-border",
};

// Canonical OKLCH fallbacks matching globals.css when computed CSS tokens are unavailable (SSR/jsdom).
const FALLBACK_OKLCH: Record<MermaidTheme, Record<MermaidPaletteKey, string>> = {
  light: {
    bg: "oklch(1 0 0)", nodeBg: "oklch(0.948 0.004 85)", nodeBorder: "oklch(0.805 0.008 85)",
    text: "oklch(0.165 0.008 260)", textMuted: "oklch(0.34 0.009 260)",
    secBg: "oklch(0.958 0.016 215)", secBorder: "oklch(0.858 0.036 215)",
    clusterBg: "oklch(0.968 0.003 85)", clusterBorder: "oklch(0.888 0.005 85)",
    line: "oklch(0.47 0.01 260)", actorLine: "oklch(0.62 0.01 260)",
    noteBg: "oklch(0.966 0.034 82)", noteBorder: "oklch(0.868 0.074 78)",
  },
  dark: {
    bg: "oklch(0.192 0.007 260)", nodeBg: "oklch(0.232 0.008 260)", nodeBorder: "oklch(0.40 0.01 260)",
    text: "oklch(0.945 0.005 85)", textMuted: "oklch(0.815 0.008 255)",
    secBg: "oklch(0.26 0.02 210)", secBorder: "oklch(0.44 0.045 210)",
    clusterBg: "oklch(0.145 0.006 260)", clusterBorder: "oklch(0.30 0.009 260)",
    line: "oklch(0.675 0.010 255)", actorLine: "oklch(0.54 0.01 255)",
    noteBg: "oklch(0.28 0.025 78)", noteBorder: "oklch(0.46 0.05 76)",
  },
};

function linearToSrgbByte(c: number): number {
  const clamped = Math.max(0, Math.min(1, c));
  const srgb = clamped <= 0.0031308 ? 12.92 * clamped : 1.055 * clamped ** (1 / 2.4) - 0.055;
  return Math.round(Math.max(0, Math.min(1, srgb)) * 255);
}

function parseOklchToRgb(source: string): { r: number; g: number; b: number; alpha: number } | null {
  const match = /oklch\(\s*([\d.]+%?)\s+([\d.]+)\s+([\d.]+)(?:\s*\/\s*([\d.]+%?))?\s*\)/i.exec(source);
  if (!match) return null;
  const l = match[1].endsWith("%") ? Number.parseFloat(match[1]) / 100 : Number.parseFloat(match[1]);
  const c = Number.parseFloat(match[2]);
  const hRad = (Number.parseFloat(match[3]) * Math.PI) / 180;
  const a = c * Math.cos(hRad);
  const b = c * Math.sin(hRad);
  const l_ = (l + 0.3963377774 * a + 0.2158037573 * b) ** 3;
  const m_ = (l - 0.1055613458 * a - 0.0638541728 * b) ** 3;
  const s_ = (l - 0.0894841775 * a - 1.291485548 * b) ** 3;
  const alphaRaw = match[4];
  const alpha = alphaRaw
    ? Math.max(0, Math.min(1, alphaRaw.endsWith("%") ? Number.parseFloat(alphaRaw) / 100 : Number.parseFloat(alphaRaw)))
    : 1;
  return {
    r: linearToSrgbByte(+4.0767416621 * l_ - 3.3077115913 * m_ + 0.2309699292 * s_),
    g: linearToSrgbByte(-1.2684380046 * l_ + 2.6097574011 * m_ - 0.3413193965 * s_),
    b: linearToSrgbByte(-0.0041960863 * l_ - 0.7034186147 * m_ + 1.707614701 * s_),
    alpha,
  };
}

function cssColorToMermaidRgb(
  raw: string,
  fallbackOklch: string,
  surfaceRgb?: { r: number; g: number; b: number },
): string {
  const trimmed = raw.trim();
  if (/^rgba?\(/i.test(trimmed) || /^hsla?\(/i.test(trimmed)) return trimmed;
  const parsed = parseOklchToRgb(trimmed.startsWith("oklch(") ? trimmed : fallbackOklch) ?? parseOklchToRgb(fallbackOklch);
  if (!parsed) return "rgb(128, 128, 128)";
  if (parsed.alpha < 1 && surfaceRgb) {
    const a = parsed.alpha;
    return `rgb(${Math.round(parsed.r * a + surfaceRgb.r * (1 - a))}, ${Math.round(parsed.g * a + surfaceRgb.g * (1 - a))}, ${Math.round(parsed.b * a + surfaceRgb.b * (1 - a))})`;
  }
  return `rgb(${parsed.r}, ${parsed.g}, ${parsed.b})`;
}

function resolveMermaidPalette(theme: MermaidTheme): Record<MermaidPaletteKey, string> {
  const fallbacks = FALLBACK_OKLCH[theme];
  const computed =
    typeof document !== "undefined" && typeof window !== "undefined" && typeof window.getComputedStyle === "function"
      ? window.getComputedStyle(document.documentElement)
      : null;
  const isDomMatchingTheme =
    computed !== null && document.documentElement.classList.contains("dark") === (theme === "dark");
  const rawBg = isDomMatchingTheme ? computed.getPropertyValue(TOKEN_VAR_MAP.bg).trim() : "";
  const surfaceRgb = parseOklchToRgb(rawBg.startsWith("oklch(") ? rawBg : fallbacks.bg) ?? undefined;
  const out = {} as Record<MermaidPaletteKey, string>;
  for (const key of Object.keys(TOKEN_VAR_MAP) as MermaidPaletteKey[]) {
    const raw = isDomMatchingTheme ? computed.getPropertyValue(TOKEN_VAR_MAP[key]) : "";
    out[key] = cssColorToMermaidRgb(raw, fallbacks[key], surfaceRgb);
  }
  return out;
}

function buildThemeVariables(theme: MermaidTheme): Record<string, string | boolean> {
  const p = resolveMermaidPalette(theme);
  return {
    darkMode: theme === "dark",
    fontFamily: MERMAID_FONT_STACK,
    fontSize: "13px",
    background: p.bg, primaryColor: p.nodeBg, primaryTextColor: p.text, primaryBorderColor: p.nodeBorder,
    secondaryColor: p.secBg, secondaryTextColor: p.text, secondaryBorderColor: p.secBorder,
    tertiaryColor: p.clusterBg, tertiaryTextColor: p.textMuted, tertiaryBorderColor: p.clusterBorder,
    lineColor: p.line, textColor: p.text, mainBkg: p.nodeBg, nodeBorder: p.nodeBorder,
    clusterBkg: p.clusterBg, clusterBorder: p.clusterBorder, titleColor: p.text, edgeLabelBackground: p.bg,
    actorBkg: p.nodeBg, actorBorder: p.nodeBorder, actorTextColor: p.text, actorLineColor: p.actorLine,
    signalColor: p.textMuted, signalTextColor: p.text, labelBoxBkgColor: p.clusterBg,
    labelBoxBorderColor: p.clusterBorder, labelTextColor: p.text, loopTextColor: p.textMuted,
    noteBkgColor: p.noteBg, noteBorderColor: p.noteBorder, noteTextColor: p.text,
  };
}

const SAFE_FRAGMENT_RE = /^#[A-Za-z0-9_.:-]+$/;
const SVG_FORBID_TAGS = ["foreignobject", "script", "iframe", "object", "embed"];
const SVG_FORBID_ATTRS = ["src", "srcdoc", "action", "formaction", "ping"];
const svgPurifiers = new WeakMap<object, DOMPurifyInstance>();

const MAX_CACHE_ENTRIES = 64;
const renderedSvgCache = new Map<string, string>();
let mermaidModulePromise: Promise<MermaidRuntime> | null = null;
let renderQueue: Promise<unknown> = Promise.resolve();
let renderSeq = 0;

export function buildMermaidConfig(theme: MermaidTheme): MermaidConfig {
  return {
    startOnLoad: false,
    securityLevel: "strict",
    htmlLabels: false,
    suppressErrorRendering: true,
    secure: [...MERMAID_SECURE_KEYS],
    fontFamily: MERMAID_FONT_STACK,
    theme: "base",
    themeVariables: buildThemeVariables(theme),
    flowchart: { htmlLabels: false, useMaxWidth: true },
    sequence: { useMaxWidth: true },
  };
}

export function sanitizeCssText(css: string): string {
  return css
    .replace(/@import\b[^;]*;?/gi, "")
    .replace(/expression\s*\([^)]*\)/gi, "")
    .replace(/-moz-binding\s*:[^;"]*;?/gi, "")
    .replace(/behavior\s*:[^;"]*;?/gi, "")
    .replace(/url\s*\(\s*(['"]?)([^)'"]*)\1\s*\)/gi, (_full, _q: string, target: string) => {
      const trimmed = target.trim();
      return SAFE_FRAGMENT_RE.test(trimmed) ? `url(${trimmed})` : "none";
    });
}

function getSvgPurifier(): { purify: DOMPurifyInstance; serializer: typeof XMLSerializer } {
  if (typeof window === "undefined") {
    throw new Error("Не удалось безопасно разобрать SVG-диаграмму");
  }
  const win = window as unknown as WindowLike & { XMLSerializer?: typeof XMLSerializer };
  let purify = svgPurifiers.get(win);
  if (!purify) {
    purify = DOMPurify(win);
    if (!purify.isSupported) {
      throw new Error("Не удалось безопасно разобрать SVG-диаграмму");
    }
    purify.addHook("uponSanitizeElement", (node, data) => {
      if (data.tagName === "style" && node.textContent) {
        node.textContent = sanitizeCssText(node.textContent);
      }
    });
    purify.addHook("uponSanitizeAttribute", (_node, data) => {
      const name = data.attrName.toLowerCase();
      if (name === "style") {
        const safe = sanitizeCssText(data.attrValue);
        if (safe.trim()) data.attrValue = safe;
        else data.keepAttr = false;
      } else if (name === "href" || name === "xlink:href") {
        if (!SAFE_FRAGMENT_RE.test(data.attrValue.trim())) data.keepAttr = false;
      }
    });
    svgPurifiers.set(win, purify);
  }
  const serializer = win.XMLSerializer ?? XMLSerializer;
  return { purify, serializer };
}

export function sanitizeMermaidSvg(rawSvg: string): string {
  const start = rawSvg.search(/<svg\b/i);
  const end = rawSvg.toLowerCase().lastIndexOf("</svg>");
  if (start < 0 || end < start) {
    throw new Error("Mermaid вернул некорректный SVG-документ");
  }

  const { purify, serializer } = getSvgPurifier();
  const body = purify.sanitize(rawSvg.slice(start, end + 6), {
    USE_PROFILES: { svg: true, svgFilters: true },
    ADD_TAGS: ["style", "use"],
    ADD_ATTR: ["xmlns", "xmlns:xlink", "xlink:href"],
    FORBID_TAGS: SVG_FORBID_TAGS,
    FORBID_CONTENTS: SVG_FORBID_TAGS,
    FORBID_ATTR: SVG_FORBID_ATTRS,
    RETURN_DOM: true,
  });
  const svgRoot = body?.querySelector("svg");
  if (!svgRoot || svgRoot.localName.toLowerCase() !== "svg") {
    throw new Error("Не удалось безопасно разобрать SVG-диаграмму");
  }
  if (svgRoot.outerHTML.includes("xlink:") && !svgRoot.getAttribute("xmlns:xlink")) {
    svgRoot.setAttributeNS("http://www.w3.org/2000/xmlns/", "xmlns:xlink", "http://www.w3.org/1999/xlink");
  }
  const serialized = new serializer().serializeToString(svgRoot).replace(/\u00A0|&nbsp;/gi, "&#160;");
  return /\bxmlns\s*=/i.test(serialized.slice(0, serialized.indexOf(">") + 1))
    ? serialized
    : serialized.replace(/<svg\b/i, '<svg xmlns="http://www.w3.org/2000/svg"');
}

export function defaultMermaidLoader(): Promise<MermaidRuntime> {
  if (!mermaidModulePromise) {
    mermaidModulePromise = import("mermaid").then((mod: { default: Mermaid }) => mod.default);
  }
  return mermaidModulePromise;
}

function enqueueRender<T>(task: () => Promise<T>): Promise<T> {
  const next = renderQueue.then(task, task);
  renderQueue = next.catch(() => undefined);
  return next;
}

function cacheRenderedSvg(key: string, svg: string) {
  if (renderedSvgCache.size >= MAX_CACHE_ENTRIES) {
    const oldest = renderedSvgCache.keys().next().value;
    if (oldest !== undefined) renderedSvgCache.delete(oldest);
  }
  renderedSvgCache.set(key, svg);
}

export function clearMermaidCache() {
  renderedSvgCache.clear();
}

export async function renderMermaidToSafeSvg(
  code: string,
  theme: MermaidTheme,
  loader: MermaidLoader = defaultMermaidLoader,
  themeKey?: string,
): Promise<string> {
  const trimmed = code.trim();
  if (!trimmed) throw new Error("Пустой блок Mermaid");

  const resolvedKey = themeKey ?? (typeof document !== "undefined"
    ? `${theme}:${document.documentElement.getAttribute("data-theme") ?? ""}`
    : theme);
  const cacheKey = `${resolvedKey}\0${trimmed}`;
  const cached = loader === defaultMermaidLoader ? renderedSvgCache.get(cacheKey) : undefined;
  if (cached) return cached;

  const svg = await enqueueRender(async () => {
    const mermaid = await loader();
    mermaid.initialize(buildMermaidConfig(theme));
    const renderId = `vrn-mermaid-${++renderSeq}`;
    try {
      const { svg: rawSvg } = await mermaid.render(renderId, trimmed);
      return sanitizeMermaidSvg(rawSvg);
    } finally {
      if (typeof document !== "undefined") {
        document.getElementById(`d${renderId}`)?.remove();
      }
    }
  });

  if (loader === defaultMermaidLoader) cacheRenderedSvg(cacheKey, svg);
  return svg;
}

function formatMermaidError(err: unknown): string {
  const msg = err instanceof Error ? err.message : typeof err === "string" ? err : "";
  return msg.trim().split("\n")[0] || "Синтаксическая ошибка Mermaid";
}

function readDocumentThemeState(forcedTheme?: MermaidTheme): { mode: MermaidTheme; key: string } {
  if (forcedTheme) return { mode: forcedTheme, key: forcedTheme };
  if (typeof document === "undefined") return { mode: "light", key: "light" };
  const mode: MermaidTheme = document.documentElement.classList.contains("dark") ? "dark" : "light";
  const themeId = document.documentElement.getAttribute("data-theme") || mode;
  return { mode, key: `${mode}:${themeId}` };
}

function useDocumentTheme(forcedTheme?: MermaidTheme): { mode: MermaidTheme; key: string } {
  const [state, setState] = React.useState(() => readDocumentThemeState(forcedTheme));

  React.useEffect(() => {
    const sync = () => {
      const next = readDocumentThemeState(forcedTheme);
      setState((prev) => (prev.mode === next.mode && prev.key === next.key ? prev : next));
    };
    sync();
    if (forcedTheme || typeof document === "undefined") return;
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class", "data-theme"] });
    return () => observer.disconnect();
  }, [forcedTheme]);

  return state;
}

function MermaidSvgCanvas({ svg, onMountError }: { svg: string; onMountError: (message: string) => void }) {
  const hostRef = React.useRef<HTMLDivElement | null>(null);

  React.useEffect(() => {
    const host = hostRef.current;
    if (!host || typeof DOMParser === "undefined") return;

    const parsed = new DOMParser().parseFromString(svg, "image/svg+xml");
    const root = parsed.documentElement;
    if (!root || root.localName.toLowerCase() !== "svg" || parsed.querySelector("parsererror")) {
      host.replaceChildren();
      onMountError("Не удалось безопасно встроить SVG-диаграмму");
      return;
    }

    host.replaceChildren(document.importNode(root, true));
    return () => host.replaceChildren();
  }, [svg, onMountError]);

  return (
    <div
      ref={hostRef}
      data-slot="mermaid-svg"
      className="min-w-0 max-w-full overflow-x-auto bg-surface p-3.5 [&_svg]:mx-auto [&_svg]:block [&_svg]:h-auto [&_svg]:max-w-full"
    />
  );
}

function MermaidBlockHeader({ status, view, onChangeView, copied, onCopy }: {
  status: MermaidRenderStatus; view: MermaidViewMode; onChangeView: (view: MermaidViewMode) => void;
  copied: boolean; onCopy: (e: React.MouseEvent<HTMLButtonElement>) => void;
}) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-border-subtle bg-surface-subtle/55 px-3 py-1.5">
      <div className="flex min-w-0 items-center gap-2">
        <span className="inline-flex items-center gap-1.5 font-mono text-[11px] font-medium uppercase tracking-[0.05em] text-muted-foreground">
          <Workflow className="size-3.5 shrink-0 text-c4-fg" />
          <span>Mermaid</span>
        </span>
        {status === "error" && (
          <Badge variant="danger" className="h-5 px-1.5 text-[10px]">
            Ошибка синтаксиса
          </Badge>
        )}
      </div>

      <div className="flex flex-wrap items-center gap-1.5">
        <SegmentedTrack role="group" aria-label="Режим отображения Mermaid">
          <SegmentedItem
            active={view === "diagram"}
            aria-pressed={view === "diagram"}
            data-mermaid-toggle="diagram"
            onClick={() => onChangeView("diagram")}
          >
            <Eye className="size-3" />
            <span>Диаграмма</span>
          </SegmentedItem>
          <SegmentedItem
            active={view === "code"}
            aria-pressed={view === "code"}
            data-mermaid-toggle="code"
            onClick={() => onChangeView("code")}
          >
            <Code2 className="size-3" />
            <span>Код</span>
          </SegmentedItem>
        </SegmentedTrack>

        <button
          type="button"
          onClick={onCopy}
          data-mermaid-copy="true"
          aria-label={copied ? "Код диаграммы скопирован" : "Скопировать код диаграммы"}
          title={copied ? "Скопировано" : "Скопировать код"}
          className={cn(
            "inline-flex h-7 items-center gap-1 rounded-lg border px-2 text-[11px] font-medium cursor-pointer outline-none",
            "transition-[background-color,border-color,color] duration-150 focus-visible:ring-2 focus-visible:ring-[var(--ring)]",
            copied
              ? "border-success-border bg-success-bg text-success-fg"
              : "border-border-subtle bg-surface text-muted-foreground hover:border-border-strong hover:bg-surface-hover hover:text-foreground",
          )}
        >
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
          <span>{copied ? "Скопировано" : "Копировать"}</span>
        </button>
      </div>
    </div>
  );
}

function MermaidBlockBody({ view, status, svg, error, normalizedCode, onMountError }: {
  view: MermaidViewMode; status: MermaidRenderStatus; svg: string | null;
  error: string | null; normalizedCode: string; onMountError: (message: string) => void;
}) {
  if (view === "code") {
    return (
      <div className="bg-surface-subtle/30 p-3" data-slot="mermaid-code">
        <pre className="m-0 overflow-x-auto rounded-lg border border-border-subtle bg-surface p-3 text-[12px] leading-relaxed text-foreground">
          <code>{normalizedCode}</code>
        </pre>
      </div>
    );
  }
  if (status === "error") {
    return (
      <div data-slot="mermaid-fallback" className="space-y-2.5 bg-danger-bg/20 p-3">
        <div className="flex items-start gap-2 text-[12px] leading-snug text-danger-fg">
          <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
          <div className="min-w-0 space-y-0.5">
            <p className="font-medium">Не удалось отрисовать диаграмму Mermaid</p>
            {error && (
              <p className="font-mono text-[11px] text-danger-fg/90 [overflow-wrap:anywhere]">{error}</p>
            )}
          </div>
        </div>
        <pre className="m-0 overflow-x-auto rounded-lg border border-danger-border/60 bg-surface p-3 text-[12px] leading-relaxed text-foreground">
          <code>{normalizedCode}</code>
        </pre>
      </div>
    );
  }
  if (status === "ready" && svg) {
    return <MermaidSvgCanvas svg={svg} onMountError={onMountError} />;
  }
  return (
    <div
      data-slot="mermaid-loading"
      className="flex min-h-[96px] items-center justify-center gap-2 bg-surface p-4 text-[12px] text-muted-foreground"
    >
      <Loader2 className="size-3.5 animate-spin" />
      <span>Рендер диаграммы…</span>
    </div>
  );
}

export interface MermaidBlockProps {
  code: string;
  className?: string;
  initialView?: MermaidViewMode;
  initialStatus?: MermaidRenderStatus;
  initialError?: string | null;
  initialSvg?: string | null;
  theme?: MermaidTheme;
  loader?: MermaidLoader;
}

export const MermaidBlock = React.memo(function MermaidBlock({
  code,
  className,
  initialView = "diagram",
  initialStatus,
  initialError = null,
  initialSvg = null,
  theme: forcedTheme,
  loader = defaultMermaidLoader,
}: MermaidBlockProps) {
  const normalizedCode = React.useMemo(() => code.replace(/\n$/, ""), [code]);
  const { mode: theme, key: themeKey } = useDocumentTheme(forcedTheme);
  const { copied, copy } = useClipboard(normalizedCode);

  const [view, setView] = React.useState<MermaidViewMode>(initialView);
  const [status, setStatus] = React.useState<MermaidRenderStatus>(() => {
    if (initialStatus) return initialStatus;
    if (initialError) return "error";
    if (initialSvg) return "ready";
    return normalizedCode.trim() ? "loading" : "error";
  });
  const [svg, setSvg] = React.useState<string | null>(initialSvg);
  const [error, setError] = React.useState<string | null>(
    initialError ?? (normalizedCode.trim() ? null : "Пустой блок Mermaid"),
  );

  React.useEffect(() => {
    if (initialSvg && forcedTheme) return;
    const trimmed = normalizedCode.trim();
    if (!trimmed) {
      setStatus("error");
      setError("Пустой блок Mermaid");
      setSvg(null);
      return;
    }

    let cancelled = false;
    setStatus("loading");
    setError(null);

    renderMermaidToSafeSvg(trimmed, theme, loader, themeKey)
      .then((rendered) => {
        if (cancelled) return;
        setSvg(rendered);
        setStatus("ready");
      })
      .catch((err: unknown) => {
        if (cancelled) return;
        setSvg(null);
        setError(formatMermaidError(err));
        setStatus("error");
      });

    return () => {
      cancelled = true;
    };
  }, [normalizedCode, theme, themeKey, loader, initialSvg, forcedTheme]);

  const handleMountError = React.useCallback((message: string) => {
    setSvg(null);
    setError(message);
    setStatus("error");
  }, []);

  return (
    <div
      data-slot="mermaid-block"
      data-mermaid-state={status}
      data-mermaid-view={view}
      data-mermaid-theme={theme}
      className={cn(
        "my-2.5 min-w-0 max-w-full overflow-hidden rounded-xl border border-border-subtle bg-surface",
        className,
      )}
    >
      <MermaidBlockHeader
        status={status}
        view={view}
        onChangeView={setView}
        copied={copied}
        onCopy={(event) => {
          event.stopPropagation();
          event.preventDefault();
          void copy();
        }}
      />
      <MermaidBlockBody
        view={view}
        status={status}
        svg={svg}
        error={error}
        normalizedCode={normalizedCode}
        onMountError={handleMountError}
      />
    </div>
  );
});
