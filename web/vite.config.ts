import crypto from "node:crypto";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import tailwindcss from "@tailwindcss/vite";
import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

const DESK_TARGET = "http://127.0.0.1:8791";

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
  "cmdk",
  "sonner",
  "zustand",
  "use-sync-external-store",
]);
const MOTION_PACKAGES = new Set(["motion", "motion-dom", "motion-utils", "framer-motion"]);
const MARKDOWN_EXACT_PACKAGES = new Set(["react-markdown", "unified", "vfile"]);
const MARKDOWN_PREFIXES = ["remark-", "rehype-", "mdast-", "micromark", "hast-", "unist-", "vfile-"];

export function resolveManualChunk(id: string): string | undefined {
  const normalized = id.replace(/\\/g, "/");
  if (normalized.includes("/src/lib/i18n/locales/")) {
    return "vendor-locales";
  }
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
  if (pkg === "lucide-react") return "vendor-icons";
  if (MARKDOWN_EXACT_PACKAGES.has(pkg) || MARKDOWN_PREFIXES.some((prefix) => pkg.startsWith(prefix))) {
    return "vendor-markdown";
  }
  return undefined;
}

export default defineConfig({
  cacheDir: resolveViteCacheDir(),
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    outDir: path.resolve(__dirname, "../internal/desk/ui/dist"),
    emptyOutDir: true,
    assetsDir: "assets",
    rollupOptions: {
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
    proxy: {
      "/api": {
        target: DESK_TARGET,
        changeOrigin: true,
        configure: (proxy) => {
          proxy.on("proxyReq", (proxyReq) => {
            proxyReq.setHeader("host", "127.0.0.1:8791");
            proxyReq.setHeader("origin", DESK_TARGET);
            proxyReq.setHeader("sec-fetch-site", "same-origin");
            const tok = readDevOperatorToken();
            if (tok && !proxyReq.getHeader("authorization")) {
              proxyReq.setHeader("authorization", `Bearer ${tok}`);
            }
          });
        },
      },
      "/files": {
        target: DESK_TARGET,
        changeOrigin: true,
        configure: (proxy) => {
          proxy.on("proxyReq", (proxyReq) => {
            proxyReq.setHeader("host", "127.0.0.1:8791");
            const tok = readDevOperatorToken();
            if (tok && !proxyReq.getHeader("authorization")) {
              proxyReq.setHeader("authorization", `Bearer ${tok}`);
            }
          });
        },
      },
    },
  },
});
