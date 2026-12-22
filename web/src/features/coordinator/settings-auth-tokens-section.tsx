import { Check, Copy, KeyRound, Loader2, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import {
  type ApiTokenSummary,
  buildCliLoginCommand,
  createApiToken,
  type CreatedApiTokenResponse,
  type CreateTokenRoleOption,
  formatAuthManagementError,
  isCreateTokenRoleOption,
  listApiTokens,
  revokeApiToken,
} from "@/api/desk/auth-management";
import {
  useCurrentUserSnapshot,
  useServerCapabilitiesSnapshot,
} from "@/api/desk/capabilities";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useClipboard } from "@/components/ui/use-clipboard";
import { t as translate, useT } from "@/lib/i18n";
import {
  AUTH_SELECT_CLS,
  AuthSectionError,
  formatAuthCompactDate,
  GitSecretsBlock,
  ProjectMembersBlock,
  useAuthManagedList,
} from "./settings-auth-tokens-blocks";

export interface SettingsAuthTokensSectionProps {
  enabled?: boolean;
  isRemote?: boolean;
  canAdmin?: boolean;
  serverOrigin?: string;
}

function CreatedTokenBanner({
  created,
  serverOrigin,
  onDismiss,
}: {
  created: CreatedApiTokenResponse;
  serverOrigin?: string;
  onDismiss: () => void;
}) {
  const t = useT();
  const cliCommand = buildCliLoginCommand(created.token, serverOrigin);
  const tokenClip = useClipboard(created.token);
  const cmdClip = useClipboard(cliCommand);

  return (
    <div
      data-auth-created-token="true"
      className="space-y-2 rounded-lg border border-success-border/80 bg-success-bg/35 p-2.5 text-[11px]"
    >
      <div className="flex items-center justify-between gap-2">
        <span className="font-medium text-success-fg">
          {t("settings.auth.tokenCreatedNotice")}
        </span>
        <Button type="button" variant="ghost" size="xs" onClick={onDismiss}>
          {t("settings.auth.hide")}
        </Button>
      </div>
      <div className="flex items-center gap-1.5">
        <code
          data-auth-created-token-value="true"
          className="min-w-0 flex-1 truncate rounded border border-border-subtle bg-surface px-2 py-1 font-mono text-[11px] text-foreground"
        >
          {created.token}
        </code>
        <Button
          type="button"
          variant="outline"
          size="xs"
          data-auth-copy-token="true"
          onClick={() => void tokenClip.copy()}
        >
          {tokenClip.copied ? <Check className="size-3" /> : <Copy className="size-3" />}
          <span>{tokenClip.copied ? t("settings.auth.copied") : t("settings.auth.copy")}</span>
        </Button>
      </div>
      <div className="flex items-center gap-1.5">
        <code
          data-auth-cli-command="true"
          className="min-w-0 flex-1 truncate rounded border border-border-subtle bg-surface/80 px-2 py-1 font-mono text-[10.5px] text-muted-foreground"
        >
          {cliCommand}
        </code>
        <Button
          type="button"
          variant="ghost"
          size="xs"
          data-auth-copy-cli-cmd="true"
          onClick={() => void cmdClip.copy()}
        >
          {cmdClip.copied ? <Check className="size-3" /> : <Copy className="size-3" />}
          <span>CLI</span>
        </Button>
      </div>
    </div>
  );
}

function AccessTokensList({
  tokens,
  loading,
  disabled,
  onRevoke,
}: {
  tokens: ApiTokenSummary[];
  loading: boolean;
  disabled: boolean;
  onRevoke: (id: number) => void;
}) {
  const t = useT();
  if (loading) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.tokensLoading")}
      </p>
    );
  }
  if (tokens.length === 0) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.tokensEmpty")}
      </p>
    );
  }
  return (
    <ul
      data-tokens-list="true"
      className="divide-y divide-border-subtle rounded-lg border border-border-subtle"
    >
      {tokens.map((tok) => (
        <li
          key={tok.id}
          data-token-row={tok.id}
          className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
        >
          <div className="min-w-0 space-y-0.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="neutral" mono>
                {tok.prefix}…
              </Badge>
              <span className="truncate font-medium text-foreground">
                {tok.label || `#${tok.id}`}
              </span>
              <Badge variant="outline" mono>
                {tok.role}
              </Badge>
            </div>
            <div className="text-[10.5px] text-muted-foreground">
              {tok.created_at &&
                t("settings.auth.tokenCreatedAt", {
                  date: formatAuthCompactDate(tok.created_at),
                })}
              {" · "}
              {tok.expires_at
                ? t("settings.auth.tokenExpiresAt", {
                    date: formatAuthCompactDate(tok.expires_at),
                  })
                : t("settings.auth.tokenNeverExpires")}
            </div>
          </div>
          <Button
            type="button"
            variant="ghost"
            size="xs"
            data-token-revoke={tok.id}
            disabled={disabled}
            onClick={() => onRevoke(tok.id)}
          >
            <Trash2 className="size-3" />
            <span>{t("settings.auth.revoke")}</span>
          </Button>
        </li>
      ))}
    </ul>
  );
}

