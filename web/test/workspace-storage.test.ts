import { afterEach, expect, it } from "bun:test";
import { toast } from "sonner";
import {
  TRAIL_TTL_MS,
  loadWorkspaceRecovery,
  patchWorkspaceRecovery,
  saveChiefChatDraft,
  saveStreamFilters,
  workspaceStorageKey,
} from "@/app/trail-storage";
import { t } from "@/lib/i18n";
import { overrideGlobals } from "./with-window";

let cleanup: (() => void) | undefined;
afterEach(() => cleanup?.());

function simulateStorage(project: string) {
  const values = new Map<string, string>();
  const faults = { read: false, write: false };
  const key = workspaceStorageKey("live", project);
  const original = toast.warning;
  const warnings: unknown[] = [];
  toast.warning = (message) => warnings.push(message);
  const restore = overrideGlobals({
    localStorage: {
      getItem(id: string) {
        if (faults.read) throw new DOMException("private", "SecurityError");
        return values.get(id) ?? null;
      },
      setItem(id: string, value: string) {
        if (faults.write) throw new DOMException("private", "QuotaExceededError");
        values.set(id, value);
      },
    },
  });
  cleanup = () => { toast.warning = original; restore(); };
  return { values, key, faults, warnings };
}

it("preserves drafts and filters through quota errors and retries without crossing workspaces", () => {
  const { values, key, faults, warnings } = simulateStorage("quota");
  faults.write = true;
  saveChiefChatDraft("live", "draft", "quota");
  saveStreamFilters("live", { query: "open" }, "QUOTA");
  expect(values.has(key)).toBe(false);
  expect(loadWorkspaceRecovery("live", "quota").chiefChatDraft).toBe("draft");
  expect(loadWorkspaceRecovery("demo", "quota").chiefChatDraft).toBe("");
  expect(loadWorkspaceRecovery("live", "other").chiefChatDraft).toBe("");
  expect(warnings.length).toBe(1);
  expect(warnings[0]).toBe(t("workspace.storageUnavailable"));
  faults.write = false;
  saveStreamFilters("live", { risks: ["high"] }, "quota");
  const saved = JSON.parse(values.get(key)!);
  expect(saved.chiefChatDraft).toBe("draft");
  expect(saved.streamFilters.query).toBe("open");
  expect(saved.streamFilters.risks).toEqual(["high"]);
  values.delete(key);
  expect(loadWorkspaceRecovery("live", "quota").chiefChatDraft).toBe("");
});

it("never overwrites unread state, then merges only the edits made while blocked", () => {
  const { values, key, faults } = simulateStorage("blocked");
  saveStreamFilters("live", { query: "preserve", scope: "pending" }, "blocked");
  const before = values.get(key);
  faults.read = true;
  saveChiefChatDraft("live", "offline", "blocked");
  saveStreamFilters("live", { levels: ["L1"] }, "blocked");
  expect(values.get(key)).toBe(before);
  faults.read = false;
  const restored = loadWorkspaceRecovery("live", "blocked");
  expect(restored.chiefChatDraft).toBe("offline");
  expect(restored.streamFilters).toEqual({ query: "preserve", scope: "pending", levels: ["L1"], risks: [] });
  expect(JSON.parse(values.get(key)!).chiefChatDraft).toBe("offline");
});

it("expires unsaved data and recovers after malformed JSON without echoing private text", () => {
  const { values, key, faults, warnings } = simulateStorage("expired");
  faults.write = true;
  saveChiefChatDraft("live", "private", "expired", 1);
  faults.write = false;
  values.set(key, "{private");
  const now = TRAIL_TTL_MS + 2;
  expect(loadWorkspaceRecovery("live", "expired", now).chiefChatDraft).toBe("");
  expect(warnings.at(-1)).toBe(t("workspace.invalidSnapshot"));
  expect(JSON.stringify(warnings)).not.toContain("private");
  patchWorkspaceRecovery("live", { chiefChatDraft: "new" }, "expired", now);
  expect(JSON.parse(values.get(key)!).chiefChatDraft).toBe("new");
});

it("discards a damaged tab without dropping other tabs or the draft", () => {
  const { values, key } = simulateStorage("sheet");
  const good = { kind: "doc", id: "doc:test", docQuery: "test" };
  values.set(key, JSON.stringify({
    chiefChatDraft: "text",
    activeRoot: "doc:test",
    trails: { "doc:test": { sheets: [null, { kind: "diff", id: "bad" }, good], focusedId: "bad" } },
  }));
  const restored = loadWorkspaceRecovery("live", "sheet");
  expect(restored.chiefChatDraft).toBe("text");
  expect(restored.trails["doc:test"].sheets).toEqual([good]);
  expect(restored.trails["doc:test"].focusedId).toBe("doc:test");
});
