import { expect, test } from "bun:test";
import { createHash } from "node:crypto";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { renderToStaticMarkup } from "react-dom/server";
import {
  mapSnapshotToLiveItems,
  type DeskInboxItem,
  type DeskTaskItem,
} from "@/api/use-desk-data";
import { parseHashDeepLink, serializeSheetToOpenParam } from "@/app";
import { INITIAL_INBOX_ITEMS } from "@/data/mock-desk";
import { describeDeskSheet } from "@/features/desk/sliding/use-desk-connections";
import { StreamSheet } from "@/features/desk/stream-sheet";
import { partitionAndSortStreamEntities } from "@/features/desk/stream-sheet-filters";
import {
  StickyReplyComposer,
  ThreadStream,
} from "@/features/inbox/thread-stream";
import { buildRealityGraph } from "@/lib/reality-graph";
import { buildStreamEntities } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";

const noAction = () => {};
const time = "2026-12-17T10:00:00Z";
const letter = (
  id: number,
  overrides: Partial<DeskThreadLetter> = {},
): DeskThreadLetter => ({
  id,
  parent: null,
  sender: "Агент",
  title: `Письмо ${id}`,
  body: `Фиксированный текст ${id}`,
  createdAt: time,
  timeLabel: "10:00",
  status: "open",
  ...overrides,
});

test("matches the original task and standalone inbox projection", () => {
  const task: DeskTaskItem = {
    id: "synthetic-801",
    code: "VRN-801",
    number: 801,
    title: "Задача",
    kind: "work",
    parent: null,
    state: "in_progress",
    branch: "synthetic",
    risk: "low",
    parts: [
      {
        key: "R1",
        text: "Проверка",
        state: "open",
        paths: ["internal/desk/work.go"],
        requiredChecks: [],
      },
    ],
    runs: [],
    inputChecks: [{ id: 1, part: "R1", status: "failed" }],
    letters: [letter(30, { obsolete: true }), letter(10)],
    history: [],
  };
  const makeInbox = (overrides: Partial<DeskInboxItem>): DeskInboxItem => ({
    ...INITIAL_INBOX_ITEMS[0],
    id: "inbox-801",
    task: "VRN-801",
    kind: "merge",
    title: "Согласование",
    status: "pending",
    origin: "internal",
    threadLetters: [
      letter(30, { channelLabel: "Локальный канал" }),
      letter(20, { parent: 10 }),
    ],
    ...overrides,
  });
  const result = buildStreamEntities(
    [task],
    [
      makeInbox({
        id: "external-801",
        status: "approved",
        origin: "external_ai",
      }),
      makeInbox({}),
      makeInbox({
        id: "signal",
        task: "MAIL-81",
        origin: "external_human",
        quarantined: true,
      }),
      makeInbox({ id: "duplicate", task: "MAIL-81" }),
    ],
    [],
  );
  expect(result.map((entity) => entity.code)).toEqual(["VRN-801", "MAIL-81"]);
  expect(result[0].origin).toBe("internal");
  expect(result[0].letters.map((entry) => entry.id)).toEqual([10, 20, 30]);
  expect(result[0].letters[2].obsolete).toBe(true);
  expect(result[0].letters[2].channelLabel).toBe("Локальный канал");
  expect(result[1].quarantined).toBe(true);
  expect(result[1].hasDiff).toBe(false);
  expect(result[1].systemArea).toBe("ui-desk");
  // Entire ordered projection (updated after normalizing mock-desk timeline gates to A1/A2/A4).
  expect(
    createHash("sha256").update(JSON.stringify(result)).digest("hex"),
  ).toBe("b05c35625a0676599a1cae72d55d48c847ffd391c4bac3ea87a44fe3d6ab6253");
});

