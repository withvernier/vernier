import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { mapSnapshotToLiveItems } from "@/api/use-desk-data";
import {
  isSystemThreadMessage,
  ThreadMessageCard,
} from "@/features/inbox/thread-message-card";
import { buildStreamEntities } from "@/lib/stream-items";
import type { DeskThreadLetter } from "@/lib/thread-tree";
import { canApprove, decisionKey } from "./decision";
import { ProposalBody, TaskTimeline } from "./task-timeline";
import {
  formatCompactPlanPath,
  stripPartKeyPrefix,
  TaskPartsList,
  TaskTimelineStepBar,
} from "./task-timeline-gate";
import {
  isClosedReasonInLetters,
  isTextRedundantWithBody,
} from "./task-timeline-prose";
import { buildTimeline, needsQuarantine, splitProposal } from "./timeline";

const text =
  "Зелёный тест может пропустить дефект. " +
  "Подробности. ".repeat(30) +
  "Сравнить обе версии.";
const row = {
  text: "Запустить тест на двух деревьях",
  paths: ["internal/eval/"],
  required_checks: ["Ошибка воспроизведена"],
};
const proposal = {
  id: 406,
  title: "Проверка регрессии",
  sender: "Агент",
  status: "new",
  created_at: "2026-12-15T10:00:00Z",
  body: text + "\n\n```vrn-plan\n" + JSON.stringify([row]) + "\n```",
};
const mergedCandidate = {
  tasks: ["VRN-302"],
  repo: "local",
  sha: "a".repeat(40),
  source: "feat/check",
  target: "main",
  commits: ["a".repeat(40)],
  canMerge: true,
};

function project(
  data: unknown,
  merges: Array<typeof mergedCandidate & { mergeBlocked?: string }> = [],
) {
  const snapshot = mapSnapshotToLiveItems({
    data,
    merges,
    project: "test",
    repos: {},
    scope: "project",
    unblocks: {},
  });
  return buildStreamEntities(
    snapshot.tasks,
    snapshot.items,
    snapshot.reviews,
  )[0];
}

const afterReview = {
  letters: [{ ...proposal, task: "t", status: "accepted" }],
  tasks: [
    {
      id: "t",
      number: 302,
      title: proposal.title,
      kind: "work",
      state: "evidence_complete",
      history: [
        { id: 2, key: "R1", decision: "approve", at: "2026-12-15T11:00:00Z" },
        { id: 1, decision: "approve", at: "2026-12-15T10:30:00Z" },
      ],
    },
  ],
};

