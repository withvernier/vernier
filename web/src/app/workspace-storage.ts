import { toast } from "sonner";
import { t } from "@/lib/i18n";
import type { WorkspaceRecoveryPatch } from "./trail-storage";

interface PendingSave {
  patch: WorkspaceRecoveryPatch;
  updatedAt: number;
}

// Keep only unsaved changes in this tab. The next update can merge them with
// the stored snapshot even if a previous read failed before seeing that snapshot.
const pending = new Map<string, PendingSave>();
const warned = new Set<string>();
const corrupt = new Set<string>();

function warnOnce(key: string) {
  if (warned.has(key)) return;
  warned.add(key);
  toast.warning(t("workspace.storageUnavailable"), { id: "workspace-storage" });
}

export function readWorkspace(key: string, legacyKey: string | undefined, cutoff: number) {
  for (const [id, save] of pending) {
    if (save.updatedAt < cutoff) pending.delete(id);
  }
  const patch = pending.get(key)?.patch;
  try {
    const storage = globalThis.localStorage;
    if (!storage) {
      if (typeof window !== "undefined") warnOnce(key);
      return { patch };
    }
    const raw = storage.getItem(key);
    const legacy = raw == null && legacyKey != null;
    const value = legacy ? storage.getItem(legacyKey) : raw;
    if (value == null) {
      corrupt.delete(key);
      return { storage, patch };
    }
    try {
      const snapshot: unknown = JSON.parse(value);
      if (!snapshot || typeof snapshot !== "object" || Array.isArray(snapshot)) throw new TypeError();
      corrupt.delete(key);
      return { storage, patch, legacy, snapshot };
    } catch {
      if (!corrupt.has(key)) toast.warning(t("workspace.invalidSnapshot"), { id: "workspace-invalid" });
      corrupt.add(key);
      return { storage, patch };
    }
  } catch {
    warnOnce(key);
    return { patch };
  }
}

export function writeWorkspace(
  storage: Storage | undefined,
  key: string,
  snapshot: WorkspaceRecoveryPatch & { updatedAt: number },
  patch: WorkspaceRecoveryPatch,
) {
  if (storage) {
    try {
      storage.setItem(key, JSON.stringify(snapshot));
      pending.delete(key);
      warned.delete(key);
      corrupt.delete(key);
      return;
    } catch {
      warnOnce(key);
    }
  }
  if (storage || warned.has(key)) {
    pending.set(key, { patch, updatedAt: snapshot.updatedAt });
  }
}