test("retains task routing, discussion ordering and the addressed draft", () => {
  expect(parseHashDeepLink("#task-801")).toEqual({
    kind: "task",
    code: "VRN-801",
    number: 801,
  });
  expect(
    serializeSheetToOpenParam({
      kind: "spec",
      id: "spec:VRN-801",
      code: "VRN-801",
    }),
  ).toBe("plan:VRN-801");
  const letters = [
    letter(1, { title: "Исходное предложение" }),
    letter(2, { title: "Первая ветка" }),
    letter(3, { title: "Вторая ветка" }),
    letter(4, { parent: 2, title: "Ответ в первой ветке" }),
  ];
  const conversation = renderToStaticMarkup(
    <ThreadStream
      taskCode="VRN-801"
      timelineLetterId={1}
      letters={letters}
      replyTargetId={4}
      onSelectReplyTarget={noAction}
      onQuoteLetter={noAction}
    />,
  );
  expect(conversation).not.toContain("Фиксированный текст 1");
  expect(conversation).toContain("По веткам");
  expect(conversation).toContain("По времени");
  expect(conversation).toContain("Фиксированный текст 4");
  expect(conversation).toContain("Фиксированный текст 3");
  expect(conversation.indexOf("Фиксированный текст 4")).toBeLessThan(
    conversation.indexOf("Фиксированный текст 3"),
  );

  const draft = renderToStaticMarkup(
    <StickyReplyComposer
      taskCode="VRN-801"
      topicTitle="Тред"
      letters={letters}
      replyTargetId={4}
      onSelectReplyTarget={noAction}
      draft={"Черновик\nответа"}
      onDraftChange={noAction}
      onSendReply={noAction}
    />,
  );
  expect(draft).toContain("Ответ на #4");
  expect(draft).toContain('rows="2"');
  expect(draft).toContain('aria-label="Отправить ответ"');
  expect(draft).toContain("Черновик\nответа");
});

const branchlessTask = {
  id: "t-1",
  number: 1,
  title: "Задача без ветки",
  kind: "work",
  state: "open",
};
const workSnapshot = {
  project: "app",
  repos: {},
  scope: "project",
  unblocks: {},
  merges: [],
};

test("renders honest empty, error, filtered, and quiet-day stream states with real targetBranch", () => {
  const baseProps = {
    sheets: [{ id: "stream:root", kind: "stream" as const }],
    focusedSheetId: "stream:root",
    scope: "active" as const,
    query: "",
    levels: [],
    risks: [],
    canClose: false,
    isLive: true,
    onScopeChange: noAction,
    onQueryChange: noAction,
    onLevelsChange: noAction,
    onRisksChange: noAction,
    onOpenEntity: noAction,
    onStackEntity: noAction,
    onCloseSheet: noAction,
    onRefresh: noAction,
  };

  const renderStream = (
    overrides: Partial<React.ComponentProps<typeof StreamSheet>>,
  ) => {
    const qc = new QueryClient();
    return renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <StreamSheet {...baseProps} entities={[]} {...overrides} />
      </QueryClientProvider>,
    );
  };

  // 1. Truly empty project on non-main branch: never "Всё чисто", never hardcoded "main", never "По запросу ничего не найдено"
  const emptyHtml = renderStream({ entities: [], targetBranch: "dev" });
  expect(emptyHtml).toContain('data-stream-empty-state="empty-project"');
  expect(emptyHtml).toContain("В ветке dev пока нет задач и предложений");
  expect(emptyHtml).not.toContain("Всё чисто");
  expect(emptyHtml).not.toContain("По запросу ничего не найдено");
  expect(emptyHtml).not.toContain("Сбросить фильтры");
  expect(emptyHtml).not.toContain("main");

  // 2. Load error: explicit alert + retry button, never "Всё чисто"
  const errorHtml = renderStream({
    entities: [],
    targetBranch: "dev",
    loadError: true,
  });
  expect(errorHtml).toContain('data-stream-empty-state="error"');
  expect(errorHtml).toContain("Не удалось загрузить поток задач");
  expect(errorHtml).toContain("Повторить");
  expect(errorHtml).not.toContain("Всё чисто");

  // 3. Quiet day with completed tasks on non-main branch renders actual targetBranch
  const completedTask: DeskTaskItem = {
    id: "done-1",
    code: "VRN-514",
    number: 514,
    title: "Готовая задача",
    kind: "work",
    parent: null,
    state: "done",
    branch: "dev",
    risk: "low",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
  };
  const completedEntities = buildStreamEntities([completedTask], [], []);
  const quietHtml = renderStream({
    entities: completedEntities,
    targetBranch: "dev",
  });
  expect(quietHtml).toContain("Всё чисто · очередь решений пуста");
  expect(quietHtml).toContain("Недавно в dev");
  expect(quietHtml).not.toContain("Недавно в main");

  // 4. Active search yielding 0 matches renders filtered-empty with reset button
  const filteredHtml = renderStream({
    entities: completedEntities,
    targetBranch: "dev",
    query: "несуществующий",
  });
  expect(filteredHtml).toContain('data-stream-empty-state="filtered-empty"');
  expect(filteredHtml).toContain("По запросу ничего не найдено");
  expect(filteredHtml).toContain("Сбросить фильтры");

  // 5. describeDeskSheet and mapSnapshotToLiveItems avoid hardcoded "main"
  const graph = buildRealityGraph({ entities: [], docs: [] });
  const emptyDesc = describeDeskSheet(
    { id: "stream:root", kind: "stream" },
    [],
    [],
    graph,
    "dev",
  );
  expect(emptyDesc.summary).toBe("Ветка dev · пока пусто");

  const diffDesc = describeDeskSheet(
    { id: "diff:VRN-514", kind: "diff", code: "VRN-514" },
    [],
    [],
    graph,
    "dev",
  );
  expect(diffDesc.summary).toContain("dev");
  expect(diffDesc.summary).not.toContain("main");

  const mapped = mapSnapshotToLiveItems({
    ...workSnapshot,
    data: { rev: 10, tasks: [branchlessTask] },
  });
  expect(mapped.tasks[0]?.branch).toBe("");
  expect(mapped.reviews).toEqual([]);
});

