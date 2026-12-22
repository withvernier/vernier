import { AlertTriangle, Lock, Plus, Trash2, Users } from "lucide-react";
import * as React from "react";
import {
  defaultGitHostForProvider,
  deleteGitSecret,
  deleteProjectMember,
  formatAuthManagementError,
  type GitSecretProvider,
  type GitSecretSummary,
  listGitSecrets,
  listProjectMembers,
  type ProjectMemberRole,
  type ProjectMemberSummary,
  saveGitSecret,
  upsertProjectMember,
} from "@/api/desk/auth-management";
import { formatAuthProviderName } from "@/api/desk/capabilities";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { formatShortDate, getLocale } from "@/lib/i18n";

export const AUTH_SELECT_CLS =
  "h-7.5 rounded-lg border border-border bg-surface px-2 text-[11.5px] text-foreground outline-none focus:border-border-strong disabled:opacity-55";

const MEMBER_ROLES: readonly ProjectMemberRole[] = [
  "admin",
  "maintainer",
  "member",
  "viewer",
];

export function formatAuthCompactDate(iso?: string | null): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  return formatShortDate(d, getLocale()) || iso.slice(0, 10);
}

export function AuthSectionError({ id, message }: { id: string; message: string | null }) {
  if (!message) return null;
  return (
    <div
      role="alert"
      data-auth-section-error={id}
      className="flex items-start gap-1.5 rounded-lg border border-danger-border/75 bg-danger-bg/45 px-2.5 py-1.5 text-[11px] text-danger-fg"
    >
      <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
      <span className="break-words">{message}</span>
    </div>
  );
}

