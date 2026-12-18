import { RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";
import { useT } from "@/lib/i18n";

interface LiveConnectionFallbackProps {
  onRetry: () => void;
  onOpenDemo: () => void;
}

export function LiveConnectionFallback({
  onRetry,
  onOpenDemo,
}: LiveConnectionFallbackProps) {
  const t = useT();
  return (
    <div className="flex h-full w-full items-center justify-center p-6">
      <div className="w-full max-w-[420px] rounded-2xl border border-border bg-surface p-6 coss-panel space-y-4">
        <div className="space-y-1.5">
          <div className="text-[15px] font-semibold text-foreground">
            {t("header.fallbackTitle")}
          </div>
          <p className="text-[12.5px] leading-relaxed text-muted-foreground">
            {t("header.fallbackDescription")}
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="primary" size="sm" onClick={onRetry}>
            <RefreshCw className="size-3.5" />
            {t("header.fallbackRetry")}
          </Button>
          {typeof window !== "undefined" &&
            window.webkit?.messageHandlers?.vernierSettings && (
              <Button
                variant="outline"
                size="sm"
                onClick={() =>
                  window.webkit?.messageHandlers?.vernierSettings?.postMessage(
                    "open",
                  )
                }
              >
                {t("header.fallbackSettings")}
              </Button>
            )}
          <Button variant="ghost" size="sm" onClick={onOpenDemo}>
            {t("header.fallbackDemo")}
          </Button>
        </div>
      </div>
    </div>
  );
}
