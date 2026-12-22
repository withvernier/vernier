import { Lock, Trash2 } from "lucide-react";
import * as React from "react";
import {
  defaultGitHostForProvider,
  deleteGitSecret,
  formatAuthManagementError,
  type GitSecretProvider,
  type GitSecretSummary,
  isGitSecretProvider,
  listGitSecrets,
  saveGitSecret,
} from "@/api/desk/auth-management";
import { formatAuthProviderName } from "@/api/desk/capabilities";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t as translate, useT } from "@/lib/i18n";
import {
  AUTH_SELECT_CLS,
  AuthSectionError,
  formatAuthCompactDate,
  useAuthManagedList,
} from "./settings-auth-shared";

function sameGitSecret(a: GitSecretSummary, b: GitSecretSummary): boolean {
  return (
    a.provider === b.provider &&
    a.host === b.host &&
    a.scope_kind === b.scope_kind
  );
}

function GitSecretsList({
  secrets,
  loading,
  disabled,
  onDelete,
}: {
  secrets: GitSecretSummary[];
  loading: boolean;
  disabled: boolean;
  onDelete: (secret: GitSecretSummary) => void;
}) {
  const t = useT();
  if (loading) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.gitSecretsLoading")}
      </p>
    );
  }
  if (secrets.length === 0) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.gitSecretsEmpty")}
      </p>
    );
  }
  return (
    <ul
      data-git-secrets-list="true"
      className="divide-y divide-border-subtle rounded-lg border border-border-subtle"
    >
      {secrets.map((secret) => {
        const key = `${secret.provider}:${secret.host}:${secret.scope_kind}`;
        return (
          <li
            key={key}
            data-git-secret-row={key}
            className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
          >
            <div className="min-w-0 flex flex-wrap items-center gap-1.5">
              <Badge variant="neutral">
                {formatAuthProviderName(secret.provider)}
              </Badge>
              <span className="truncate font-mono text-foreground">
                {secret.host}
              </span>
              <Badge variant="outline" mono>
                {secret.scope_kind}
              </Badge>
              {secret.updated_at && (
                <span className="text-[10.5px] text-muted-foreground">
                  {formatAuthCompactDate(secret.updated_at)}
                </span>
              )}
            </div>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              data-git-secret-delete={key}
              disabled={disabled}
              onClick={() => onDelete(secret)}
            >
              <Trash2 className="size-3" />
              <span>{t("settings.auth.delete")}</span>
            </Button>
          </li>
        );
      })}
    </ul>
  );
}

function GitSecretCreateForm({
  enabled,
  busy,
  provider,
  host,
  token,
  onProviderChange,
  onHostChange,
  onTokenChange,
  onSubmit,
}: {
  enabled: boolean;
  busy: boolean;
  provider: GitSecretProvider;
  host: string;
  token: string;
  onProviderChange: (next: GitSecretProvider) => void;
  onHostChange: (next: string) => void;
  onTokenChange: (next: string) => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  const t = useT();
  return (
    <form
      onSubmit={onSubmit}
      data-git-secret-form="true"
      className="flex flex-wrap items-center gap-1.5"
    >
      <select
        aria-label={t("settings.auth.gitProviderAria")}
        value={provider}
        disabled={!enabled || busy}
        onChange={(e) => {
          if (isGitSecretProvider(e.target.value)) {
            onProviderChange(e.target.value);
          }
        }}
        data-git-secret-provider="true"
        className={AUTH_SELECT_CLS}
      >
        <option value="github">GitHub</option>
        <option value="gitlab">GitLab</option>
        <option value="gitea">Gitea</option>
      </select>
      <Input
        value={host}
        disabled={!enabled || busy}
        onChange={(e) => onHostChange(e.target.value)}
        placeholder="github.com"
        data-git-secret-host="true"
        className="h-7.5 min-w-[120px] flex-1 font-mono text-[11.5px]"
      />
      <Input
        type="password"
        autoComplete="off"
        value={token}
        disabled={!enabled || busy}
        onChange={(e) => onTokenChange(e.target.value)}
        placeholder={t("settings.auth.gitTokenPlaceholder")}
        data-git-secret-token="true"
        className="h-7.5 min-w-[140px] flex-1 font-mono text-[11.5px]"
      />
      <Button
        type="submit"
        variant="outline"
        size="xs"
        data-git-secret-submit="true"
        disabled={!enabled || busy || !host.trim() || !token.trim()}
      >
        {t("settings.auth.save")}
      </Button>
    </form>
  );
}

export function GitSecretsBlock({ enabled }: { enabled: boolean }) {
  const t = useT();
  const {
    items: secrets,
    setItems: setSecrets,
    loading,
    error,
    setError,
    reload,
  } = useAuthManagedList({
    enabled,
    scope: "git-secrets",
    load: listGitSecrets,
    loadErrorKey: "settings.auth.gitSecretsLoadError",
  });
  const [busy, setBusy] = React.useState(false);
  const [provider, setProvider] = React.useState<GitSecretProvider>("github");
  const [host, setHost] = React.useState("github.com");
  const [token, setToken] = React.useState("");

  const handleProviderChange = (next: GitSecretProvider) => {
    const prevDefault = defaultGitHostForProvider(provider);
    setProvider(next);
    if (!host.trim() || host.trim() === prevDefault) {
      setHost(defaultGitHostForProvider(next));
    }
  };

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!enabled || busy || !host.trim() || !token.trim()) return;
    setBusy(true);
    setError(null);
    try {
      const saved = await saveGitSecret({
        provider,
        host,
        scope_kind: "pr_publish",
        token,
      });
      setToken("");
      if (saved) {
        setSecrets((prev) => [saved, ...prev.filter((s) => !sameGitSecret(s, saved))]);
      } else {
        reload();
      }
    } catch (err) {
      setError(
        formatAuthManagementError(err, "git-secrets", translate("settings.auth.gitSecretsSaveError")),
      );
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (secret: GitSecretSummary) => {
    if (!enabled || busy) return;
    setBusy(true);
    setError(null);
    try {
      await deleteGitSecret(secret);
      setSecrets((prev) => prev.filter((s) => !sameGitSecret(s, secret)));
    } catch (err) {
      setError(
        formatAuthManagementError(err, "git-secrets", translate("settings.auth.gitSecretsDeleteError")),
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <section
      data-settings-git-secrets-block="true"
      className="space-y-2.5 border-t border-border-subtle pt-3.5"
    >
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
          <Lock className="size-3.5 text-muted-foreground" />
          <span>{t("settings.auth.gitSecretsTitle")}</span>
        </div>
        <p className="text-[11px] text-muted-foreground">
          {t("settings.auth.gitSecretsDescription")}
        </p>
      </div>
      <AuthSectionError id="git-secrets" message={error} />
      <GitSecretCreateForm
        enabled={enabled}
        busy={busy}
        provider={provider}
        host={host}
        token={token}
        onProviderChange={handleProviderChange}
        onHostChange={setHost}
        onTokenChange={setToken}
        onSubmit={(e) => void handleSave(e)}
      />
      <GitSecretsList
        secrets={secrets}
        loading={loading}
        disabled={!enabled || busy}
        onDelete={(s) => void handleDelete(s)}
      />
    </section>
  );
}
