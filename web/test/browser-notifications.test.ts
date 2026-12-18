import { describe, expect, it } from "bun:test";
import type { DeskInboxItem } from "@/api/use-desk-data";
import {
  createMacosNotificationTracker,
  macosNotificationKey,
  type MacosNotifyDismissPayload,
  type MacosNotifyPayload,
} from "@/app/use-macos-bridge";
import {
  STORAGE_NOTIFY,
  createBrowserNotificationTracker,
  extractPendingNotificationCandidates,
  formatBrowserNotification,
  getNotificationPermission,
  isEffectiveNotifyEnabled,
  readNotifyPreference,
  toggleBrowserNotifications,
  type BrowserNotificationConstructor,
  type BrowserNotificationInstance,
  type PendingNotificationCandidate,
  type StorageLike,
} from "@/lib/browser-notifications";
import type { DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";

interface RecordedNotification {
  title: string;
  options?: NotificationOptions;
  closed: boolean;
  instance: BrowserNotificationInstance;
}

function createFakeNotificationApi(
  initialPermission: NotificationPermission = "granted",
  nextPermission: NotificationPermission = initialPermission,
) {
  let permission: NotificationPermission = initialPermission;
  let requestCalls = 0;
  const created: RecordedNotification[] = [];

  class FakeNotification implements BrowserNotificationInstance {
    static get permission(): NotificationPermission {
      return permission;
    }

    static async requestPermission(): Promise<NotificationPermission> {
      requestCalls += 1;
      permission = nextPermission;
      return permission;
    }

    onclick: ((ev?: unknown) => unknown) | null = null;
    private record: RecordedNotification;

    constructor(title: string, options?: NotificationOptions) {
      this.record = {
        title,
        options,
        closed: false,
        instance: this,
      };
      created.push(this.record);
    }

    close() {
      this.record.closed = true;
    }
  }

  return {
    api: FakeNotification as unknown as BrowserNotificationConstructor,
    created,
    getRequestCalls: () => requestCalls,
    setPermission: (next: NotificationPermission) => {
      permission = next;
    },
  };
}

function createMemoryStorage(initial: Record<string, string> = {}): StorageLike & {
  data: Record<string, string>;
} {
  const data = { ...initial };
  return {
    data,
    getItem(key: string) {
      return key in data ? data[key] : null;
    },
    setItem(key: string, value: string) {
      data[key] = value;
    },
  };
}

function makeInboxItem(
  overrides: Partial<DeskInboxItem> & { id: string; task: string; level: DecisionLevel },
): DeskInboxItem {
  return {
    id: overrides.id,
    task: overrides.task,
    title: overrides.title ?? `Задача ${overrides.task}`,
    kind: overrides.kind ?? "review",
    level: overrides.level,
    risk: overrides.risk ?? "low",
    riskReason: overrides.riskReason ?? "Ожидает решения",
    unread: overrides.unread ?? true,
    status: overrides.status ?? "pending",
    author: overrides.author ?? "Vernier",
    time: overrides.time ?? "сейчас",
    summary: overrides.summary ?? "Краткое описание элемента",
    body: overrides.body ?? ["Подробности"],
    messages: overrides.messages ?? [],
    unblocks: overrides.unblocks ?? [],
    paths: overrides.paths ?? [],
    timeline: overrides.timeline ?? [],
    part: overrides.part,
    liveRef: overrides.liveRef,
  };
}

function makePendingEntity(
  overrides: Partial<StreamEntity> & { id: string; code: string; level: DecisionLevel },
): StreamEntity {
  return {
    id: overrides.id,
    code: overrides.code,
    number: overrides.number ?? 324,
    title: overrides.title ?? `Сущность ${overrides.code}`,
    kind: overrides.kind ?? "review",
    level: overrides.level,
    risk: overrides.risk ?? "low",
    riskReason: overrides.riskReason ?? "Ожидает проверки",
    origin: overrides.origin ?? "internal",
    isPending: overrides.isPending ?? true,
    state: overrides.state ?? "review",
    closedStatus: overrides.closedStatus ?? null,
    unread: overrides.unread ?? true,
    time: overrides.time ?? "сейчас",
    author: overrides.author ?? "Vernier",
    summary: overrides.summary ?? "Сводка сущности",
    branch: overrides.branch ?? "main",
    sha: overrides.sha,
    parentTaskId: overrides.parentTaskId ?? null,
    paths: overrides.paths ?? [],
    unblocks: overrides.unblocks ?? [],
    openspecFiles: overrides.openspecFiles ?? [],
    parts: overrides.parts ?? [],
    runs: overrides.runs ?? [],
    inputChecks: overrides.inputChecks ?? [],
    history: overrides.history ?? [],
    letters: overrides.letters ?? [],
    timeline: overrides.timeline ?? [],
    markdownBody: overrides.markdownBody ?? "",
    hasConversation: overrides.hasConversation ?? true,
    hasDiff: overrides.hasDiff ?? false,
    liveRef: overrides.liveRef,
    part: overrides.part,
  };
}

describe("browser-notifications: bootstrap, dispatch, deduplication and onclick", () => {
  it("bootstraps safely on first ready snapshot without spamming on open/F5 or scope switch", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();
    const initialCandidates = extractPendingNotificationCandidates([
      makeInboxItem({ id: "live-req-10", task: "VRN-324", level: "L2", part: "R1" }),
      makeInboxItem({ id: "live-merge-abc", task: "VRN-321", level: "L4", kind: "merge" }),
    ]);

    // While snapshot is still loading (ready=false), do not bootstrap or notify
    const loadingRes = tracker.sync({
      ready: false,
      scopeKey: "live:vernier",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });
    expect(loadingRes.bootstrapped).toBe(false);
    expect(loadingRes.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(0);

    // First ready snapshot seeds seen keys silently (no spam on F5)
    const bootRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: initialCandidates,
      enabled: true,
      notificationApi: fake.api,
    });
    expect(bootRes.bootstrapped).toBe(true);
    expect(bootRes.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(0);
    expect(tracker.getSeenCount()).toBe(2);

    // Switching mode/project re-bootstraps silently without spamming demo items
    const demoCandidates = extractPendingNotificationCandidates([
      makeInboxItem({ id: "demo-1", task: "VRN-281", level: "L3", title: "Демо L3" }),
    ]);
    const switchRes = tracker.sync({
      ready: true,
      scopeKey: "demo:vernier",
      candidates: demoCandidates,
      enabled: true,
      notificationApi: fake.api,
    });
    expect(switchRes.bootstrapped).toBe(true);
    expect(switchRes.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(0);
  });

  it("dispatches notifications for new L1-L4 items, deduplicates repeats, and handles onclick navigation", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();

    const baseItems = [
      makeInboxItem({ id: "live-req-1", task: "VRN-300", level: "L2", liveRef: { requestId: 1 } }),
    ];

    // Bootstrap
    tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: extractPendingNotificationCandidates(baseItems),
      enabled: true,
      notificationApi: fake.api,
    });

    // Four new pending items across L1, L2, L3, L4 arrive
    const nextItems = [
      ...baseItems,
      makeInboxItem({
        id: "live-thread-q1",
        task: "VRN-324",
        level: "L1",
        kind: "question",
        title: "Уточнить формат уведомлений",
        summary: "Выбрать вариант заголовка",
        liveRef: { letterId: 410 },
      }),
      makeInboxItem({
        id: "live-req-540",
        task: "VRN-324",
        level: "L2",
        part: "R1",
        title: "Включить браузерные уведомления",
        summary: "Готово к приёмке R1",
        liveRef: { requestId: 540 },
      }),
      makeInboxItem({
        id: "live-thread-crit",
        task: "VRN-325",
        level: "L3",
        kind: "review",
        title: "Критичный гейт контракта",
        summary: "Затронут защищённый контракт",
        liveRef: { letterId: 415 },
      }),
      makeInboxItem({
        id: "live-merge-9f12abc",
        task: "VRN-326",
        level: "L4",
        kind: "merge",
        title: "Слияние feat/vrn-326 → main",
        summary: "Коммитов: 1 · Задачи: VRN-326",
      }),
    ];

    let focusedCount = 0;
    const openedCodes: string[] = [];
    const dispatchRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: extractPendingNotificationCandidates(nextItems),
      enabled: true,
      notificationApi: fake.api,
      focusWindow: () => {
        focusedCount += 1;
      },
      onSelect: (candidate) => {
        openedCodes.push(candidate.code);
      },
    });

    expect(dispatchRes.dispatched).toHaveLength(4);
    expect(fake.created).toHaveLength(4);
    expect(fake.created[0].title).toContain("L1 · VRN-324");
    expect(fake.created[1].title).toContain("L2 · VRN-324 (R1)");
    expect(fake.created[2].title).toContain("L3 · VRN-325");
    expect(fake.created[3].title).toContain("L4 · VRN-326");
    expect(fake.created[1].options?.body).toBe("Готово к приёмке R1");
    expect(fake.created[1].options?.tag).toBe("vrn-desk:live:vernier:live-req-540:req:540");

    // Clicking a notification focuses window, opens the target card, and closes notification
    fake.created[2].instance.onclick?.();
    expect(focusedCount).toBe(1);
    expect(openedCodes).toEqual(["VRN-325"]);
    expect(fake.created[2].closed).toBe(true);

    // Repeating the same snapshot does not send duplicates
    const repeatRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: extractPendingNotificationCandidates(nextItems),
      enabled: true,
      notificationApi: fake.api,
    });
    expect(repeatRes.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(4);

    // New message in the same pending thread (new letterId) DOES trigger a fresh notification
    const updatedThreadItems = nextItems.map((it) =>
      it.id === "live-thread-q1" ? { ...it, liveRef: { letterId: 422 } } : it,
    );
    const followUpRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: extractPendingNotificationCandidates(updatedThreadItems),
      enabled: true,
      notificationApi: fake.api,
    });
    expect(followUpRes.dispatched).toHaveLength(1);
    expect(fake.created).toHaveLength(5);
  });

  it("extracts fallback pending entities, ignores approved/closed items, and prevents burst spam when enabling later", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();

    const approvedInbox = makeInboxItem({
      id: "live-req-old",
      task: "VRN-200",
      level: "L2",
      status: "approved",
    });
    const closedEntity = makePendingEntity({
      id: "VRN-201",
      code: "VRN-201",
      level: "L2",
      isPending: true,
      closedStatus: "closed",
    });
    const fallbackEntity = makePendingEntity({
      id: "VRN-330",
      code: "VRN-330",
      level: "L3",
      title: "Независимый pending элемент",
      summary: "Требует подтверждения",
    });

    const candidates = extractPendingNotificationCandidates(
      [approvedInbox],
      [closedEntity, fallbackEntity],
    );
    expect(candidates).toHaveLength(1);
    expect(candidates[0].code).toBe("VRN-330");

    // Bootstrap empty, then item arrives while notifications are disabled -> recorded in seenKeys without notifying
    tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: [],
      enabled: false,
      notificationApi: fake.api,
    });
    const disabledRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates,
      enabled: false,
      notificationApi: fake.api,
    });
    expect(disabledRes.dispatched).toHaveLength(0);

    // Enabling later must not burst-notify items already observed while disabled
    const enabledRes = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates,
      enabled: true,
      notificationApi: fake.api,
    });
    expect(enabledRes.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(0);
  });
});

