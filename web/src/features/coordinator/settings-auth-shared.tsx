import { AlertTriangle } from "lucide-react";
import * as React from "react";
import {
  type AuthManagementScope,
  formatAuthManagementError,
  type ProjectMemberRole,
} from "@/api/desk/auth-management";
import {
  formatShortDate,
  getLocale,
  type MessageKey,
  t as translate,
} from "@/lib/i18n";

export const AUTH_SELECT_CLS =
  "h-7.5 rounded-lg border border-border bg-surface px-2 text-[11.5px] text-foreground outline-none focus:border-border-strong disabled:opacity-55";

export const MEMBER_ROLES: readonly ProjectMemberRole[] = [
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

export function useAuthManagedList<T>(opts: {
  enabled: boolean;
  scope: AuthManagementScope;
  load: () => Promise<T[]>;
  loadErrorKey: MessageKey;
}) {
  const [items, setItems] = React.useState<T[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [error, setError] = React.useState<string | null>(null);
  const [reloadSeq, setReloadSeq] = React.useState(0);
  const loadRef = React.useRef(opts.load);
  loadRef.current = opts.load;

  React.useEffect(() => {
    if (!opts.enabled) return;
    let cancelled = false;
    setLoading(true);
    setError(null);
    void loadRef
      .current()
      .then((list) => {
        if (!cancelled) setItems(list);
      })
      .catch((err) => {
        if (!cancelled) {
          setError(
            formatAuthManagementError(err, opts.scope, translate(opts.loadErrorKey)),
          );
        }
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
  }, [opts.enabled, opts.scope, opts.loadErrorKey, reloadSeq]);

  const reload = React.useCallback(() => setReloadSeq((n) => n + 1), []);
  return { items, setItems, loading, error, setError, reload };
}

export function AuthSectionError({
  id,
  message,
}: {
  id: string;
  message: string | null;
}) {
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
