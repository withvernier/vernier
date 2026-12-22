import { AlertTriangle, LogIn, RefreshCw, Server } from "lucide-react";
import * as React from "react";
import { notifyAuthRequired } from "@/api/desk/auth-session";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import type { DataMode } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import { type Locale, type MessageKey, normalizeLocale, t, useT } from "@/lib/i18n";
import { DeskServerUrlForm } from "./desk-server-url-form";

export interface LiveConnectionIndicatorState {
  tone: "verified" | "degraded" | "error" | "demo";
  dotClass: string;
  showDisconnectBanner: boolean;
  label: string;
  detail: string;
}

export function deriveLiveConnectionState(params: {
  dataMode: DataMode;
  sseConnected: boolean;
  liveReady: boolean;
  liveError: boolean;
  liveLoading?: boolean;
  locale?: Locale | string;
}): LiveConnectionIndicatorState {
  const resolvedLocale = params.locale ? normalizeLocale(params.locale) : undefined;
  const tr = (key: MessageKey) => t(key, undefined, resolvedLocale);

  if (params.dataMode !== "live") {
    return {
      tone: "demo",
      dotClass: "bg-muted-foreground",
      showDisconnectBanner: false,
      label: "Demo",
      detail: tr("liveConnection.demoDetail"),
    };
  }
  if (params.liveError) {
    return {
      tone: "error",
      dotClass: "bg-danger-fg",
      showDisconnectBanner: true,
      label: tr("liveConnection.errorLabel"),
      detail: tr("liveConnection.errorDetail"),
    };
  }
  if (params.sseConnected && params.liveReady && !params.liveError) {
    return {
      tone: "verified",
      dotClass: "bg-success-fg",
      showDisconnectBanner: false,
      label: "Live",
      detail: tr("liveConnection.verifiedDetail"),
    };
  }
  return {
    tone: "degraded",
    dotClass: "bg-warning-fg animate-pulse",
    showDisconnectBanner: !params.liveLoading,
    label: tr("liveConnection.degradedLabel"),
    detail: tr("liveConnection.degradedDetail"),
  };
}

export function LiveConnectionBanner({
  state,
  onRefresh,
}: {
  state: LiveConnectionIndicatorState;
  onRefresh?: () => void;
}) {
  const tr = useT();
  if (!state.showDisconnectBanner) return null;
  const isError = state.tone === "error";
  return (
    <div
      role={isError ? "alert" : "status"}
      data-live-connection-badge={isError ? "error" : "disconnected"}
      className={
        isError
          ? "shrink-0 mx-3 mt-1.5 flex items-center justify-between gap-3 rounded-xl border border-danger-border bg-danger-bg px-3.5 py-1.5 text-[12px] text-danger-fg"
          : "shrink-0 mx-3 mt-1.5 flex items-center justify-between gap-3 rounded-xl border border-warning-border bg-warning-bg px-3.5 py-1.5 text-[12px] text-warning-fg"
      }
    >
      <span className="inline-flex items-center gap-2 min-w-0">
        <AlertTriangle className="size-3.5 shrink-0" />
        <span className="font-medium shrink-0">{state.label}</span>
        <span className="truncate opacity-85">· {state.detail}</span>
      </span>
      {onRefresh && (
        <Button variant="outline" size="xs" onClick={onRefresh}>
          <RefreshCw className="size-3" />
          {tr("liveConnection.refresh")}
        </Button>
      )}
    </div>
  );
}

export interface LiveConnectionFallbackProps {
  onRetry: () => void;
  onOpenDemo: () => void;
  onReauthenticate?: () => void;
  onServerChanged?: (nextServer: string) => void;
  isRemote?: boolean;
}

export function LiveConnectionFallback({
  onRetry,
  onOpenDemo,
  onReauthenticate,
  onServerChanged,
  isRemote,
}: LiveConnectionFallbackProps) {
  const tr = useT();
  const capabilities = useServerCapabilitiesSnapshot();
  const remoteMode = isRemote ?? capabilities.mode === "remote";
  const [serverEditorOpen, setServerEditorOpen] = React.useState(false);

  const handleReauth = () => {
    if (onReauthenticate) {
      onReauthenticate();
      return;
    }
    notifyAuthRequired({ status: 401 });
  };

  return (
    <div className="flex h-full w-full items-center justify-center p-6">
      <div className="w-full max-w-[440px] rounded-2xl border border-border bg-surface p-6 coss-panel space-y-4">
        <div className="space-y-1.5">
          <div className="text-[15px] font-semibold text-foreground">
            {tr("header.fallbackTitle")}
          </div>
          <p className="text-[12.5px] leading-relaxed text-muted-foreground">
            {tr("header.fallbackDescription")}
          </p>
        </div>

        <div className="flex flex-wrap items-center gap-2">
          <Button variant="primary" size="sm" onClick={onRetry}>
            <RefreshCw className="size-3.5" />
            {tr("header.fallbackRetry")}
          </Button>

          {(remoteMode || Boolean(onReauthenticate)) && (
            <Button
              variant="outline"
              size="sm"
              data-fallback-reauth="true"
              onClick={handleReauth}
            >
              <LogIn className="size-3.5" />
              {tr("header.fallbackReauth")}
            </Button>
          )}

          <Button
            variant="outline"
            size="sm"
            data-fallback-change-server="true"
            onClick={() => setServerEditorOpen((v) => !v)}
          >
            <Server className="size-3.5" />
            {tr("header.fallbackChangeServer")}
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
                {tr("header.fallbackSettings")}
              </Button>
            )}

          <Button variant="ghost" size="sm" onClick={onOpenDemo}>
            {tr("header.fallbackDemo")}
          </Button>
        </div>

        {serverEditorOpen && (
          <DeskServerUrlForm
            inputId="vrn-fallback-server-url"
            formKind="fallback"
            submitLabel={tr("header.fallbackConnect")}
            submitVariant="primary"
            onNavigate={onServerChanged}
            onApplied={(nextServer) => {
              setServerEditorOpen(false);
              if (onServerChanged) onServerChanged(nextServer);
              else onRetry();
            }}
          />
        )}
      </div>
    </div>
  );
}
