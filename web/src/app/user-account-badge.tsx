import { LogOut, Mail, User } from "lucide-react";
import { logoutSession } from "@/api/desk/auth-session";
import {
  formatAuthProviderName,
  setCurrentUserSnapshot,
  useCurrentUserSnapshot,
  useServerCapabilitiesSnapshot,
  type CurrentUser,
} from "@/api/desk/capabilities";
import { Badge } from "@/components/ui/badge";
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from "@/components/ui/menu";
import { useT } from "@/lib/i18n";

export interface UserAccountBadgeProps {
  user?: CurrentUser | null;
  isRemote?: boolean;
  onLogout?: () => Promise<void> | void;
}

export function UserAccountBadgeMenuBody({
  user,
  onLogout,
}: {
  user: CurrentUser;
  onLogout: () => void;
}) {
  const t = useT();
  const displayName = user.display_name || user.login || user.actor_id;
  const email = user.email?.trim() || user.git_email?.trim() || "";
  const providerLabel = user.provider ? formatAuthProviderName(user.provider) : "";

  return (
    <>
      <div className="space-y-1 px-2.5 py-2">
        <div className="flex items-center justify-between gap-2">
          <span className="truncate text-[12px] font-semibold text-foreground">
            {displayName}
          </span>
          {user.role && (
            <Badge
              variant="outline"
              mono
              data-user-role={user.role}
              className="h-4 px-1.5 py-0 text-[9.5px]"
            >
              {user.role}
            </Badge>
          )}
        </div>
        {(user.login || providerLabel) && (
          <div className="flex items-center gap-1.5 text-[11px] text-muted-foreground">
            <User className="size-3 shrink-0" />
            {user.login && (
              <span data-user-login="true" className="truncate">
                @{user.login}
              </span>
            )}
            {providerLabel && (
              <Badge
                variant="neutral"
                data-user-provider={user.provider}
                className="ml-auto h-4 px-1.5 py-0 text-[9.5px]"
              >
                {providerLabel}
              </Badge>
            )}
          </div>
        )}
        {email && (
          <div
            data-user-email="true"
            className="flex items-center gap-1.5 text-[11px] text-muted-foreground truncate"
          >
            <Mail className="size-3 shrink-0" />
            <span className="truncate">{email}</span>
          </div>
        )}
      </div>
      <MenuSeparator />
      <MenuItem data-user-logout="true" onClick={onLogout}>
        <LogOut />
        <span>{t("auth.signOut")}</span>
      </MenuItem>
    </>
  );
}

function userInitials(user: CurrentUser): string {
  const source = (user.display_name || user.login || user.actor_id).trim();
  if (!source) return "U";
  const parts = source.split(/\s+/).filter(Boolean);
  if (parts.length >= 2) {
    return `${parts[0][0] ?? ""}${parts[1][0] ?? ""}`.toUpperCase();
  }
  return source.slice(0, 2).toUpperCase();
}

export function UserAccountBadge({
  user: propUser,
  isRemote: propIsRemote,
  onLogout,
}: UserAccountBadgeProps) {
  const t = useT();
  const storeUser = useCurrentUserSnapshot();
  const capabilities = useServerCapabilitiesSnapshot();
  const user = propUser !== undefined ? propUser : storeUser;
  const remoteMode = propIsRemote ?? capabilities.mode === "remote";

  if (!user?.authenticated || !remoteMode) return null;

  const displayName = user.display_name || user.login || user.actor_id;

  const handleLogout = async () => {
    if (onLogout) {
      await onLogout();
      return;
    }
    await logoutSession();
    setCurrentUserSnapshot(null);
  };

  return (
    <Menu>
      <MenuTrigger
        render={
          <button
            type="button"
            data-user-account-badge="true"
            aria-label={t("auth.userProfileAria", { name: displayName })}
            className="inline-flex h-7 max-w-[160px] shrink-0 items-center gap-1.5 rounded-xl border border-border-subtle/80 bg-surface-subtle/50 px-2 text-[11.5px] font-medium text-foreground hover:bg-surface-hover transition-colors cursor-pointer"
          >
            <span className="flex size-4 shrink-0 items-center justify-center rounded-full bg-primary/15 text-[9.5px] font-semibold text-foreground">
              {userInitials(user)}
            </span>
            <span className="hidden lg:inline truncate">{displayName}</span>
          </button>
        }
      />
      <MenuContent align="end" className="min-w-[220px]">
        <UserAccountBadgeMenuBody
          user={user}
          onLogout={() => void handleLogout()}
        />
      </MenuContent>
    </Menu>
  );
}
