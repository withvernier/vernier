import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { MotionConfig } from "motion/react";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { Toaster } from "sonner";
import { TooltipProvider } from "@/components/ui/tooltip";
import { App } from "@/app";
import { startBootSplashTelemetry } from "@/app/boot-splash";
import { TRANSITION } from "@/lib/motion";
import "@/styles/globals.css";

startBootSplashTelemetry();

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      staleTime: 15_000,
      refetchOnWindowFocus: false,
    },
  },
});

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <MotionConfig reducedMotion="user" transition={TRANSITION.enterSilk}>
      <QueryClientProvider client={queryClient}>
        <TooltipProvider>
          <App />
          <Toaster
            position="bottom-right"
            toastOptions={{
              className:
                "!rounded-xl !border !border-border !bg-surface !text-foreground !shadow-lg !text-[13px]",
            }}
          />
        </TooltipProvider>
      </QueryClientProvider>
    </MotionConfig>
  </StrictMode>,
);
