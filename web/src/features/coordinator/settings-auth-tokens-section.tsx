import { Check, Copy, KeyRound, Loader2, Plus, Trash2 } from "lucide-react";
import * as React from "react";
import {
  type ApiTokenSummary,
  buildCliLoginCommand,
  createApiToken,
  type CreatedApiTokenResponse,
  type CreateTokenRoleOption,
  formatAuthManagementError,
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
import {
  AUTH_SELECT_CLS,
  AuthSectionError,
  formatAuthCompactDate,
  GitSecretsBlock,
  ProjectMembersBlock,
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
          Токен создан — сохраните его сейчас, повторно он показан не будет.
        </span>
        <Button type="button" variant="ghost" size="xs" onClick={onDismiss}>
          Скрыть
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
          <span>{tokenClip.copied ? "Скопировано" : "Скопировать"}</span>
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
  if (loading) return <p className="text-[11px] text-muted-foreground">Загрузка токенов…</p>;
  if (tokens.length === 0) {
    return <p className="text-[11px] text-muted-foreground">Активных токенов пока нет.</p>;
  }
  return (
    <ul data-tokens-list="true" className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
      {tokens.map((tok) => (
        <li
          key={tok.id}
          data-token-row={tok.id}
          className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
        >
          <div className="min-w-0 space-y-0.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <Badge variant="neutral" mono>{tok.prefix}…</Badge>
              <span className="truncate font-medium text-foreground">
                {tok.label || `#${tok.id}`}
              </span>
              <Badge variant="outline" mono>{tok.role}</Badge>
            </div>
            <div className="text-[10.5px] text-muted-foreground">
              {tok.created_at && `Создан ${formatAuthCompactDate(tok.created_at)}`}
              {tok.expires_at ? ` · до ${formatAuthCompactDate(tok.expires_at)}` : " · бессрочно"}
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
            <span>Отозвать</span>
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
        placeholder="Метка (например, cli-laptop)"
        data-token-label-input="true"
        className="h-7.5 min-w-[140px] flex-1 text-[11.5px]"
      />
      <select
        aria-label="Роль токена"
        value={role}
        disabled={!enabled || busy}
        onChange={(e) => onRoleChange(e.target.value as CreateTokenRoleOption)}
        data-token-role-select="true"
        className={AUTH_SELECT_CLS}
      >
        <option value="operator">operator</option>
        <option value="member">member</option>
        <option value="agent">agent</option>
      </select>
      <select
        aria-label="Срок действия токена"
        value={expiresDays}
        disabled={!enabled || busy}
        onChange={(e) => onExpiresChange(e.target.value)}
        data-token-expiry-select="true"
        className={AUTH_SELECT_CLS}
      >
        <option value="7">7 дн.</option>
        <option value="30">30 дн.</option>
        <option value="90">90 дн.</option>
        <option value="365">1 год</option>
        <option value="0">Бессрочно</option>
      </select>
      <Button
        type="submit"
        variant="outline"
        size="xs"
        data-token-create-submit="true"
        disabled={!enabled || busy || !label.trim()}
      >
        {busy ? <Loader2 className="size-3 animate-spin" /> : <Plus className="size-3" />}
        <span>Создать</span>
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
  const [tokens, setTokens] = React.useState<ApiTokenSummary[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [label, setLabel] = React.useState("");
  const [role, setRole] = React.useState<CreateTokenRoleOption>("operator");
  const [expiresDays, setExpiresDays] = React.useState("30");
  const [created, setCreated] = React.useState<CreatedApiTokenResponse | null>(null);

  const loadTokens = React.useCallback(async () => {
    if (!enabled) return;
    setLoading(true);
    setError(null);
    try {
      setTokens(await listApiTokens());
    } catch (err) {
      setError(formatAuthManagementError(err, "tokens", "Не удалось загрузить токены."));
    } finally {
      setLoading(false);
    }
  }, [enabled]);

  React.useEffect(() => {
    void loadTokens();
  }, [loadTokens]);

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
      setTokens((prev) => [minted.record, ...prev.filter((t) => t.id !== minted.record.id)]);
    } catch (err) {
      setError(formatAuthManagementError(err, "tokens", "Не удалось создать токен."));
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
      setError(formatAuthManagementError(err, "tokens", "Не удалось отозвать токен."));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section data-settings-tokens-block="true" className="space-y-2.5">
      <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
        <KeyRound className="size-3.5 text-muted-foreground" />
        <span>Токены доступа</span>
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
