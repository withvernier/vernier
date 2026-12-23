import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MotionConfig } from "motion/react";
import { StrictMode, useEffect, useState } from "react";
import { createRoot } from "react-dom/client";
import { Toaster } from "sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { App } from "@/app";
import { retryDeskQuery } from "@/api/desk/network";
import { startBootSplashTelemetry } from "@/app/boot-splash";
import { ensureLocaleLoaded, getLocale } from "@/lib/i18n";
import { TRANSITION } from "@/lib/motion";
import { registerVernierServiceWorker } from "@/lib/pwa";
import "@/styles/globals.css";

startBootSplashTelemetry();
registerVernierServiceWorker();

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      retry: retryDeskQuery,
      refetchOnWindowFocus: false,
    },
  },
});

function useDocumentThemeMode(): "light" | "dark" {
  const [mode, setMode] = useState<"light" | "dark">(() =>
    typeof document !== "undefined" &&
    document.documentElement.classList.contains("dark")
      ? "dark"
      : "light",
  );

  useEffect(() => {
    if (typeof document === "undefined") return;
    const root = document.documentElement;
    const sync = () =>
      setMode(root.classList.contains("dark") ? "dark" : "light");
    sync();
    const observer = new MutationObserver(sync);
    observer.observe(root, {
      attributes: true,
      attributeFilter: ["class", "data-theme"],
    });
    return () => observer.disconnect();
  }, []);

  return mode;
}

function AppToaster() {
  const theme = useDocumentThemeMode();
  return (
    <Toaster
      theme={theme}
      position="bottom-right"
      expand
      visibleToasts={6}
      gap={10}
      toastOptions={{
        className:
          "!rounded-xl !border !border-border !bg-surface !text-foreground !shadow-lg !text-[13px]",
        classNames: {
          title: "!text-foreground !font-medium",
          description: "!text-foreground-secondary",
          actionButton: "!bg-primary !text-primary-foreground",
          cancelButton: "!bg-surface-subtle !text-foreground",
          closeButton:
            "!bg-surface !border-border !text-muted-foreground hover:!text-foreground",
        },
      }}
    />
  );
}

function mountApp(): void {
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <MotionConfig reducedMotion="user" transition={TRANSITION.enterSilk}>
        <QueryClientProvider client={queryClient}>
          <TooltipProvider>
            <App />
            <AppToaster />
          </TooltipProvider>
        </QueryClientProvider>
      </MotionConfig>
    </StrictMode>,
  );
}

void ensureLocaleLoaded(getLocale())
  .catch(() => undefined)
  .finally(mountApp);
