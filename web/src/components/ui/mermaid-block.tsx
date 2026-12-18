import * as React from "react";
import { AlertTriangle, Check, Code2, Copy, Eye, Loader2, Workflow } from "lucide-react";
import type { Mermaid, MermaidConfig } from "mermaid";
import { Badge } from "@/components/ui/badge";
import { SegmentedItem, SegmentedTrack } from "@/components/ui/segmented";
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

// Hex equivalents of Warm Alabaster (light) & Smoked Graphite (dark) tokens:
// Mermaid's khroma engine requires hex/rgb/hsl rather than oklch()/var().
const PALETTES = {
  light: {
    bg: "#ffffff", nodeBg: "#f4f3ef", nodeBorder: "#c9c6be", text: "#1d2028", textMuted: "#3e424d",
    secBg: "#eef4f6", secBorder: "#b9cdd4", clusterBg: "#faf9f6", clusterBorder: "#dedcd5",
    line: "#6a6f7c", actorLine: "#8e93a0", noteBg: "#f9f5e8", noteBorder: "#dfd1a7",
  },
  dark: {
    bg: "#1c1d21", nodeBg: "#26282e", nodeBorder: "#4a4e59", text: "#e7e6e1", textMuted: "#b9bcc6",
    secBg: "#212c30", secBorder: "#3f5d66", clusterBg: "#18191d", clusterBorder: "#353841",
    line: "#8b909d", actorLine: "#6c717e", noteBg: "#2d2a22", noteBorder: "#5b5036",
  },
} as const;

function buildThemeVariables(theme: MermaidTheme): Record<string, string | boolean> {
  const p = PALETTES[theme];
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

const FORBIDDEN_SVG_TAGS = new Set([
  "script", "foreignobject", "iframe", "object", "embed", "applet", "link",
  "meta", "base", "form", "input", "textarea", "select", "button",
  "noscript", "template", "audio", "video", "canvas",
]);
const FORBIDDEN_TAG_LIST = Array.from(FORBIDDEN_SVG_TAGS).join("|");
const FORBIDDEN_PAIRED_RE = new RegExp(`<(${FORBIDDEN_TAG_LIST})\\b[^>]*>[\\s\\S]*?<\\/\\1\\s*>`, "gi");
const FORBIDDEN_SELF_CLOSING_RE = new RegExp(`<(${FORBIDDEN_TAG_LIST})\\b[^>]*\\/?>`, "gi");
const EVENT_ATTR_RE = /\s+on[a-z]+\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)/gi;
const URL_ATTR_RE = /\s+(?:xlink:href|href|src|srcdoc|action|formaction|ping)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))/gi;
const STYLE_TAG_RE = /<style\b([^>]*)>([\s\S]*?)<\/style\s*>/gi;
const INLINE_STYLE_ATTR_RE = /\s+style\s*=\s*(?:"([^"]*)"|'([^']*)')/gi;
const SAFE_FRAGMENT_RE = /^#[A-Za-z0-9_.:-]+$/;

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

