import { RefreshCw } from "lucide-react";
import { Button } from "@/components/ui/button";

interface LiveConnectionFallbackProps {
  onRetry: () => void;
  onOpenDemo: () => void;
}

export function LiveConnectionFallback({
  onRetry,
  onOpenDemo,
}: LiveConnectionFallbackProps) {
  return (
    <div className="flex h-full w-full items-center justify-center p-6">
      <div className="w-full max-w-[420px] rounded-2xl border border-border bg-surface p-6 coss-panel space-y-4">
        <div className="space-y-1.5">
          <div className="text-[15px] font-semibold text-foreground">
            Нет подключения к vrn-desk
          </div>
          <p className="text-[12.5px] leading-relaxed text-muted-foreground">
            Проверьте, что локальный сервер <span className="font-mono text-foreground-secondary">vrn-desk</span> запущен, или укажите адрес и токен в настройках подключения.
          </p>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button variant="primary" size="sm" onClick={onRetry}>
            <RefreshCw className="size-3.5" />
            Повторить
          </Button>
          {window.webkit?.messageHandlers?.vernierSettings && (
            <Button
              variant="outline"
              size="sm"
              onClick={() => window.webkit?.messageHandlers?.vernierSettings?.postMessage("open")}
            >
              Настройки (⌘,)
            </Button>
          )}
          <Button variant="ghost" size="sm" onClick={onOpenDemo}>
            Открыть Demo
          </Button>
        </div>
      </div>
    </div>
  );
}