describe("browser-notifications: permission sync, revocation and toggle outcomes", () => {
  it("computes effectiveNotifyEnabled honestly against Notification.permission", () => {
    expect(isEffectiveNotifyEnabled(true, "granted")).toBe(true);
    expect(isEffectiveNotifyEnabled(true, "denied")).toBe(false);
    expect(isEffectiveNotifyEnabled(true, "default")).toBe(false);
    expect(isEffectiveNotifyEnabled(true, "unsupported")).toBe(false);
    expect(isEffectiveNotifyEnabled(false, "granted")).toBe(false);
    expect(getNotificationPermission(null)).toBe("unsupported");
  });

  it("handles unsupported, denied, dismissed, granted and toggle-off with clear toasts", async () => {
    const storage = createMemoryStorage();

    // Unsupported browser
    const unsupported = await toggleBrowserNotifications({
      preferenceEnabled: false,
      notificationApi: null,
      storage,
    });
    expect(unsupported.status).toBe("unsupported");
    expect(unsupported.toastKind).toBe("warning");
    expect(unsupported.toastMessage).toContain("не поддерживает");
    expect(readNotifyPreference(storage)).toBe(false);

    // Already denied in browser settings (even if localStorage previously had "1")
    storage.setItem(STORAGE_NOTIFY, "1");
    const deniedApi = createFakeNotificationApi("denied");
    const denied = await toggleBrowserNotifications({
      preferenceEnabled: true,
      notificationApi: deniedApi.api,
      storage,
    });
    expect(denied.status).toBe("denied");
    expect(denied.toastKind).toBe("error");
    expect(denied.toastMessage).toContain("заблокированы");
    expect(deniedApi.getRequestCalls()).toBe(0);
    expect(readNotifyPreference(storage)).toBe(false);

    // User dismisses browser prompt ("default")
    const dismissedApi = createFakeNotificationApi("default", "default");
    const dismissed = await toggleBrowserNotifications({
      preferenceEnabled: false,
      notificationApi: dismissedApi.api,
      storage,
    });
    expect(dismissed.status).toBe("dismissed");
    expect(dismissed.toastKind).toBe("info");
    expect(dismissedApi.getRequestCalls()).toBe(1);
    expect(readNotifyPreference(storage)).toBe(false);

    // User denies inside browser prompt ("default" -> "denied")
    const promptDeniedApi = createFakeNotificationApi("default", "denied");
    const promptDenied = await toggleBrowserNotifications({
      preferenceEnabled: false,
      notificationApi: promptDeniedApi.api,
      storage,
    });
    expect(promptDenied.status).toBe("denied");
    expect(promptDenied.toastKind).toBe("error");
    expect(promptDenied.toastMessage).toContain("отклонил");

    // User grants permission -> enables & persists "1"
    const grantApi = createFakeNotificationApi("default", "granted");
    const enabled = await toggleBrowserNotifications({
      preferenceEnabled: false,
      notificationApi: grantApi.api,
      storage,
    });
    expect(enabled.status).toBe("enabled");
    expect(enabled.permission).toBe("granted");
    expect(enabled.toastKind).toBe("success");
    expect(readNotifyPreference(storage)).toBe(true);

    // Clicking again while enabled turns notifications off cleanly
    const disabled = await toggleBrowserNotifications({
      preferenceEnabled: true,
      notificationApi: grantApi.api,
      storage,
    });
    expect(disabled.status).toBe("disabled");
    expect(disabled.toastKind).toBe("info");
    expect(readNotifyPreference(storage)).toBe(false);
  });

  it("detects runtime permission revocation during sync and formats long titles safely", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();

    tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });

    // Permission is revoked in browser settings before next pending item arrives
    fake.setPermission("denied");
    const candidate: PendingNotificationCandidate = {
      key: "live-req-900",
      code: "VRN-900",
      level: "L2",
      title: "Очень длинный заголовок ".repeat(10),
      summary: "   Много   пробелов\nи переносов   ",
    };

    const res = tracker.sync({
      ready: true,
      scopeKey: "live:vernier",
      candidates: [candidate],
      enabled: true,
      notificationApi: fake.api,
    });
    expect(res.permissionRevoked).toBe(true);
    expect(res.permission).toBe("denied");
    expect(res.dispatched).toHaveLength(0);
    expect(fake.created).toHaveLength(0);

    const formatted = formatBrowserNotification(candidate, "live:vernier");
    expect(formatted.title.length).toBeLessThanOrEqual(120);
    expect(formatted.title.endsWith("…")).toBe(true);
    expect(formatted.body).toBe("Много пробелов и переносов");
    expect(formatted.tag).toBe("vrn-desk:live:vernier:live-req-900");
  });
});

