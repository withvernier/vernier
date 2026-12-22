import { KeyRound, LogIn, RefreshCw, Server, ShieldAlert } from "lucide-react";
import * as React from "react";
import {
  clearAuthRequired,
  getDeskBaseUrl,
  resolveDeskUrl,
  setDeskBaseUrl,
  setSessionAuthToken,
  type AuthRequiredDetail,
} from "@/api/desk/auth-session";
import type { AuthProviderInfo, ServerCapabilities } from "@/api/desk/capabilities";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";

export interface AuthLoginScreenProps {
  capabilities: ServerCapabilities;
  detail?: AuthRequiredDetail | null;
  onAuthenticated: () => void;
  onOpenDemo: () => void;
  onNavigate?: (url: string) => void;
}

export function buildProviderLoginUrl(
  provider: AuthProviderInfo,
  returnTo?: string,
): string {
  const baseTarget =
    provider.login_url?.trim() ||
    resolveDeskUrl(`/api/auth/login/${encodeURIComponent(provider.id)}`);
  const targetReturn =
    returnTo ??
    (typeof window !== "undefined"
      ? `${window.location.pathname}${window.location.search}${window.location.hash}`
      : "/");
  if (!targetReturn || baseTarget.includes("return_to=")) return baseTarget;
  const separator = baseTarget.includes("?") ? "&" : "?";
  return `${baseTarget}${separator}return_to=${encodeURIComponent(targetReturn)}`;
}

function AuthTokenLoginForm({
  hasProviders,
  onAuthenticated,
}: {
  hasProviders: boolean;
  onAuthenticated: () => void;
}) {
  const [token, setToken] = React.useState("");

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = token.trim();
    if (!cleaned) return;
    setSessionAuthToken(cleaned);
    clearAuthRequired();
    onAuthenticated();
  };

  return (
    <form
      onSubmit={handleSubmit}
      data-auth-token-form="true"
      className="space-y-2 border-t border-border-subtle pt-4"
    >
      <label
        htmlFor="vrn-auth-token"
        className="block text-[11.5px] font-medium text-foreground"
      >
        Вход по токену доступа
      </label>
      <div className="flex items-center gap-2">
        <Input
          id="vrn-auth-token"
          type="password"
          autoComplete="off"
          value={token}
          onChange={(e) => setToken(e.target.value)}
          placeholder="vrn_pat_..."
          className="h-8 flex-1 font-mono text-[12px]"
        />
        <Button
          type="submit"
          variant={hasProviders ? "outline" : "primary"}
          size="sm"
          data-auth-token-submit="true"
          disabled={!token.trim()}
        >
          <KeyRound className="size-3.5" />
          <span>Войти</span>
        </Button>
      </div>
    </form>
  );
}

function AuthServerUrlForm({
  onAuthenticated,
  onNavigate,
}: {
  onAuthenticated: () => void;
  onNavigate?: (url: string) => void;
}) {
  const [serverInput, setServerInput] = React.useState(() => getDeskBaseUrl());

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = serverInput.trim();
    if (/^https?:\/\//i.test(cleaned)) {
      if (onNavigate) onNavigate(cleaned);
      else if (typeof window !== "undefined") window.location.assign(cleaned);
      return;
    }
    setDeskBaseUrl(cleaned || null);
    clearAuthRequired();
    onAuthenticated();
  };

  return (
    <form
      onSubmit={handleSubmit}
      data-auth-server-form="true"
      className="space-y-2 border-t border-border-subtle pt-3"
    >
      <label
        htmlFor="vrn-auth-server-url"
        className="block text-[11.5px] font-medium text-foreground"
      >
        Адрес сервера или префикс проекта
      </label>
      <div className="flex items-center gap-2">
        <Input
          id="vrn-auth-server-url"
          value={serverInput}
          onChange={(e) => setServerInput(e.target.value)}
          placeholder="https://vernier.example.com или /p/project"
          className="h-8 flex-1 font-mono text-[12px]"
        />
        <Button type="submit" variant="outline" size="sm">
          Применить
        </Button>
      </div>
    </form>
  );
}

export function AuthLoginScreen({
  capabilities,
  detail,
  onAuthenticated,
  onOpenDemo,
  onNavigate,
}: AuthLoginScreenProps) {
  const [showServerInput, setShowServerInput] = React.useState(false);
  const providers = capabilities.auth_providers;
  const showTokenLogin =
    capabilities.token_login_enabled || providers.length === 0;

  const handleProviderClick = (provider: AuthProviderInfo) => {
    const url = buildProviderLoginUrl(provider);
    if (onNavigate) onNavigate(url);
    else if (typeof window !== "undefined") window.location.assign(url);
  };

  return (
    <div
      data-auth-login-screen="true"
      className="flex h-full w-full items-center justify-center p-6"
    >
      <div className="w-full max-w-[440px] rounded-2xl border border-border bg-surface p-6 coss-panel space-y-5">
        <div className="space-y-1.5">
          <div className="flex items-center gap-2 text-[15px] font-semibold text-foreground">
            <ShieldAlert className="size-4 shrink-0 text-warning-fg" />
            <span>Требуется вход в Vernier</span>
          </div>
          <p className="text-[12.5px] leading-relaxed text-muted-foreground">
            Сессия истекла или сервер требует аутентификацию. Войдите через Git-аккаунт или подключитесь по токену.
          </p>
          {detail?.detail && (
            <p
              data-auth-error-detail="true"
              className="rounded-lg border border-warning-border/60 bg-warning-bg/35 px-2.5 py-1.5 font-mono text-[11px] text-warning-fg break-words"
            >
              {detail.detail}
            </p>
          )}
        </div>

        {providers.length > 0 && (
          <div data-auth-providers="true" className="space-y-2">
            {providers.map((provider) => (
              <Button
                key={provider.id}
                type="button"
                variant="primary"
                size="sm"
                data-auth-provider={provider.id}
                onClick={() => handleProviderClick(provider)}
                className="w-full justify-center"
              >
                <LogIn className="size-3.5" />
                <span>Войти через {provider.name}</span>
              </Button>
            ))}
          </div>
        )}

        {showTokenLogin && (
          <AuthTokenLoginForm
            hasProviders={providers.length > 0}
            onAuthenticated={onAuthenticated}
          />
        )}

        {showServerInput && (
          <AuthServerUrlForm
            onAuthenticated={onAuthenticated}
            onNavigate={onNavigate}
          />
        )}

        <div className="flex flex-wrap items-center gap-2 border-t border-border-subtle pt-3">
          <Button
            type="button"
            variant="outline"
            size="sm"
            data-auth-reconnect="true"
            onClick={() => {
              clearAuthRequired();
              onAuthenticated();
            }}
          >
            <RefreshCw className="size-3.5" />
            <span>Переподключиться</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-auth-change-server="true"
            onClick={() => setShowServerInput((v) => !v)}
          >
            <Server className="size-3.5" />
            <span>Сменить сервер</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={onOpenDemo}
            className="ml-auto"
          >
            Демо
          </Button>
        </div>
      </div>
    </div>
  );
}