function sameGitSecret(a: GitSecretSummary, b: GitSecretSummary): boolean {
  return a.provider === b.provider && a.host === b.host && a.scope_kind === b.scope_kind;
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
  if (loading) return <p className="text-[11px] text-muted-foreground">Загрузка секретов…</p>;
  if (secrets.length === 0) {
    return <p className="text-[11px] text-muted-foreground">Сохранённых Git-секретов нет.</p>;
  }
  return (
    <ul data-git-secrets-list="true" className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
      {secrets.map((secret) => {
        const key = `${secret.provider}:${secret.host}:${secret.scope_kind}`;
        return (
          <li
            key={key}
            data-git-secret-row={key}
            className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
          >
            <div className="min-w-0 flex flex-wrap items-center gap-1.5">
              <Badge variant="neutral">{formatAuthProviderName(secret.provider)}</Badge>
              <span className="truncate font-mono text-foreground">{secret.host}</span>
              <Badge variant="outline" mono>{secret.scope_kind}</Badge>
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
              <span>Удалить</span>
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
  return (
    <form onSubmit={onSubmit} data-git-secret-form="true" className="flex flex-wrap items-center gap-1.5">
      <select
        aria-label="Git-провайдер"
        value={provider}
        disabled={!enabled || busy}
        onChange={(e) => onProviderChange(e.target.value as GitSecretProvider)}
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
        placeholder="Токен провайдера"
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
        Сохранить
      </Button>
    </form>
  );
}

export function GitSecretsBlock({ enabled }: { enabled: boolean }) {
  const [secrets, setSecrets] = React.useState<GitSecretSummary[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [busy, setBusy] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [provider, setProvider] = React.useState<GitSecretProvider>("github");
  const [host, setHost] = React.useState("github.com");
  const [token, setToken] = React.useState("");

  const loadSecrets = React.useCallback(async () => {
    if (!enabled) return;
    setLoading(true);
    setError(null);
    try {
      setSecrets(await listGitSecrets());
    } catch (err) {
      setError(formatAuthManagementError(err, "git-secrets", "Не удалось загрузить Git-секреты."));
    } finally {
      setLoading(false);
    }
  }, [enabled]);

  React.useEffect(() => {
    void loadSecrets();
  }, [loadSecrets]);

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
      const saved = await saveGitSecret({ provider, host, scope_kind: "pr_publish", token });
      setToken("");
      if (saved) {
        setSecrets((prev) => [saved, ...prev.filter((s) => !sameGitSecret(s, saved))]);
      } else {
        await loadSecrets();
      }
    } catch (err) {
      setError(formatAuthManagementError(err, "git-secrets", "Не удалось сохранить Git-секрет."));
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
      setError(formatAuthManagementError(err, "git-secrets", "Не удалось удалить Git-секрет."));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section data-settings-git-secrets-block="true" className="space-y-2.5 border-t border-border-subtle pt-3.5">
      <div className="space-y-0.5">
        <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
          <Lock className="size-3.5 text-muted-foreground" />
          <span>Git-секреты для prpublish</span>
        </div>
        <p className="text-[11px] text-muted-foreground">
          Зашифрованные scoped-токены для публикации PR. Сохранённые значения не отображаются.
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

function ProjectMembersList({
  members,
  loading,
  enabled,
  busyActor,
  onRoleChange,
  onDelete,
}: {
  members: ProjectMemberSummary[];
  loading: boolean;
  enabled: boolean;
  busyActor: string | null;
  onRoleChange: (actorId: string, role: ProjectMemberRole) => void;
  onDelete: (actorId: string) => void;
}) {
  if (loading) return <p className="text-[11px] text-muted-foreground">Загрузка участников…</p>;
  if (members.length === 0) {
    return <p className="text-[11px] text-muted-foreground">Участники проекта не назначены.</p>;
  }
  return (
    <ul data-members-list="true" className="divide-y divide-border-subtle rounded-lg border border-border-subtle">
      {members.map((member) => (
        <li
          key={member.actor_id}
          data-member-row={member.actor_id}
          className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
        >
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">{member.display_name}</div>
            <div className="truncate font-mono text-[10.5px] text-muted-foreground">
              {member.login ? `@${member.login}` : member.email || member.actor_id}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <select
              aria-label={`Роль для ${member.display_name}`}
              value={member.role}
              disabled={!enabled || busyActor === member.actor_id}
              onChange={(e) => onRoleChange(member.actor_id, e.target.value as ProjectMemberRole)}
              data-member-role-select={member.actor_id}
              className={AUTH_SELECT_CLS}
            >
              {MEMBER_ROLES.map((r) => (
                <option key={r} value={r}>{r}</option>
              ))}
            </select>
            <Button
              type="button"
              variant="ghost"
              size="xs"
              data-member-delete={member.actor_id}
              disabled={!enabled || busyActor === member.actor_id}
              onClick={() => onDelete(member.actor_id)}
            >
              <Trash2 className="size-3" />
              <span>Удалить</span>
            </Button>
          </div>
        </li>
      ))}
    </ul>
  );
}

export function ProjectMembersBlock({ enabled }: { enabled: boolean }) {
  const [members, setMembers] = React.useState<ProjectMemberSummary[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [busyActor, setBusyActor] = React.useState<string | null>(null);
  const [error, setError] = React.useState<string | null>(null);
  const [newActorId, setNewActorId] = React.useState("");
  const [newRole, setNewRole] = React.useState<ProjectMemberRole>("member");

  const loadMembers = React.useCallback(async () => {
    if (!enabled) return;
    setLoading(true);
    setError(null);
    try {
      setMembers(await listProjectMembers());
    } catch (err) {
      setError(formatAuthManagementError(err, "members", "Не удалось загрузить участников."));
    } finally {
      setLoading(false);
    }
  }, [enabled]);

  React.useEffect(() => {
    void loadMembers();
  }, [loadMembers]);

  const handleRoleChange = async (actorId: string, nextRole: ProjectMemberRole) => {
    if (!enabled || busyActor) return;
    setBusyActor(actorId);
    setError(null);
    try {
      await upsertProjectMember(actorId, nextRole);
      setMembers((prev) => prev.map((m) => (m.actor_id === actorId ? { ...m, role: nextRole } : m)));
    } catch (err) {
      setError(formatAuthManagementError(err, "members", "Не удалось обновить роль участника."));
    } finally {
      setBusyActor(null);
    }
  };

  const handleAdd = async (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = newActorId.trim();
    if (!enabled || busyActor || !cleaned) return;
    setBusyActor(cleaned);
    setError(null);
    try {
      await upsertProjectMember(cleaned, newRole);
      setNewActorId("");
      await loadMembers();
    } catch (err) {
      setError(formatAuthManagementError(err, "members", "Не удалось добавить участника."));
    } finally {
      setBusyActor(null);
    }
  };

  const handleDelete = async (actorId: string) => {
    if (!enabled || busyActor) return;
    setBusyActor(actorId);
    setError(null);
    try {
      await deleteProjectMember(actorId);
      setMembers((prev) => prev.filter((m) => m.actor_id !== actorId));
    } catch (err) {
      setError(formatAuthManagementError(err, "members", "Не удалось удалить участника."));
    } finally {
      setBusyActor(null);
    }
  };

  return (
    <section data-settings-members-block="true" className="space-y-2.5 border-t border-border-subtle pt-3.5">
      <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
        <Users className="size-3.5 text-muted-foreground" />
        <span>Участники проекта</span>
      </div>
      <AuthSectionError id="members" message={error} />
      <form onSubmit={(e) => void handleAdd(e)} data-member-add-form="true" className="flex flex-wrap items-center gap-1.5">
        <Input
          value={newActorId}
          disabled={!enabled || Boolean(busyActor)}
          onChange={(e) => setNewActorId(e.target.value)}
          placeholder="actor_id (например, usr:0195...)"
          data-member-actor-input="true"
          className="h-7.5 min-w-[160px] flex-1 font-mono text-[11.5px]"
        />
        <select
          aria-label="Роль нового участника"
          value={newRole}
          disabled={!enabled || Boolean(busyActor)}
          onChange={(e) => setNewRole(e.target.value as ProjectMemberRole)}
          data-member-add-role="true"
          className={AUTH_SELECT_CLS}
        >
          {MEMBER_ROLES.map((r) => (
            <option key={r} value={r}>{r}</option>
          ))}
        </select>
        <Button
          type="submit"
          variant="outline"
          size="xs"
          data-member-add-submit="true"
          disabled={!enabled || Boolean(busyActor) || !newActorId.trim()}
        >
          <Plus className="size-3" />
          <span>Добавить</span>
        </Button>
      </form>
      <ProjectMembersList
        members={members}
        loading={loading}
        enabled={enabled}
        busyActor={busyActor}
        onRoleChange={(actorId, role) => void handleRoleChange(actorId, role)}
        onDelete={(actorId) => void handleDelete(actorId)}
      />
    </section>
  );
}