describe("TaskTimeline", () => {
  it("shows a complete internal proposal and criteria before any decision", () => {
    const entity = project({ letters: [proposal] });
    expect(entity.code).toBe("MAIL-406");
    expect(needsQuarantine(entity)).toBe(false);
    const html = renderToStaticMarkup(<TaskTimeline entity={entity} />);
    expect(buildTimeline(entity).step).toBe("Новое предложение");
    for (const fragment of [
      "№406",
      text,
      row.text,
      row.required_checks[0],
      row.paths[0],
    ]) {
      expect(html).toContain(fragment);
    }
    expect(html).not.toContain("vrn-plan-draft");
  });

  it("keeps quarantine for unlinked external or flagged mail, not an existing task", () => {
    for (const provenance of [
      { channel: "email" },
      { integrity: "untrusted" },
      { status: "quarantined" },
    ]) {
      const entity = project({ letters: [{ ...proposal, provenance }] });
      expect(needsQuarantine(entity)).toBe(true);
      expect(buildTimeline(entity).incoming).toBe(false);
    }
    expect(
      needsQuarantine({ ...project(afterReview), quarantined: true }),
    ).toBe(false);
  });

  it("keeps the task title, orders decisions and opens the original without approval prompts", () => {
    const entity = project(afterReview, [mergedCandidate]);
    const html = renderToStaticMarkup(<TaskTimeline entity={entity} />);
    expect(buildTimeline(entity).step).toBe("Готово к слиянию");
    expect(html).toContain(proposal.title);
    expect(html).toContain("Исходное предложение");
    expect(html).toContain("Принята часть R1");
    expect(html.indexOf("План утверждён")).toBeLessThan(
      html.indexOf("Принята часть R1"),
    );
    expect(html).not.toContain("Слияние выполнено");
    const original = renderToStaticMarkup(
      <ProposalBody body={buildTimeline(entity).source!.body} original />,
    );
    expect(original).toContain(text);
    expect(original).not.toContain("утвердится");
    expect(original).not.toContain("vrn-plan-draft");
  });

  it("distinguishes blocked, complete, closed and explicitly merged tasks", () => {
    const entity = project(afterReview);
    const blocked = project(afterReview, [
      { ...mergedCandidate, canMerge: false },
    ]);
    expect(buildTimeline(blocked).step).toBe("Слияние заблокировано");
    expect(buildTimeline(entity).step).toBe("Проверки завершены");
    expect(buildTimeline({ ...blocked, closedStatus: "closed" }).step).toBe(
      "Закрыта",
    );
    expect(buildTimeline({ ...entity, state: "merged" }).step).toBe(
      "Слияние выполнено",
    );
  });

  it("links a resubmission only to the last return for that part", () => {
    const history = [
      { id: 4, key: "R1", decision: "", at: "", reason: "" },
      { id: 3, key: "R2", decision: "return", at: "", reason: "другая часть" },
      {
        id: 2,
        key: "R1",
        decision: "return",
        at: "",
        reason: "проверить базу",
      },
    ];
    const entity = {
      ...project(afterReview),
      history,
      isPending: true,
      liveRef: { partKey: "R1", requestId: 4 },
    };
    expect(buildTimeline(entity).version).toBe(2);
    expect(buildTimeline(entity).returned?.reason).toBe("проверить базу");
    expect(history[0].id).toBe(4);
  });

  it("keeps decision keys stable within a review and separate across versions", () => {
    const current = {
      ...project(afterReview),
      isPending: true,
      liveRef: { requestId: 31, partKey: "R1" },
    };
    expect(decisionKey(current)).toBe("VRN-302@review-31");
    expect(decisionKey({ ...current, title: "Заголовок" })).toBe(
      decisionKey(current),
    );
    expect(decisionKey({ ...current, liveRef: { requestId: 32 } })).not.toBe(
      decisionKey(current),
    );
    expect(canApprove(current)).toBe(true);
    expect(canApprove({ ...current, isPending: false })).toBe(false);
    expect(
      canApprove(
        project(afterReview, [{ ...mergedCandidate, canMerge: false }]),
      ),
    ).toBe(false);
    expect(
      canApprove(
        project({
          letters: [{ ...proposal, provenance: { integrity: "untrusted" } }],
        }),
      ),
    ).toBe(false);
  });

  it("preserves text around wrapped plan data and does not lose malformed content", () => {
    const wrapped =
      "До\r\n```vrn-plan\r\n" +
      JSON.stringify({ rows: [row] }) +
      "\r\n```\r\nПосле";
    expect(splitProposal(wrapped).rows?.[0].Text).toBe(row.text);
    expect(splitProposal(wrapped).text).toMatch(/До\s+После/);
    const invalid = "Введение\n```vrn-plan\n{bad}\n```";
    expect(splitProposal(invalid).text).toBe(invalid);
  });

  it("renders persisted diffComments (file:line + sha) inside returned card", () => {
    const entity = {
      ...project(afterReview),
      isPending: true,
      liveRef: { partKey: "R1", requestId: 4 },
      history: [
        { id: 4, key: "R1", decision: "", at: "сейчас", reason: "" },
        {
          id: 2,
          key: "R1",
          decision: "return",
          at: "ранее",
          reason: "Исправить diff",
          commitSha: "abcdef1234567890",
          diffComments: [
            {
              id: 55,
              filePath: "internal/desk/work_submit.go",
              lineNumber: 88,
              commitSha: "abcdef1234567890",
              body: "Привязать комментарий к sha",
              author: "Вы",
            },
          ],
        },
      ],
    };
    const html = renderToStaticMarkup(<TaskTimeline entity={entity} />);
    expect(html).toContain("internal/desk/work_submit.go:88");
    expect(html).toContain("abcdef1");
    expect(html).toContain("Привязать комментарий к sha");
    expect(html.match(/После возврата · №2/g)?.length).toBe(1);
  });

  it("deduplicates summary when markdownBody starts with the same prose and renders markdown backticks in standalone summary", () => {
    const sharedOpening =
      "Переносим проверку зарегистрированных сценариев L4 на этап подачи плана и предложения";
    const fullBody = `${sharedOpening}, чтобы исключить возвраты на слиянии из-за отсутствующей команды \`-check\`.`;
    expect(isTextRedundantWithBody(`${sharedOpening}…`, fullBody)).toBe(true);

    const activeEntity = {
      ...project(afterReview),
      isPending: true,
      summary: `${sharedOpening}…`,
      markdownBody: fullBody,
      letters: [],
      openspecFiles: [],
      liveRef: { taskId: "t", requestId: 12, partKey: "R1" },
    };
    const activeHtml = renderToStaticMarkup(
      <TaskTimeline entity={activeEntity} />,
    );
    expect(activeHtml.split(sharedOpening).length - 1).toBe(1);
    expect(activeHtml).not.toContain('data-task-description="VRN-302"');
    expect(activeHtml).toMatch(/<code[^>]*>-check<\/code>/);

    const summaryOnlyEntity = {
      ...project(afterReview),
      isPending: false,
      state: "results_due",
      summary: "Обновляем эндпоинт `/api/state` в ветке `main`.",
      markdownBody: "",
      letters: [],
      openspecFiles: [],
      liveRef: undefined,
    };
    const summaryHtml = renderToStaticMarkup(
      <TaskTimeline entity={summaryOnlyEntity} />,
    );
    expect(summaryHtml).toMatch(/<code[^>]*>\/api\/state<\/code>/);
    expect(summaryHtml).toMatch(/<code[^>]*>main<\/code>/);
    expect(summaryHtml).not.toContain("`/api/state`");
  });

  it("strips duplicated part key prefix, omits duplicate active-work branch chips, and shows single mergeBlocked banner", () => {
    expect(stripPartKeyPrefix("R1", "R1: Добавить метрику")).toBe(
      "Добавить метрику",
    );
    expect(stripPartKeyPrefix("R2", "r2 — Проверить тест")).toBe(
      "Проверить тест",
    );

    const runningEntity = {
      ...project(afterReview),
      isPending: false,
      state: "results_due",
      parts: [
        {
          key: "R1",
          text: "R1: Добавить сигнал skill_drifted",
          state: "open",
          paths: [],
          requiredChecks: [],
        },
      ],
      runs: [
        {
          id: 908,
          part: "R1",
          branch: "vrn-908-r1",
          base: "main",
          root: "/tmp/wt",
        },
      ],
    };
    const runHtml = renderToStaticMarkup(
      <TaskTimeline entity={runningEntity} />,
    );
    expect(runHtml).toContain("Добавить сигнал skill_drifted");
    expect(runHtml).not.toContain("R1: Добавить сигнал");
    expect(runHtml).not.toContain("vrn-908-r1");

    const blockedMerge = project(afterReview, [
      {
        ...mergedCandidate,
        canMerge: false,
        mergeBlocked: "Нет команды L4 для сценария bun test",
      },
    ]);
    const blockedHtml = renderToStaticMarkup(
      <TaskTimeline entity={blockedMerge} />,
    );
    expect(blockedHtml.match(/data-merge-blocked="true"/g)?.length).toBe(1);
    expect(blockedHtml).toContain("Нет команды L4 для сценария bun test");
  });

  it("renders TaskPartsList on L2 plan_review with inline code and file/check sublines", () => {
    const planEntity = {
      ...project(afterReview),
      isPending: true,
      level: "L2" as const,
      state: "plan_review",
      markdownBody: "",
      summary: "Вынести L4 preflight на подачу плана",
      letters: [],
      liveRef: { taskId: "t", requestId: 903 },
      parts: [
        {
          key: "R1",
          text: "R1: Read-only API `GET /api/agent/merge-checks` и CLI",
          state: "open",
          paths: ["a.go", "b.go", "c.go", "d.go"],
          requiredChecks: ["go test ./internal/desk"],
        },
        {
          key: "R2",
          text: "Баннер `PlanMergeWarnings`",
          state: "accepted",
          paths: ["web/a.tsx"],
          requiredChecks: ["bun --cwd web test"],
        },
      ],
    };
    const html = renderToStaticMarkup(<TaskTimeline entity={planEntity} />);
    expect(html).toContain('data-slot="task-parts-list"');
    expect(html).toContain(">R1<");
    expect(html).toContain(">R2<");
    expect(html).not.toContain("R1: Read-only");
    expect(html).toMatch(/<code[^>]*>GET \/api\/agent\/merge-checks<\/code>/);
    expect(html).toContain("a.go");
    expect(html).toContain("b.go");
    expect(html).toContain("c.go");
    expect(html).toContain("ещё +1");
    expect(html).toContain("go test ./internal/desk");
    expect(html).toContain("web/a.tsx");
    expect(html).toContain("bun --cwd web test");
  });

  it("skips duplicate closedReason when present in system letter and hides epistemic actions on system messages", () => {
    const reason = "Дублирует VRN-551";
    const sysLetter: DeskThreadLetter = {
      id: 701,
      parent: null,
      sender: "Система",
      title: "Задача отменена",
      body: `Задача закрыта оператором со статусом «отменена».\n\nПричина: ${reason}`,
      createdAt: "2026-12-18T10:00:00Z",
      timeLabel: "10:00",
      status: "new",
    };
    expect(isClosedReasonInLetters(reason, [sysLetter])).toBe(true);
    expect(isSystemThreadMessage(sysLetter)).toBe(true);

    const closedWithLetter = {
      ...project(afterReview),
      isPending: false,
      closedStatus: "cancelled",
      closedReason: reason,
      letters: [sysLetter],
    };
    expect(
      renderToStaticMarkup(<TaskTimeline entity={closedWithLetter} />),
    ).not.toContain(reason);

    const closedWithoutLetter = { ...closedWithLetter, letters: [] };
    expect(
      renderToStaticMarkup(<TaskTimeline entity={closedWithoutLetter} />),
    ).toContain(reason);

    const noop = () => {};
    const sysCardHtml = renderToStaticMarkup(
      <ThreadMessageCard
        letter={sysLetter}
        depth={0}
        replies={0}
        rowIdx={0}
        taskCode="VRN-550"
        flatOrder
        isTarget={false}
        isFolded={false}
        isObsoleteExpanded={false}
        setRowRef={noop}
        onToggleFold={noop}
        onToggleObsolete={noop}
        onReply={noop}
        onQuote={noop}
        onVerifyMessage={noop}
        onUseMessageInPlan={noop}
        onDisputeMessage={noop}
      />,
    );
    expect(sysCardHtml).not.toContain('aria-label="Действия с сообщением"');
    expect(sysCardHtml).not.toContain("Проверить");
    expect(sysCardHtml).not.toContain("В план");
    expect(sysCardHtml).not.toContain("Оспорить");

    const userCardHtml = renderToStaticMarkup(
      <ThreadMessageCard
        letter={{
          ...sysLetter,
          id: 702,
          sender: "Агент",
          body: "Обычное сообщение",
        }}
        depth={0}
        replies={0}
        rowIdx={0}
        taskCode="VRN-550"
        flatOrder
        isTarget={false}
        isFolded={false}
        isObsoleteExpanded={false}
        setRowRef={noop}
        onToggleFold={noop}
        onToggleObsolete={noop}
        onReply={noop}
        onQuote={noop}
        onVerifyMessage={noop}
        onUseMessageInPlan={noop}
        onDisputeMessage={noop}
      />,
    );
    expect(userCardHtml).toContain('aria-label="Действия с сообщением"');
    expect(userCardHtml).toContain('aria-haspopup="menu"');
  });

  it("hides plan v1 badge and passing test-guard pill while showing v2 and failing test-guard", () => {
    expect(
      renderToStaticMarkup(
        <TaskTimelineStepBar step="План" version={1} active />,
      ),
    ).toBe("");
    const v2Html = renderToStaticMarkup(
      <TaskTimelineStepBar step="План" version={2} active />,
    );
    expect(v2Html).toContain('data-plan-version="v2"');
    expect(v2Html).toContain(">v2<");

    const partsHtml = renderToStaticMarkup(
      <TaskPartsList
        parts={[
          {
            key: "R1",
            text: "Passing guard part",
            state: "accepted",
            paths: [],
            requiredChecks: [],
            testGuardPassed: true,
          },
          {
            key: "R2",
            text: "Failing guard part",
            state: "returned",
            paths: [],
            requiredChecks: [],
            testGuardPassed: false,
          },
        ]}
        containerClassName=""
        itemTextClassName=""
        pendingIconClassName=""
      />,
    );
    expect(partsHtml).not.toContain("✓");
    expect(partsHtml).not.toContain(">test-guard<");
    expect(partsHtml).toContain('data-part-test-guard="fail"');
    expect(partsHtml).toContain("Контроль тестов");
    expect(partsHtml).toContain('title="test-guard:');
  });

  it("moves raw source id out of visible meta text into title attribute (VRN-1246 R1)", () => {
    const html = renderToStaticMarkup(
      <TaskTimelineStepBar
        step="План"
        active
        source={{ id: 1508, sender: "Агент", timeLabel: "51 мин" }}
      />,
    );
    expect(html).toContain('data-task-source-meta="true"');
    expect(html).toContain('title="№1508"');
    expect(html).toContain(">Агент · 51 мин<");
    expect(html).not.toContain(">№1508");
  });

  it("compacts deep plan perimeter paths to trailing segments while preserving full path for tooltip and copy", () => {
    expect(formatCompactPlanPath("web/src/lib/i18n/locales/de.json")).toBe(
      "locales/de.json",
    );
    expect(formatCompactPlanPath("web/src/lib/i18n/locales/")).toBe("locales/");
    expect(formatCompactPlanPath("internal/eval/")).toBe("internal/eval/");
    expect(formatCompactPlanPath("web/a.tsx")).toBe("web/a.tsx");
    expect(formatCompactPlanPath("a.go")).toBe("a.go");

    const html = renderToStaticMarkup(
      <TaskPartsList
        parts={[
          {
            key: "R1",
            text: "Обновить переводы",
            state: "open",
            paths: [
              "web/src/lib/i18n/locales/de.json",
              "web/src/lib/i18n/locales/",
            ],
            requiredChecks: [],
          },
        ]}
        containerClassName=""
        itemTextClassName=""
        pendingIconClassName=""
      />,
    );
    expect(html).toContain(">locales/de.json<");
    expect(html).toContain(">locales/<");
    expect(html).toContain('title="Скопировать: web/src/lib/i18n/locales/de.json"');
    expect(html).toContain('title="Скопировать: web/src/lib/i18n/locales/"');
  });
});