describe("browser-notifications: auto-dismiss on resolution, scope change, and reset", () => {
  it("closes open Notification instances when candidates stop being pending, on scope change, and on reset", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();
    const sync = (scopeKey: string, items: DeskInboxItem[], enabled = true) =>
      tracker.sync({ ready: true, scopeKey, candidates: extractPendingNotificationCandidates(items), enabled, notificationApi: fake.api });

    sync("live:vernier", []);
    const itemA = makeInboxItem({ id: "live-req-701", task: "VRN-701", level: "L2", liveRef: { requestId: 701 } });
    const itemB = makeInboxItem({ id: "live-thread-702", task: "VRN-702", level: "L1", liveRef: { letterId: 702 } });

    const first = sync("live:vernier", [itemA, itemB]);
    expect(first.dispatched).toHaveLength(2);
    expect(tracker.getOpenCount()).toBe(2);
    expect(fake.created.map((c) => c.closed)).toEqual([false, false]);

    // Approving itemA closes only itemA's notification
    const resolvedA = sync("live:vernier", [{ ...itemA, status: "approved" }, itemB]);
    expect(resolvedA.dismissed).toEqual(["live-req-701:req:701"]);
    expect(fake.created.map((c) => c.closed)).toEqual([true, false]);
    expect(tracker.getOpenCount()).toBe(1);

    // Resolving itemB even while notifications are disabled still closes its open banner
    const resolvedB = sync("live:vernier", [], false);
    expect(resolvedB.dismissed).toEqual(["live-thread-702:msg:702"]);
    expect(fake.created[1].closed).toBe(true);
    expect(tracker.getOpenCount()).toBe(0);

    // Scope change closes open notifications from the previous scope
    const itemC = makeInboxItem({ id: "live-req-801", task: "VRN-801", level: "L2", liveRef: { requestId: 801 } });
    sync("live:vernier", [itemC]);
    expect(fake.created[2].closed).toBe(false);
    const switched = sync("demo:vernier", []);
    expect(switched.bootstrapped).toBe(true);
    expect(switched.dismissed).toEqual(["live-req-801:req:801"]);
    expect(fake.created[2].closed).toBe(true);
    expect(tracker.getOpenCount()).toBe(0);

    // reset() closes all open notifications and clears seen keys
    const itemD = makeInboxItem({ id: "demo-req-802", task: "VRN-802", level: "L3", liveRef: { requestId: 802 } });
    sync("demo:vernier", [itemD]);
    expect(fake.created[3].closed).toBe(false);
    tracker.reset();
    expect(fake.created[3].closed).toBe(true);
    expect(tracker.getOpenCount()).toBe(0);
    expect(tracker.getSeenCount()).toBe(0);
  });
});

