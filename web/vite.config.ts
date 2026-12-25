import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import type { WarningHandlerWithDefault } from "rollup";
import { defineConfig, type Plugin, type ProxyOptions } from "vite";

function readDevOperatorToken(): string {
  const home = os.homedir();
  const dataDir = process.env.VRN_DATA_DIR?.trim();
  const candidates = [
    dataDir && path.join(dataDir, "operator.token"),
    path.join(home, ".vernier", "operator.token"),
    path.join(home, ".vernier-demo", "operator.token"),
  ].filter(Boolean) as string[];
  for (const file of candidates) {
    try {
      const tok = fs.readFileSync(file, "utf8").trim();
      if (tok.length >= 32) return tok;
    } catch {
      // ignore missing token file in demo/dev setups
    }
  }
  return "";
}

function resolveViteCacheDir(): string {
  const explicit = process.env.VITE_CACHE_DIR?.trim();
  if (explicit) return explicit;
  const nmPath = path.resolve(__dirname, "node_modules");
  try {
    if (fs.lstatSync(nmPath).isSymbolicLink()) {
      const hash = crypto.createHash("sha256").update(__dirname).digest("hex").slice(0, 12);
      return path.join(os.tmpdir(), `vernier-vite-cache-${hash}`);
    }
  } catch {
    // ignore missing node_modules
  }
  return path.resolve(__dirname, "node_modules/.vite");
}

const REACT_PACKAGES = new Set(["react", "react-dom", "scheduler"]);
const TANSTACK_PACKAGES = new Set([
  "@tanstack/react-query",
  "@tanstack/query-core",
  "@tanstack/react-virtual",
  "@tanstack/virtual-core",
]);
const BASE_UI_PACKAGES = new Set([
  "@base-ui/react",
  "@base-ui/utils",
  "@floating-ui/react",
  "@floating-ui/react-dom",
  "@floating-ui/dom",
  "@floating-ui/core",
  "@floating-ui/utils",
  "sonner",
  "zustand",
  "use-sync-external-store",
]);
const MOTION_PACKAGES = new Set(["motion", "motion-dom", "motion-utils", "framer-motion"]);
const DIFF_VIEW_PACKAGES = new Set([
  "@git-diff-view/react",
  "@git-diff-view/core",
  "fast-diff",
  "reactivity-store",
]);
const MARKDOWN_EXACT_PACKAGES = new Set(["react-markdown", "unified", "vfile"]);
const MARKDOWN_PREFIXES = ["remark-", "rehype-", "mdast-", "micromark", "hast-", "unist-", "vfile-"];

export function resolveManualChunk(id: string): string | undefined {
  const normalized = id.replace(/\\/g, "/");
  const nmMarker = "/node_modules/";
  const nmIndex = normalized.lastIndexOf(nmMarker);
  if (nmIndex === -1) return undefined;
  const pkgPath = normalized.slice(nmIndex + nmMarker.length);
  const parts = pkgPath.split("/");
  const pkg = parts[0]?.startsWith("@") ? `${parts[0]}/${parts[1] ?? ""}` : (parts[0] ?? "");
  if (REACT_PACKAGES.has(pkg)) return "vendor-react";
  if (TANSTACK_PACKAGES.has(pkg)) return "vendor-tanstack";
  if (BASE_UI_PACKAGES.has(pkg)) return "vendor-base-ui";
  if (MOTION_PACKAGES.has(pkg)) return "vendor-motion";
  if (DIFF_VIEW_PACKAGES.has(pkg)) return "vendor-diff-view";
  if (pkg === "lucide-react") return "vendor-icons";
  if (pkg === "zod") return "vendor-zod";
  if (pkg === "tailwind-merge") return "vendor-tailwind-merge";
  // Keep the grammars behind the existing per-language dynamic imports.
  if (pkg === "lowlight" || (pkg === "highlight.js" && parts[2] !== "languages")) {
    return "vendor-highlight";
  }
  if (MARKDOWN_EXACT_PACKAGES.has(pkg) || MARKDOWN_PREFIXES.some((prefix) => pkg.startsWith(prefix))) {
    return "vendor-markdown";
  }
  return undefined;
}

export const LAZY_LOWLIGHT_VIRTUAL_ID = "\0vernier:lazy-git-diff-lowlight";

export function createLazyLowlightPlugin(): Plugin {
  const helpersPath = path
    .resolve(__dirname, "./src/components/ui/code-diff-helpers.tsx")
    .replace(/\\/g, "/");
  return {
    name: "vernier-lazy-git-diff-lowlight",
    enforce: "pre",
    resolveId(source) {
      if (source === "@git-diff-view/lowlight") return LAZY_LOWLIGHT_VIRTUAL_ID;
      return null;
    },
    load(id) {
      if (id !== LAZY_LOWLIGHT_VIRTUAL_ID) return null;
      return [
        `import { diffViewHighlighter, processDiffAST } from ${JSON.stringify(helpersPath)};`,
        "export const highlighter = diffViewHighlighter;",
        "export const processAST = processDiffAST;",
        'export function _getAST() { return { type: "root", children: [] }; }',
        'export const versions = "0.1.8";',
      ].join("\n");
    },
  };
}

export const onBuildWarning: WarningHandlerWithDefault = (warning, warn) => {
  const moduleId = (warning.id ?? warning.loc?.file ?? "").replace(/\\/g, "/");
  if (warning.code === "INVALID_ANNOTATION" && /(?:^|\/)node_modules\/zod\//.test(moduleId)) return;
  warn(warning);
};

export function createDeskProxy(
  rawPort: string | undefined,
  readToken: () => string = readDevOperatorToken,
): Record<string, ProxyOptions> {
  const value = rawPort?.trim() || "8791";
  const port = Number(value);
  if (!/^\d+$/.test(value) || port < 1 || port > 65535) {
    throw new Error("VRN_PORT must be an integer between 1 and 65535");
  }

  const host = `127.0.0.1:${port}`;
  const target = `http://${host}`;
  const options: ProxyOptions = {
    target,
    changeOrigin: true,
    configure: (proxy) => {
      proxy.on("proxyReq", (request) => {
        request.setHeader("host", host);
        request.setHeader("origin", target);
        request.setHeader("sec-fetch-site", "same-origin");
        if (!request.getHeader("authorization")) {
          const token = readToken();
          if (token) request.setHeader("authorization", `Bearer ${token}`);
        }
      });
    },
  };
  return { "/api": options, "/files": options };
}

export default defineConfig(({ command }) => ({
  cacheDir: resolveViteCacheDir(),
  plugins: [createLazyLowlightPlugin(), react(), tailwindcss()],
  optimizeDeps: {
    exclude: ["@git-diff-view/lowlight"],
  },
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    outDir: path.resolve(__dirname, "../internal/desk/ui/dist"),
    emptyOutDir: true,
    assetsDir: "assets",
    // Mermaid core, the Cynefin diagram, and the ELK layout exceed Vite's 500 kB
    // threshold. The diagram renderer loads them on demand, so keep the size warning enabled.
    rollupOptions: {
      onwarn: onBuildWarning,
      output: {
        entryFileNames: "app.js",
        chunkFileNames: "assets/[name]-[hash].js",
        manualChunks: resolveManualChunk,
        assetFileNames: (info) =>
          info.name && info.name.endsWith(".css") ? "style.css" : "assets/[name]-[hash][extname]",
      },
    },
  },
  server: {
    port: 5179,
    strictPort: false,
    proxy: command === "serve" ? createDeskProxy(process.env.VRN_PORT) : undefined,
  },
}));