test("keeps the review branch empty when history has no checkout branch", () => {
  const mapped = mapSnapshotToLiveItems({
    ...workSnapshot,
    data: {
      rev: 11,
      tasks: [
        {
          ...branchlessTask,
          history: [
            {
              id: 2,
              plan: 1,
              key: "R1",
              body: "Review evidence",
              ref: "a".repeat(40),
              at: time,
              decision: "approve",
              reason: "",
            },
          ],
        },
      ],
    },
  });
  expect(mapped.reviews.map((review) => review.requestId)).toEqual([2]);
  expect(mapped.reviews[0]?.branch).toBe("");
});

test("excludes rejected MAIL-* and closed tasks from recentTail and omits green check on archived MAIL-* rows", () => {
  const makeTask = (
    number: number,
    overrides: Partial<DeskTaskItem> = {},
  ): DeskTaskItem => ({
    id: `task-${number}`,
    code: `VRN-${number}`,
    number,
    title: `Задача ${number}`,
    kind: "work",
    parent: null,
    state: "evidence_complete",
    branch: "main",
    risk: "low",
    parts: [],
    runs: [],
    inputChecks: [],
    letters: [],
    history: [],
    ...overrides,
  });

  const makeRejectedMail = (num: number): DeskInboxItem => ({
    ...INITIAL_INBOX_ITEMS[0],
    id: `mail-${num}`,
    task: `MAIL-${num}`,
    kind: "question",
    title: `Предложение ${num}`,
    status: "approved",
    origin: "internal",
    branch: "main",
    threadLetters: [letter(num)],
  });

  const entities = buildStreamEntities(
    [
      makeTask(518),
      makeTask(519, {
        history: [
          {
            id: 1,
            key: "R1",
            decision: "approve",
            at: "10:00",
            reason: "ok",
          },
        ],
      }),
      makeTask(520),
      makeTask(521, { state: "closed", closedStatus: "closed" }),
    ],
    [makeRejectedMail(609), makeRejectedMail(610), makeRejectedMail(622)],
    [],
  );

  const groups = partitionAndSortStreamEntities(entities, entities, true);
  expect(groups.recentTail.map((e) => e.code)).toEqual([
    "VRN-520",
    "VRN-519",
    "VRN-518",
  ]);
  expect(groups.restArchive.map((e) => e.code)).toEqual([
    "MAIL-622",
    "MAIL-610",
    "MAIL-609",
    "VRN-521",
  ]);

  const qc = new QueryClient();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={qc}>
      <StreamSheet
        entities={entities}
        sheets={[{ id: "stream:root", kind: "stream" }]}
        focusedSheetId="stream:root"
        scope="all"
        query=""
        levels={[]}
        risks={[]}
        canClose={false}
        isLive={true}
        targetBranch="main"
        onScopeChange={noAction}
        onQueryChange={noAction}
        onLevelsChange={noAction}
        onRisksChange={noAction}
        onOpenEntity={noAction}
        onStackEntity={noAction}
        onCloseSheet={noAction}
        onRefresh={noAction}
      />
    </QueryClientProvider>,
  );

  const cardChunk = (code: string) => {
    const start = html.indexOf(`data-flow-stream-card="${code}"`);
    expect(start).toBeGreaterThan(-1);
    const next = html.indexOf('data-flow-stream-card="', start + 1);
    return next === -1 ? html.slice(start) : html.slice(start, next);
  };

  expect(html).toContain("Недавно в main");
  expect(cardChunk("VRN-520")).toContain("text-success-fg");
  expect(cardChunk("MAIL-622")).not.toContain("text-success-fg");
  expect(cardChunk("VRN-521")).not.toContain("text-success-fg");
});