function sanitizeSvgString(rawSvg: string): string {
  const start = rawSvg.search(/<svg\b/i);
  const end = rawSvg.toLowerCase().lastIndexOf("</svg>");
  if (start < 0 || end < start) {
    throw new Error("Mermaid вернул некорректный SVG-документ");
  }

  let cleaned = rawSvg
    .slice(start, end + 6)
    .replace(FORBIDDEN_PAIRED_RE, "")
    .replace(FORBIDDEN_SELF_CLOSING_RE, "")
    .replace(EVENT_ATTR_RE, "")
    .replace(URL_ATTR_RE, (full, dq?: string, sq?: string, bare?: string) => {
      const value = (dq ?? sq ?? bare ?? "").trim();
      const attrMatch = /^\s+([a-z:]+)/i.exec(full);
      const attrName = attrMatch?.[1]?.toLowerCase() ?? "";
      if ((attrName === "href" || attrName === "xlink:href") && SAFE_FRAGMENT_RE.test(value)) {
        return ` ${attrMatch?.[1] ?? "href"}="${value}"`;
      }
      return "";
    })
    .replace(STYLE_TAG_RE, (_full, attrs: string, body: string) => `<style${attrs}>${sanitizeCssText(body)}</style>`)
    .replace(INLINE_STYLE_ATTR_RE, (_full, dq?: string, sq?: string) => {
      const safe = sanitizeCssText(dq ?? sq ?? "").replace(/"/g, "'");
      return safe.trim() ? ` style="${safe}"` : "";
    })
    .replace(/&nbsp;/gi, "&#160;");

  cleaned = cleaned.replace(/<svg\b([^>]*)>/i, (_match, attrs: string) => {
    let nextAttrs = attrs;
    if (!/\bxmlns\s*=/i.test(nextAttrs)) nextAttrs += ' xmlns="http://www.w3.org/2000/svg"';
    if (/\bxlink:/i.test(cleaned) && !/\bxmlns:xlink\s*=/i.test(nextAttrs)) {
      nextAttrs += ' xmlns:xlink="http://www.w3.org/1999/xlink"';
    }
    return `<svg${nextAttrs}>`;
  });
  return cleaned;
}

function sanitizeElementTree(el: Element) {
  const tag = el.localName.toLowerCase();
  if (FORBIDDEN_SVG_TAGS.has(tag)) {
    el.remove();
    return;
  }

  for (const attr of Array.from(el.attributes)) {
    const name = attr.name.toLowerCase();
    if (name.startsWith("on") || name === "src" || name === "srcdoc" || name === "action" || name === "formaction" || name === "ping") {
      el.removeAttribute(attr.name);
    } else if (name === "href" || name === "xlink:href") {
      if (!SAFE_FRAGMENT_RE.test(attr.value.trim())) el.removeAttribute(attr.name);
    } else if (name === "style") {
      const safe = sanitizeCssText(attr.value);
      if (safe.trim()) el.setAttribute(attr.name, safe);
      else el.removeAttribute(attr.name);
    }
  }

  if (tag === "style") {
    el.textContent = sanitizeCssText(el.textContent ?? "");
  }
  for (const child of Array.from(el.children)) {
    sanitizeElementTree(child);
  }
}

function sanitizeSvgDom(svgMarkup: string): string {
  if (typeof DOMParser === "undefined" || typeof XMLSerializer === "undefined") {
    return svgMarkup;
  }

  const parser = new DOMParser();
  let doc = parser.parseFromString(svgMarkup, "image/svg+xml");
  let svgRoot: Element | null = doc.querySelector("parsererror") ? null : doc.documentElement;
  if (!svgRoot || svgRoot.localName.toLowerCase() !== "svg") {
    doc = parser.parseFromString(svgMarkup, "text/html");
    svgRoot = doc.querySelector("svg");
  }
  if (!svgRoot || svgRoot.localName.toLowerCase() !== "svg") {
    throw new Error("Не удалось безопасно разобрать SVG-диаграмму");
  }

  sanitizeElementTree(svgRoot);
  return new XMLSerializer().serializeToString(svgRoot);
}

export function sanitizeMermaidSvg(rawSvg: string): string {
  return sanitizeSvgDom(sanitizeSvgString(rawSvg));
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
): Promise<string> {
  const trimmed = code.trim();
  if (!trimmed) throw new Error("Пустой блок Mermaid");

  const cacheKey = `${theme}\0${trimmed}`;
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
  if (err instanceof Error && err.message.trim()) {
    return err.message.trim().split("\n")[0] ?? "Синтаксическая ошибка Mermaid";
  }
  if (typeof err === "string" && err.trim()) {
    return err.trim().split("\n")[0] ?? "Синтаксическая ошибка Mermaid";
  }
  return "Синтаксическая ошибка Mermaid";
}

function useDocumentTheme(forcedTheme?: MermaidTheme): MermaidTheme {
  const [theme, setTheme] = React.useState<MermaidTheme>(() => {
    if (forcedTheme) return forcedTheme;
    if (typeof document === "undefined") return "light";
    return document.documentElement.classList.contains("dark") ? "dark" : "light";
  });

  React.useEffect(() => {
    if (forcedTheme) {
      setTheme(forcedTheme);
      return;
    }
    if (typeof document === "undefined") return;
    const sync = () => {
      setTheme(document.documentElement.classList.contains("dark") ? "dark" : "light");
    };
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(document.documentElement, { attributes: true, attributeFilter: ["class"] });
    return () => observer.disconnect();
  }, [forcedTheme]);

  return theme;
}

function useCopySource(source: string) {
  const [copied, setCopied] = React.useState(false);
  const timerRef = React.useRef<number | null>(null);

  React.useEffect(() => () => {
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
  }, []);

  const copy = React.useCallback((e: React.MouseEvent<HTMLButtonElement>) => {
    e.stopPropagation();
    e.preventDefault();
    navigator.clipboard?.writeText(source);
    setCopied(true);
    if (timerRef.current !== null) window.clearTimeout(timerRef.current);
    timerRef.current = window.setTimeout(() => {
      setCopied(false);
      timerRef.current = null;
    }, 1400);
  }, [source]);

  return { copied, copy };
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

function MermaidBlockHeader({
  status,
  view,
  onChangeView,
  copied,
  onCopy,
}: {
  status: MermaidRenderStatus;
  view: MermaidViewMode;
  onChangeView: (view: MermaidViewMode) => void;
  copied: boolean;
  onCopy: (e: React.MouseEvent<HTMLButtonElement>) => void;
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

function MermaidBlockBody({
  view,
  status,
  svg,
  error,
  normalizedCode,
  onMountError,
}: {
  view: MermaidViewMode;
  status: MermaidRenderStatus;
  svg: string | null;
  error: string | null;
  normalizedCode: string;
  onMountError: (message: string) => void;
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
  const theme = useDocumentTheme(forcedTheme);
  const { copied, copy } = useCopySource(normalizedCode);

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

    renderMermaidToSafeSvg(trimmed, theme, loader)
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
  }, [normalizedCode, theme, loader, initialSvg, forcedTheme]);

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
        onCopy={copy}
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
