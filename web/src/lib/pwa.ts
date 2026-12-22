type ServiceWorkerWindowLike = {
  location?: {
    protocol?: string;
    hostname?: string;
  };
  webkit?: {
    messageHandlers?: Record<string, unknown>;
  };
  addEventListener?: (type: string, listener: () => void, opts?: { once?: boolean }) => void;
};

type ServiceWorkerNavigatorLike = {
  serviceWorker?: {
    register: (scriptURL: string, options?: RegistrationOptions) => Promise<unknown>;
  };
};

export function shouldRegisterServiceWorker(
  win: ServiceWorkerWindowLike | undefined = typeof window !== "undefined"
    ? (window as unknown as ServiceWorkerWindowLike)
    : undefined,
  nav: ServiceWorkerNavigatorLike | undefined = typeof navigator !== "undefined"
    ? (navigator as unknown as ServiceWorkerNavigatorLike)
    : undefined,
): boolean {
  if (!win || !nav?.serviceWorker?.register) return false;
  // Never register a browser service worker inside native WKWebView containers.
  if (win.webkit?.messageHandlers && Object.keys(win.webkit.messageHandlers).length > 0) {
    return false;
  }
  const protocol = win.location?.protocol ?? "";
  const hostname = (win.location?.hostname ?? "").toLowerCase();
  if (protocol === "https:") return true;
  if (protocol === "http:" && (hostname === "localhost" || hostname === "127.0.0.1")) {
    return true;
  }
  return false;
}

export function registerVernierServiceWorker(swUrl = "/sw.js"): void {
  if (!shouldRegisterServiceWorker()) return;
  const register = () => {
    void navigator.serviceWorker
      .register(swUrl, { scope: "/" })
      .catch(() => undefined);
  };
  if (typeof document !== "undefined" && document.readyState === "complete") {
    register();
    return;
  }
  window.addEventListener("load", register, { once: true });
}
