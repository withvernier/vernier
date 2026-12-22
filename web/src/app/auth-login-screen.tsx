import { KeyRound, Loader2, LogIn, RefreshCw, Server, ShieldAlert } from "lucide-react";
import * as React from "react";
import {
  clearAuthRequired,
  exchangeTokenForSession,
  resolveDeskUrl,
  type AuthRequiredDetail,
} from "@/api/desk/auth-session";
import type { AuthProviderInfo, ServerCapabilities } from "@/api/desk/capabilities";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useT } from "@/lib/i18n";
import { DeskServerUrlForm } from "./desk-server-url-form";

export interface AuthLoginScreenProps {
  capabilities: ServerCapabilities;
  detail?: AuthRequiredDetail | null;
  onAuthenticated: () => void;
  onOpenDemo: () => void;
  onNavigate?: (url: string) => void;
}

export function buildProviderLoginUrl(
  provider: AuthProviderInfo,
  redirectTarget?: string,
): string {
  const rawBase =
    provider.login_url?.trim() ||
    `/api/auth/login/${encodeURIComponent(provider.id)}`;
  const baseTarget = resolveDeskUrl(rawBase);
  const targetRedirect =
    redirectTarget ??
    (typeof window !== "undefined"
      ? `${window.location.pathname}${window.location.search}${window.location.hash}`
      : "/");
  if (!targetRedirect || /[?&]redirect=/.test(baseTarget)) return baseTarget;
  const separator = baseTarget.includes("?") ? "&" : "?";
  return `${baseTarget}${separator}redirect=${encodeURIComponent(targetRedirect)}`;
}

function AuthTokenLoginForm({
  hasProviders,
  onAuthenticated,
}: {
  hasProviders: boolean;
  onAuthenticated: () => void;
}) {
  const t = useT();
  const [token, setToken] = React.useState("");
  const [submitting, setSubmitting] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = token.trim();
    if (!cleaned || submitting) return;
    setSubmitting(true);
    setError(null);
    try {
      const result = await exchangeTokenForSession(cleaned);
      if (!result.ok) {
        setError(result.detail);
        return;
      }
      setToken("");
      onAuthenticated();
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <form
      onSubmit={(e) => void handleSubmit(e)}
      data-auth-token-form="true"
      className="space-y-2 border-t border-border-subtle pt-4"
    >
      <label
        htmlFor="vrn-auth-token"
        className="block text-[11.5px] font-medium text-foreground"
      >
        {t("auth.tokenLoginLabel")}
      </label>
      <div className="flex items-center gap-2">
        <Input
          id="vrn-auth-token"
          type="password"
          autoComplete="off"
          value={token}
          disabled={submitting}
          onChange={(e) => {
            setToken(e.target.value);
            if (error) setError(null);
          }}
          placeholder="vrn_pat_..."
          className="h-8 flex-1 font-mono text-[12px]"
        />
        <Button
          type="submit"
          variant={hasProviders ? "outline" : "primary"}
          size="sm"
          data-auth-token-submit="true"
          disabled={!token.trim() || submitting}
        >
          {submitting ? (
            <Loader2 className="size-3.5 animate-spin" />
          ) : (
            <KeyRound className="size-3.5" />
          )}
          <span>{t("auth.signIn")}</span>
        </Button>
      </div>
      {error && (
        <p
          role="alert"
          data-auth-token-error="true"
          className="rounded-lg border border-danger-border/75 bg-danger-bg/45 px-2.5 py-1.5 text-[11px] text-danger-fg break-words"
        >
          {error}
        </p>
      )}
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
  const t = useT();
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
            <span>{t("auth.loginTitle")}</span>
          </div>
          <p className="text-[12.5px] leading-relaxed text-muted-foreground">
            {t("auth.loginDescription")}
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
                <span>{t("auth.signInWithProvider", { provider: provider.name })}</span>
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
          <DeskServerUrlForm
            inputId="vrn-auth-server-url"
            formKind="auth"
            submitLabel={t("serverUrl.apply")}
            submitVariant="outline"
            onApplied={() => onAuthenticated()}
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
            <span>{t("auth.reconnect")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            data-auth-change-server="true"
            onClick={() => setShowServerInput((v) => !v)}
          >
            <Server className="size-3.5" />
            <span>{t("auth.changeServer")}</span>
          </Button>
          <Button
            type="button"
            variant="ghost"
            size="sm"
            onClick={onOpenDemo}
            className="ml-auto"
          >
            {t("auth.demo")}
          </Button>
        </div>
      </div>
    </div>
  );
}
