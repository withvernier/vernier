const SHELL_CACHE = "vernier-shell-v1";
const SHELL_ASSETS = ["/manifest.webmanifest", "/mark.svg"];

function isBypassPath(pathname) {
  const normalized = pathname.replace(/^\/p\/[^/]+(?=\/|$)/, "") || "/";
  return (
    normalized === "/mcp" ||
    normalized.startsWith("/mcp/") ||
    normalized.startsWith("/api/") ||
    normalized.startsWith("/files/") ||
    normalized.startsWith("/auth/")
  );
}

const OFFLINE_HTML =
  '<!doctype html><html lang="ru"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Vernier — нет связи</title><style>body{margin:0;min-height:100vh;display:flex;align-items:center;justify-content:center;font-family:-apple-system,BlinkMacSystemFont,Inter,Segoe UI,sans-serif;background:#f6f5f2;color:#1d1e22}.card{max-width:400px;padding:24px;border-radius:16px;border:1px solid #d9d8d2;background:#fff;box-shadow:0 8px 24px rgba(0,0,0,.06)}h1{margin:0 0 8px;font-size:16px}p{margin:0 0 16px;font-size:13px;line-height:1.5;color:#5c5f66}button{border:1px solid #1d1e22;background:#1d1e22;color:#fff;border-radius:10px;padding:8px 14px;font-size:13px;cursor:pointer}</style></head><body><div class="card"><h1>Нет подключения к серверу Vernier</h1><p>Проверьте доступ к сети или VPN и обновите страницу.</p><button type="button" onclick="location.reload()">Повторить</button></div></body></html>';

self.addEventListener("install", (event) => {
  event.waitUntil(
    caches
      .open(SHELL_CACHE)
      .then((cache) => cache.addAll(SHELL_ASSETS))
      .catch(() => undefined)
      .then(() => self.skipWaiting()),
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches
      .keys()
      .then((keys) =>
        Promise.all(
          keys
            .filter((key) => key !== SHELL_CACHE)
            .map((key) => caches.delete(key)),
        ),
      )
      .then(() => self.clients.claim()),
  );
});

self.addEventListener("fetch", (event) => {
  const { request } = event;
  if (request.method !== "GET") return;

  const url = new URL(request.url);
  if (url.origin !== self.location.origin) return;
  if (isBypassPath(url.pathname)) return;

  if (request.mode === "navigate") {
    event.respondWith(
      fetch(request).catch(
        () =>
          new Response(OFFLINE_HTML, {
            status: 503,
            headers: { "Content-Type": "text/html; charset=utf-8" },
          }),
      ),
    );
    return;
  }

  if (SHELL_ASSETS.includes(url.pathname)) {
    event.respondWith(
      caches.match(request).then((cached) => cached || fetch(request)),
    );
  }
});