function AccessTokenCreateForm({
  enabled,
  busy,
  label,
  role,
  expiresDays,
  onLabelChange,
  onRoleChange,
  onExpiresChange,
  onSubmit,
}: {
  enabled: boolean;
  busy: boolean;
  label: string;
  role: CreateTokenRoleOption;
  expiresDays: string;
  onLabelChange: (next: string) => void;
  onRoleChange: (next: CreateTokenRoleOption) => void;
  onExpiresChange: (next: string) => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  const t = useT();
  return (
    <form
      onSubmit={onSubmit}
      data-token-create-form="true"
      className="flex flex-wrap items-center gap-1.5"
    >
      <Input
        value={label}
        disabled={!enabled || busy}
        onChange={(e) => onLabelChange(e.target.value)}
        placeholder={t("settings.auth.tokenLabelPlaceholder")}
        data-token-label-input="true"
        className="h-7.5 min-w-[140px] flex-1 text-[11.5px]"
      />
      <select
        aria-label={t("settings.auth.tokenRoleAria")}
        value={role}
        disabled={!enabled || busy}
        onChange={(e) => {
          if (isCreateTokenRoleOption(e.target.value)) {
            onRoleChange(e.target.value);
          }
        }}
        data-token-role-select="true"
        className={AUTH_SELECT_CLS}
      >
        <option value="operator">operator</option>
        <option value="member">member</option>
        <option value="agent">agent</option>
      </select>
      <select
        aria-label={t("settings.auth.tokenExpiryAria")}
        value={expiresDays}
        disabled={!enabled || busy}
        onChange={(e) => onExpiresChange(e.target.value)}
        data-token-expiry-select="true"
        className={AUTH_SELECT_CLS}
      >
        <option value="7">{t("settings.auth.expiryDays", { days: 7 })}</option>
        <option value="30">{t("settings.auth.expiryDays", { days: 30 })}</option>
        <option value="90">{t("settings.auth.expiryDays", { days: 90 })}</option>
        <option value="365">{t("settings.auth.expiryYear")}</option>
        <option value="0">{t("settings.auth.expiryNever")}</option>
      </select>
      <Button
        type="submit"
        variant="outline"
        size="xs"
        data-token-create-submit="true"
        disabled={!enabled || busy || !label.trim()}
      >
        {busy ? <Loader2 className="size-3 animate-spin" /> : <Plus className="size-3" />}
        <span>{t("settings.auth.create")}</span>
      </Button>
    </form>
  );
}

function AccessTokensBlock({
  enabled,
  serverOrigin,
}: {
  enabled: boolean;
  serverOrigin?: string;
}) {
  const t = useT();
  const {
    items: tokens,
    setItems: setTokens,
    loading,
    error,
    setError,
  } = useAuthManagedList({
    enabled,
    scope: "tokens",
    load: listApiTokens,
    loadErrorKey: "settings.auth.tokensLoadError",
  });
  const [busy, setBusy] = React.useState(false);
  const [label, setLabel] = React.useState("");
  const [role, setRole] = React.useState<CreateTokenRoleOption>("operator");
  const [expiresDays, setExpiresDays] = React.useState("30");
  const [created, setCreated] = React.useState<CreatedApiTokenResponse | null>(null);

  const handleCreate = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enabled || busy || !label.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const days = Number.parseInt(expiresDays, 10);
      const minted = await createApiToken({
        label,
        role,
        expiresInDays: Number.isFinite(days) && days > 0 ? days : undefined,
      });
      setCreated(minted);
      setLabel("");
      setTokens((prev) => [
        minted.record,
        ...prev.filter((item) => item.id !== minted.record.id),
      ]);
    } catch (err) {
      setError(
        formatAuthManagementError(err, "tokens", translate("settings.auth.tokensCreateError")),
      );
    } finally {
      setBusy(false);
    }
  };

  const handleRevoke = async (id: number) => {
    if (!enabled || busy) return;
    setBusy(true);
    setError(null);
    try {
      await revokeApiToken(id);
      setTokens((prev) => prev.filter((item) => item.id !== id));
    } catch (err) {
      setError(
        formatAuthManagementError(err, "tokens", translate("settings.auth.tokensRevokeError")),
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <section data-settings-tokens-block="true" className="space-y-2.5">
      <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
        <KeyRound className="size-3.5 text-muted-foreground" />
        <span>{t("settings.auth.tokensTitle")}</span>
      </div>
      <AuthSectionError id="tokens" message={error} />
      {created && (
        <CreatedTokenBanner
          created={created}
          serverOrigin={serverOrigin}
          onDismiss={() => setCreated(null)}
        />
      )}
      <AccessTokenCreateForm
        enabled={enabled}
        busy={busy}
        label={label}
        role={role}
        expiresDays={expiresDays}
        onLabelChange={setLabel}
        onRoleChange={setRole}
        onExpiresChange={setExpiresDays}
        onSubmit={(e) => void handleCreate(e)}
      />
      <AccessTokensList
        tokens={tokens}
        loading={loading}
        disabled={!enabled || busy}
        onRevoke={(id) => void handleRevoke(id)}
      />
    </section>
  );
}

export function SettingsAuthTokensSection({
  enabled = true,
  isRemote,
  canAdmin,
  serverOrigin,
}: SettingsAuthTokensSectionProps) {
  const capabilities = useServerCapabilitiesSnapshot();
  const user = useCurrentUserSnapshot();
  const effectiveIsRemote =
    isRemote ?? (capabilities.mode === "remote" || user?.mode === "remote");
  const effectiveCanAdmin = canAdmin ?? capabilities.can_admin;

  if (!effectiveIsRemote) return null;

  return (
    <div data-settings-auth-tokens-section="true" className="space-y-4 px-5 py-4">
      <AccessTokensBlock enabled={enabled} serverOrigin={serverOrigin} />
      <GitSecretsBlock enabled={enabled} />
      {effectiveCanAdmin && <ProjectMembersBlock enabled={enabled} />}
    </div>
  );
}
