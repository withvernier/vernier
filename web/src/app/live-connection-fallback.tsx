import { AlertTriangle, LogIn, RefreshCw, Server } from "lucide-react";
import * as React from "react";
import {
  clearAuthRequired,
  getDeskBaseUrl,
  notifyAuthRequired,
  setDeskBaseUrl,
} from "@/api/desk/auth-session";
import { useServerCapabilitiesSnapshot } from "@/api/desk/capabilities";
import type { DataMode } from "@/api/use-desk-data";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useLocale, useT } from "@/lib/i18n";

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
  locale?: string;
}): LiveConnectionIndicatorState {
  const en = params.locale === "en";
  if (params.dataMode !== "live") {
    return {
      tone: "demo",
      dotClass: "bg-muted-foreground",
      showDisconnectBanner: false,
      label: "Demo",
      detail: en ? "Demo mode" : "Демо-режим",
    };
  }
  if (params.liveError) {
    return {
      tone: "error",
      dotClass: "bg-danger-fg",
      showDisconnectBanner: true,
      label: en ? "Disconnected from vrn-desk" : "Нет связи с vrn-desk",
      detail: en
        ? "State request failed · retrying every 5s"
        : "Запрос состояния завершился ошибкой · автоповтор каждые 5с",
    };
  }
  if (params.sseConnected && params.liveReady && !params.liveError) {
    return {
      tone: "verified",
      dotClass: "bg-success-fg",
      showDisconnectBanner: false,
      label: "Live",
      detail: en ? "SSE connected" : "SSE подключён",
    };
  }
  return {
    tone: "degraded",
    dotClass: "bg-warning-fg animate-pulse",
    showDisconnectBanner: !params.liveLoading,
    label: en ? "SSE disconnected" : "SSE разорван",
    detail: en
      ? "Data may be stale · polling every 5s"
      : "Данные могут быть устаревшими · опрос каждые 5с",
  };
}

export function LiveConnectionBanner({
  state,
  onRefresh,
}: {
  state: LiveConnectionIndicatorState;
  onRefresh?: () => void;
}) {
  const [locale] = useLocale();
  if (!state.showDisconnectBanner) return null;
  const isError = state.tone === "error";
  const refreshLabel = locale === "en" ? "Refresh" : "Обновить";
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
          {refreshLabel}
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

function FallbackServerForm({
  onRetry,
  onServerChanged,
  onClose,
}: {
  onRetry: () => void;
  onServerChanged?: (nextServer: string) => void;
  onClose: () => void;
}) {
  const [serverValue, setServerValue] = React.useState(() => getDeskBaseUrl());

  const handleApplyServer = (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = serverValue.trim();
    if (/^https?:\/\//i.test(cleaned)) {
      if (onServerChanged) onServerChanged(cleaned);
      else if (typeof window !== "undefined") window.location.assign(cleaned);
      return;
    }
    setDeskBaseUrl(cleaned || null);
    clearAuthRequired();
    onClose();
    if (onServerChanged) onServerChanged(cleaned);
    else onRetry();
  };

  return (
    <form
      onSubmit={handleApplyServer}
      data-fallback-server-form="true"
      className="space-y-2 border-t border-border-subtle pt-3"
    >
      <label
        htmlFor="vrn-fallback-server-url"
        className="block text-[11.5px] font-medium text-foreground"
      >
        Адрес сервера или префикс проекта
      </label>
      <div className="flex items-center gap-2">
        <Input
          id="vrn-fallback-server-url"
          value={serverValue}
          onChange={(e) => setServerValue(e.target.value)}
          placeholder="https://vernier.example.com или /p/project"
          className="h-8 flex-1 font-mono text-[12px]"
        />
        <Button type="submit" variant="primary" size="sm">
          Подключить
        </Button>
      </div>
    </form>
  );
}

export function LiveConnectionFallback({
  onRetry,
  onOpenDemo,
  onReauthenticate,
  onServerChanged,
  isRemote,
}: LiveConnectionFallbackProps) {
  const t = useT();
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

          {(remoteMode || Boolean(onReauthenticate)) && (
            <Button
              variant="outline"
              size="sm"
              data-fallback-reauth="true"
              onClick={handleReauth}
            >
              <LogIn className="size-3.5" />
              Войти снова
            </Button>
          )}

          <Button
            variant="outline"
            size="sm"
            data-fallback-change-server="true"
            onClick={() => setServerEditorOpen((v) => !v)}
          >
            <Server className="size-3.5" />
            Сменить сервер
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

        {serverEditorOpen && (
          <FallbackServerForm
            onRetry={onRetry}
            onServerChanged={onServerChanged}
            onClose={() => setServerEditorOpen(false)}
          />
        )}
      </div>
    </div>
  );
}