describe("use-macos-bridge: vernierNotify and vernierNotifyDismiss", () => {
  it("posts vernierNotifyDismiss when pending entities resolve, on scope change, and on reset", () => {
    const sent: MacosNotifyPayload[] = [];
    const dismissedPayloads: MacosNotifyDismissPayload[] = [];
    const handlers = {
      notify: { postMessage: (payload: MacosNotifyPayload) => sent.push(payload) },
      dismiss: { postMessage: (payload: MacosNotifyDismissPayload) => dismissedPayloads.push(payload) },
    };
    const tracker = createMacosNotificationTracker();
    const bootEntity = makePendingEntity({ id: "VRN-901", code: "VRN-901", level: "L2", liveRef: { requestId: 901 } });
    const freshEntity = makePendingEntity({ id: "VRN-902", code: "VRN-902", level: "L1", liveRef: { letterId: 902 } });
    const thirdEntity = makePendingEntity({ id: "VRN-903", code: "VRN-903", level: "L4", sha: "deadbeef" });
    const fourthEntity = makePendingEntity({ id: "VRN-904", code: "VRN-904", level: "L3", liveRef: { letterId: 904 } });

    expect(tracker.sync({ ready: true, scopeKey: "vernier", entities: [bootEntity], enabled: true, handlers }).bootstrapped).toBe(true);
    expect(sent).toHaveLength(0);

    const arriveRes = tracker.sync({ ready: true, scopeKey: "vernier", entities: [bootEntity, freshEntity], enabled: true, handlers });
    expect(arriveRes.dispatched).toHaveLength(1);
    expect(sent[0].id).toBe(macosNotificationKey(freshEntity));

    const resolveRes = tracker.sync({
      ready: true, scopeKey: "vernier", enabled: true, handlers,
      entities: [{ ...bootEntity, isPending: false }, { ...freshEntity, isPending: false }],
    });
    expect(resolveRes.dismissed).toEqual(["VRN-901:L2:901", "VRN-902:L1:902"]);
    expect(dismissedPayloads[0]).toEqual({ ids: ["VRN-901:L2:901", "VRN-902:L1:902"] });
    tracker.sync({ ready: true, scopeKey: "vernier", entities: [], enabled: true, handlers });
    expect(dismissedPayloads).toHaveLength(1);
    tracker.sync({ ready: true, scopeKey: "vernier", entities: [thirdEntity], enabled: true, handlers });
    tracker.sync({ ready: true, scopeKey: "other-project", entities: [], enabled: true, handlers });
    expect(dismissedPayloads[1]).toEqual({ ids: ["VRN-903:L4:deadbeef"] });
    tracker.sync({ ready: true, scopeKey: "other-project", entities: [fourthEntity], enabled: true, handlers });
    expect(tracker.reset(handlers.dismiss)).toEqual(["VRN-904:L3:904"]);
    expect(dismissedPayloads[2]).toEqual({ ids: ["VRN-904:L3:904"] });
    expect(tracker.getActiveCount()).toBe(0);
  });
});
