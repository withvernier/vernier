import { Plus, Trash2, Users } from "lucide-react";
import * as React from "react";
import {
  deleteProjectMember,
  formatAuthManagementError,
  isProjectMemberRole,
  listProjectMembers,
  type ProjectMemberRole,
  type ProjectMemberSummary,
  upsertProjectMember,
} from "@/api/desk/auth-management";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { t as translate, useT } from "@/lib/i18n";
import {
  AUTH_SELECT_CLS,
  AuthSectionError,
  MEMBER_ROLES,
  useAuthManagedList,
} from "./settings-auth-shared";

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
  const t = useT();
  if (loading) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.membersLoading")}
      </p>
    );
  }
  if (members.length === 0) {
    return (
      <p className="text-[11px] text-muted-foreground">
        {t("settings.auth.membersEmpty")}
      </p>
    );
  }
  return (
    <ul
      data-members-list="true"
      className="divide-y divide-border-subtle rounded-lg border border-border-subtle"
    >
      {members.map((member) => (
        <li
          key={member.actor_id}
          data-member-row={member.actor_id}
          className="flex items-center justify-between gap-2 px-2.5 py-1.5 text-[11px]"
        >
          <div className="min-w-0">
            <div className="truncate font-medium text-foreground">
              {member.display_name}
            </div>
            <div className="truncate font-mono text-[10.5px] text-muted-foreground">
              {member.login ? `@${member.login}` : member.email || member.actor_id}
            </div>
          </div>
          <div className="flex shrink-0 items-center gap-1.5">
            <select
              aria-label={t("settings.auth.memberRoleAria", {
                name: member.display_name,
              })}
              value={member.role}
              disabled={!enabled || busyActor === member.actor_id}
              onChange={(e) => {
                if (isProjectMemberRole(e.target.value)) {
                  onRoleChange(member.actor_id, e.target.value);
                }
              }}
              data-member-role-select={member.actor_id}
              className={AUTH_SELECT_CLS}
            >
              {MEMBER_ROLES.map((r) => (
                <option key={r} value={r}>
                  {r}
                </option>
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
              <span>{t("settings.auth.delete")}</span>
            </Button>
          </div>
        </li>
      ))}
    </ul>
  );
}

function ProjectMemberAddForm({
  enabled,
  busy,
  actorId,
  role,
  onActorIdChange,
  onRoleChange,
  onSubmit,
}: {
  enabled: boolean;
  busy: boolean;
  actorId: string;
  role: ProjectMemberRole;
  onActorIdChange: (next: string) => void;
  onRoleChange: (next: ProjectMemberRole) => void;
  onSubmit: (e: React.FormEvent) => void;
}) {
  const t = useT();
  return (
    <form
      onSubmit={onSubmit}
      data-member-add-form="true"
      className="flex flex-wrap items-center gap-1.5"
    >
      <Input
        value={actorId}
        disabled={!enabled || busy}
        onChange={(e) => onActorIdChange(e.target.value)}
        placeholder={t("settings.auth.memberActorPlaceholder")}
        data-member-actor-input="true"
        className="h-7.5 min-w-[160px] flex-1 font-mono text-[11.5px]"
      />
      <select
        aria-label={t("settings.auth.memberNewRoleAria")}
        value={role}
        disabled={!enabled || busy}
        onChange={(e) => {
          if (isProjectMemberRole(e.target.value)) {
            onRoleChange(e.target.value);
          }
        }}
        data-member-add-role="true"
        className={AUTH_SELECT_CLS}
      >
        {MEMBER_ROLES.map((r) => (
          <option key={r} value={r}>
            {r}
          </option>
        ))}
      </select>
      <Button
        type="submit"
        variant="outline"
        size="xs"
        data-member-add-submit="true"
        disabled={!enabled || busy || !actorId.trim()}
      >
        <Plus className="size-3" />
        <span>{t("settings.auth.add")}</span>
      </Button>
    </form>
  );
}

export function ProjectMembersBlock({ enabled }: { enabled: boolean }) {
  const t = useT();
  const {
    items: members,
    setItems: setMembers,
    loading,
    error,
    setError,
    reload,
  } = useAuthManagedList({
    enabled,
    scope: "members",
    load: listProjectMembers,
    loadErrorKey: "settings.auth.membersLoadError",
  });
  const [busyActor, setBusyActor] = React.useState<string | null>(null);
  const [newActorId, setNewActorId] = React.useState("");
  const [newRole, setNewRole] = React.useState<ProjectMemberRole>("member");

  const handleRoleChange = async (actorId: string, nextRole: ProjectMemberRole) => {
    if (!enabled || busyActor) return;
    setBusyActor(actorId);
    setError(null);
    try {
      await upsertProjectMember(actorId, nextRole);
      setMembers((prev) =>
        prev.map((m) => (m.actor_id === actorId ? { ...m, role: nextRole } : m)),
      );
    } catch (err) {
      setError(
        formatAuthManagementError(err, "members", translate("settings.auth.membersUpdateError")),
      );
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
      reload();
    } catch (err) {
      setError(
        formatAuthManagementError(err, "members", translate("settings.auth.membersAddError")),
      );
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
      setError(
        formatAuthManagementError(err, "members", translate("settings.auth.membersDeleteError")),
      );
    } finally {
      setBusyActor(null);
    }
  };

  return (
    <section
      data-settings-members-block="true"
      className="space-y-2.5 border-t border-border-subtle pt-3.5"
    >
      <div className="flex items-center gap-1.5 text-[11.5px] font-semibold text-foreground">
        <Users className="size-3.5 text-muted-foreground" />
        <span>{t("settings.auth.membersTitle")}</span>
      </div>
      <AuthSectionError id="members" message={error} />
      <ProjectMemberAddForm
        enabled={enabled}
        busy={Boolean(busyActor)}
        actorId={newActorId}
        role={newRole}
        onActorIdChange={setNewActorId}
        onRoleChange={setNewRole}
        onSubmit={(e) => void handleAdd(e)}
      />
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
