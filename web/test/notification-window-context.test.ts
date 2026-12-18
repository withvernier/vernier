import { describe, expect, it } from "bun:test";
import {
  buildNativeMenuPayload,
  createMacosNotificationTracker,
  macosNotificationKey,
  type MacosNotifyPayload,
} from "@/app/use-macos-bridge";
import {
  createCoordinatorNotificationTracker,
  type CoordinatorNativeNotifyPayload,
} from "@/features/coordinator/coordinator-notifications";
import type { CoordinatorStatusResponse } from "@/features/coordinator/types";
import {
  createBrowserNotificationTracker,
  extractProjectLabelFromScope,
  formatBrowserNotification,
  type BrowserNotificationConstructor,
  type BrowserNotificationInstance,
  type PendingNotificationCandidate,
} from "@/lib/browser-notifications";
import type { DecisionLevel } from "@/lib/color-coding";
import type { StreamEntity } from "@/lib/stream-items";

interface RecordedNotification {
  title: string;
  options?: NotificationOptions;
  closed: boolean;
  instance: BrowserNotificationInstance;
}

function createFakeNotificationApi(initialPermission: NotificationPermission = "granted") {
  const created: RecordedNotification[] = [];

  class FakeNotification implements BrowserNotificationInstance {
    static get permission(): NotificationPermission {
      return initialPermission;
    }

    onclick: ((ev?: unknown) => unknown) | null = null;
    private record: RecordedNotification;

    constructor(title: string, options?: NotificationOptions) {
      this.record = { title, options, closed: false, instance: this };
      created.push(this.record);
    }

    close() {
      this.record.closed = true;
    }
  }

  return {
    api: FakeNotification as unknown as BrowserNotificationConstructor,
    created,
  };
}

function makePendingEntity(
  overrides: Partial<StreamEntity> & { id: string; code: string; level: DecisionLevel },
): StreamEntity {
  return {
    id: overrides.id,
    code: overrides.code,
    number: overrides.number ?? 527,
    title: overrides.title ?? `Задача ${overrides.code}`,
    kind: overrides.kind ?? "review",
    level: overrides.level,
    risk: overrides.risk ?? "low",
    riskReason: overrides.riskReason ?? "Ожидает решения",
    origin: overrides.origin ?? "internal",
    isPending: overrides.isPending ?? true,
    state: overrides.state ?? "review",
    closedStatus: overrides.closedStatus ?? null,
    unread: overrides.unread ?? true,
    time: overrides.time ?? "сейчас",
    author: overrides.author ?? "Vernier",
    summary: overrides.summary ?? "Сводка задачи",
    branch: overrides.branch ?? "",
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

describe("notification window and branch context", () => {
  it("passes trimmed branch in vernierNotify payload and omits branch when empty", () => {
    const sent: MacosNotifyPayload[] = [];
    const handlers = {
      notify: { postMessage: (payload: MacosNotifyPayload) => sent.push(payload) },
    };
    const tracker = createMacosNotificationTracker();

    const boot = tracker.sync({
      ready: true,
      scopeKey: "acme-shop",
      entities: [],
      enabled: true,
      handlers,
    });
    expect(boot.bootstrapped).toBe(true);
    expect(sent).toHaveLength(0);

    const featureEntity = makePendingEntity({
      id: "VRN-527",
      code: "VRN-527",
      level: "L2",
      title: "P1 · Показывать контекст окна",
      branch: "  feat/checkout-flow  ",
      liveRef: { requestId: 527 },
    });
    const emptyBranchEntity = makePendingEntity({
      id: "VRN-528",
      code: "VRN-528",
      level: "L1",
      title: "Задача без ветки",
      branch: "   ",
      liveRef: { letterId: 528 },
    });

    const res = tracker.sync({
      ready: true,
      scopeKey: "acme-shop",
      entities: [featureEntity, emptyBranchEntity],
      enabled: true,
      handlers,
    });

    expect(res.dispatched).toHaveLength(2);
    expect(sent).toHaveLength(2);
    expect(sent[0]).toEqual({
      id: macosNotificationKey(featureEntity),
      title: "VRN-527 · L2 ждёт решения",
      body: "Показывать контекст окна",
      code: "VRN-527",
      branch: "feat/checkout-flow",
    });
    expect(sent[1]).toEqual({
      id: macosNotificationKey(emptyBranchEntity),
      title: "VRN-528 · L1 ждёт решения",
      body: "Задача без ветки",
      code: "VRN-528",
    });
    expect("branch" in sent[1]).toBe(false);
  });

  it("includes projectLabel in formatBrowserNotification title and keeps base format without it", () => {
    const candidate: PendingNotificationCandidate = {
      key: "live-req-527",
      code: "VRN-527",
      level: "L2",
      part: "R2",
      title: "Контекст уведомлений",
      summary: "Готово к проверке",
    };

    const withProject = formatBrowserNotification(
      candidate,
      "live:acme-shop",
      "acme-shop",
    );
    expect(withProject.title).toBe("acme-shop · L2 · VRN-527 (R2) — Контекст уведомлений");
    expect(withProject.body).toBe("Готово к проверке");
    expect(withProject.tag).toBe("vrn-desk:live:acme-shop:live-req-527");

    const withoutProject = formatBrowserNotification(candidate, "live:acme-shop");
    expect(withoutProject.title).toBe("L2 · VRN-527 (R2) — Контекст уведомлений");
    expect(withoutProject.tag).toBe("vrn-desk:live:acme-shop:live-req-527");

    const blankProject = formatBrowserNotification(candidate, "default", "   ");
    expect(blankProject.title).toBe("L2 · VRN-527 (R2) — Контекст уведомлений");
  });

  it("passes projectLabel through createBrowserNotificationTracker.sync into Notification title", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();

    const candidate: PendingNotificationCandidate = {
      key: "live-req-601",
      code: "VRN-601",
      level: "L3",
      title: "Проверить релиз",
      summary: "Требуется подтверждение оператора",
    };

    tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop",
      projectLabel: "acme-shop",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });

    const res = tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop",
      projectLabel: "acme-shop",
      candidates: [candidate],
      enabled: true,
      notificationApi: fake.api,
    });

    expect(res.dispatched).toHaveLength(1);
    expect(fake.created).toHaveLength(1);
    expect(fake.created[0].title).toBe("acme-shop · L3 · VRN-601 — Проверить релиз");
    expect(fake.created[0].options?.body).toBe("Требуется подтверждение оператора");
  });

  it("derives project name from live/demo scopeKey in tracker sync when projectLabel is omitted", () => {
    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();

    const candidate: PendingNotificationCandidate = {
      key: "live-req-602",
      code: "VRN-602",
      level: "L2",
      title: "Проверить уведомление",
      summary: "Пришло из браузерной вкладки",
    };

    tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });

    const res = tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop",
      candidates: [candidate],
      enabled: true,
      notificationApi: fake.api,
    });

    expect(res.dispatched).toHaveLength(1);
    expect(fake.created[0].title).toBe("acme-shop · L2 · VRN-602 — Проверить уведомление");
  });

  it("extracts projectLabel from 3-part scopeKey live:<project>:<branch> without gluing branch", () => {
    expect(extractProjectLabelFromScope("live:acme-shop:feat/checkout-flow")).toBe(
      "acme-shop",
    );
    expect(extractProjectLabelFromScope("demo:acme-core-api:release/2.4")).toBe(
      "acme-core-api",
    );
    expect(extractProjectLabelFromScope("live:acme-shop:")).toBe("acme-shop");

    const fake = createFakeNotificationApi("granted");
    const tracker = createBrowserNotificationTracker();
    const candidate: PendingNotificationCandidate = {
      key: "live-req-603",
      code: "VRN-603",
      level: "L2",
      title: "Проверить 3-частный scope",
      summary: "Сводка задачи",
    };

    tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:feat/checkout-flow",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });
    const res = tracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:feat/checkout-flow",
      candidates: [candidate],
      enabled: true,
      notificationApi: fake.api,
    });

    expect(res.dispatched).toHaveLength(1);
    expect(fake.created[0].title).toBe(
      "acme-shop · L2 · VRN-603 — Проверить 3-частный scope",
    );

    const formattedWithBranch = formatBrowserNotification(
      candidate,
      "live:acme-shop:feat/checkout-flow",
      "acme-shop",
      "feat/checkout-flow",
    );
    expect(formattedWithBranch.title).toBe(
      "acme-shop · feat/checkout-flow · L2 · VRN-603 — Проверить 3-частный scope",
    );
  });

  it("uses fallbackBranch in MacosNotificationTracker and includes branch in buildNativeMenuPayload", () => {
    const sent: MacosNotifyPayload[] = [];
    const handlers = {
      notify: { postMessage: (payload: MacosNotifyPayload) => sent.push(payload) },
    };
    const tracker = createMacosNotificationTracker();
    tracker.sync({
      ready: true,
      scopeKey: "acme-shop:feat/checkout-flow",
      fallbackBranch: "feat/checkout-flow",
      entities: [],
      enabled: true,
      handlers,
    });

    const withoutOwnBranch = makePendingEntity({
      id: "VRN-610",
      code: "VRN-610",
      level: "L2",
      title: "Без собственной ветки",
      branch: "   ",
      liveRef: { requestId: 610 },
    });
    const withOwnBranch = makePendingEntity({
      id: "VRN-611",
      code: "VRN-611",
      level: "L1",
      title: "Со своей веткой",
      branch: "fix/custom-branch",
      liveRef: { letterId: 611 },
    });

    tracker.sync({
      ready: true,
      scopeKey: "acme-shop:feat/checkout-flow",
      fallbackBranch: "  feat/checkout-flow  ",
      entities: [withoutOwnBranch, withOwnBranch],
      enabled: true,
      handlers,
    });

    expect(sent[0].branch).toBe("feat/checkout-flow");
    expect(sent[1].branch).toBe("fix/custom-branch");

    const menuWithBranch = buildNativeMenuPayload(
      "acme-shop",
      [withoutOwnBranch],
      "  feat/checkout-flow  ",
    );
    expect(menuWithBranch.project).toBe("acme-shop");
    expect(menuWithBranch.branch).toBe("feat/checkout-flow");

    const menuWithoutBranch = buildNativeMenuPayload("acme-shop", [withoutOwnBranch], "   ");
    expect("branch" in menuWithoutBranch).toBe(false);
  });

  it("re-bootstraps trackers silently on activeBranch change without notification storm", () => {
    const fake = createFakeNotificationApi("granted");
    const browserTracker = createBrowserNotificationTracker();
    const oldCandidate: PendingNotificationCandidate = {
      key: "live-req-701",
      code: "VRN-701",
      level: "L2",
      title: "Задача ветки main",
      summary: "Сводка main",
    };
    const branchCandidates: PendingNotificationCandidate[] = [
      {
        key: "live-req-702",
        code: "VRN-702",
        level: "L2",
        title: "Ожидающая задача ветки feat",
        summary: "Сводка feat 1",
      },
      {
        key: "live-req-703",
        code: "VRN-703",
        level: "L3",
        title: "Вторая задача ветки feat",
        summary: "Сводка feat 2",
      },
    ];

    browserTracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:main",
      projectLabel: "acme-shop",
      branch: "main",
      candidates: [],
      enabled: true,
      notificationApi: fake.api,
    });
    browserTracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:main",
      projectLabel: "acme-shop",
      branch: "main",
      candidates: [oldCandidate],
      enabled: true,
      notificationApi: fake.api,
    });
    expect(fake.created).toHaveLength(1);

    const switchedBrowser = browserTracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:feat/checkout-flow",
      projectLabel: "acme-shop",
      branch: "feat/checkout-flow",
      candidates: branchCandidates,
      enabled: true,
      notificationApi: fake.api,
    });
    expect(switchedBrowser.bootstrapped).toBe(true);
    expect(switchedBrowser.dispatched).toEqual([]);
    expect(fake.created).toHaveLength(1);

    const sentMac: MacosNotifyPayload[] = [];
    const dismissedMac: string[][] = [];
    const macTracker = createMacosNotificationTracker();
    const mainEntity = makePendingEntity({
      id: "VRN-701",
      code: "VRN-701",
      level: "L2",
      branch: "main",
      liveRef: { requestId: 701 },
    });
    const featEntity = makePendingEntity({
      id: "VRN-702",
      code: "VRN-702",
      level: "L2",
      branch: "feat/checkout-flow",
      liveRef: { requestId: 702 },
    });
    const macHandlers = {
      notify: { postMessage: (payload: MacosNotifyPayload) => sentMac.push(payload) },
      dismiss: { postMessage: (payload: { ids: string[] }) => dismissedMac.push(payload.ids) },
    };

    macTracker.sync({
      ready: true,
      scopeKey: "acme-shop:main",
      entities: [],
      enabled: true,
      handlers: macHandlers,
    });
    macTracker.sync({
      ready: true,
      scopeKey: "acme-shop:main",
      entities: [mainEntity],
      enabled: true,
      handlers: macHandlers,
    });
    expect(sentMac).toHaveLength(1);

    const switchedMac = macTracker.sync({
      ready: true,
      scopeKey: "acme-shop:feat/checkout-flow",
      entities: [featEntity],
      enabled: true,
      handlers: macHandlers,
    });
    expect(switchedMac.bootstrapped).toBe(true);
    expect(switchedMac.dispatched).toEqual([]);
    expect(dismissedMac).toEqual([[macosNotificationKey(mainEntity)]]);
  });

  it("preserves host this binding in coordinator vernierNotify.postMessage, forwards branch, and formats browser title with projectLabel", () => {
    const statusIdle: CoordinatorStatusResponse = {
      mode: "armed",
      max_parallel: 2,
      wave_budget: 6,
      wave_used: 0,
      default_profile: "codex",
      paused_by_breaker: false,
      rev: 1,
      active_count: 0,
      ready_count: 0,
      stalled_count: 0,
      dispatches: [],
      waiting: [],
      runners: [],
    };
    const statusBreaker: CoordinatorStatusResponse = {
      ...statusIdle,
      rev: 2,
      paused_by_breaker: true,
      pause_reason: "2 сбоя подряд",
    };

    const macPayloads: CoordinatorNativeNotifyPayload[] = [];
    const fakeHandler = {
      postMessage(this: unknown, payload: CoordinatorNativeNotifyPayload) {
        if (this !== fakeHandler) {
          throw new TypeError("Illegal invocation");
        }
        macPayloads.push(payload);
      },
    };
    const prevWindowDesc = Object.getOwnPropertyDescriptor(globalThis, "window");
    Object.defineProperty(globalThis, "window", {
      value: { webkit: { messageHandlers: { vernierNotify: fakeHandler } } },
      configurable: true,
      writable: true,
    });

    try {
      const macTracker = createCoordinatorNotificationTracker();
      macTracker.sync({
        ready: true,
        scopeKey: "live:acme-shop:feat/checkout-flow",
        projectLabel: "acme-shop",
        branch: "  feat/checkout-flow  ",
        status: statusIdle,
        enabled: true,
        isNativeMacApp: true,
      });
      const macRes = macTracker.sync({
        ready: true,
        scopeKey: "live:acme-shop:feat/checkout-flow",
        projectLabel: "acme-shop",
        branch: "  feat/checkout-flow  ",
        status: statusBreaker,
        enabled: true,
        isNativeMacApp: true,
      });
      expect(macRes.dispatched).toHaveLength(1);
      expect(macRes.dispatched[0].via).toBe("macos");
      expect(macPayloads).toHaveLength(1);
      expect(macPayloads[0]).toEqual({
        id: "vrn-coord:live:acme-shop:feat/checkout-flow:breaker:2 сбоя подряд",
        title: "Координатор поставлен на паузу",
        body: "2 сбоя подряд",
        code: "coordinator",
        branch: "feat/checkout-flow",
      });

      // Switching activeBranch in scopeKey re-bootstraps coordinator tracker without storm
      const switchedCoord = macTracker.sync({
        ready: true,
        scopeKey: "live:acme-shop:main",
        projectLabel: "acme-shop",
        branch: "main",
        status: statusBreaker,
        enabled: true,
        isNativeMacApp: true,
      });
      expect(switchedCoord.bootstrapped).toBe(true);
      expect(switchedCoord.dispatched).toEqual([]);
      expect(macPayloads).toHaveLength(1);
    } finally {
      if (prevWindowDesc) {
        Object.defineProperty(globalThis, "window", prevWindowDesc);
      } else {
        delete (globalThis as { window?: unknown }).window;
      }
    }

    const fake = createFakeNotificationApi("granted");
    const browserTracker = createCoordinatorNotificationTracker();
    browserTracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:feat/checkout-flow",
      projectLabel: "acme-shop",
      branch: "feat/checkout-flow",
      status: statusIdle,
      enabled: true,
      notificationApi: fake.api,
    });
    const browserRes = browserTracker.sync({
      ready: true,
      scopeKey: "live:acme-shop:feat/checkout-flow",
      projectLabel: "acme-shop",
      branch: "feat/checkout-flow",
      status: statusBreaker,
      enabled: true,
      notificationApi: fake.api,
    });
    expect(browserRes.dispatched).toHaveLength(1);
    expect(fake.created).toHaveLength(1);
    expect(fake.created[0].title).toBe(
      "acme-shop · feat/checkout-flow · Координатор поставлен на паузу",
    );
    expect(fake.created[0].options?.body).toBe("2 сбоя подряд");
  });
});
