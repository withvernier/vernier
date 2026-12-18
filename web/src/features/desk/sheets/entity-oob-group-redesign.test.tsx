import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import type { DeskNavigator } from "@/lib/nav-graph";
import type { StreamEntity } from "@/lib/stream-items";
import { EntityGitImpact } from "./entity-git-impact";
import { EntityOverview } from "./entity-overview";
import { EntityQuarantine } from "./entity-quarantine";
import { EntitySheet } from "./entity-sheet";
import type { EntitySheetProps } from "./use-entity-sheet";

const noop = () => {};

const noopNav: DeskNavigator = {
  openTask: noop,
  openTaskThread: noop,
  openReview: noop,
  openKnowledge: noop,
};

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-549",
    code: "VRN-549",
    number: 549,
    title: "P1: Унифицировать анатомию EntitySheet",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "results_due",
    unread: false,
    time: "19:00",
    author: "Агент",
    summary: "",
    branch: "main",
    parentTaskId: null,
    paths: [],
    unblocks: [],
    openspecFiles: [],
    parts: [],
    runs: [],
    inputChecks: [],
    history: [],
    letters: [],
    timeline: [],
    markdownBody: "",
    hasConversation: false,
    hasDiff: false,
    ...overrides,
  };
}

function makeSheetProps(
  entity: StreamEntity,
  allEntities: StreamEntity[] = [entity],
): EntitySheetProps {
  return {
    entity,
    allEntities,
    remarks: [],
    replyTargetId: null,
    diffOpen: false,
    specOpen: false,
    nav: noopNav,
    canClose: true,
    onOpenDiffSheet: noop,
    onOpenSpecSheet: noop,
    onCloseSheet: noop,
    onOpenRelatedTask: noop,
    onSelectReplyTarget: noop,
    onQuoteToReply: noop,
    onAddTextRemark: noop,
    onUpdateRemark: noop,
    onDeleteRemark: noop,
    onAnswerQuestion: noop,
    onDecideCritical: noop,
    onOpenReturnDialog: noop,
    onOpenCloseDialog: noop,
  };
}

function makeOob(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return makeEntity({
    id: "MAIL-910",
    code: "MAIL-910",
    number: 910,
    title: "fix(cli,desk): attach operator Bearer token",
    origin: "external_human",
    quarantined: true,
    isPending: true,
    channelLabel: "Git · main",
    summary: "Прямой коммит в ветку `main` мимо harness",
    oobCommit: {
      id: 11,
      repo: "vernier",
      commitSha: "91f0dfb1234567890abcdef",
      branch: "main",
      author: "Alexander",
      committedAt: "2026-12-18T18:50:00Z",
      subject: "fix(cli,desk): attach operator Bearer token",
      status: "open",
      detectedAt: "2026-12-18T18:51:00Z",
      files: [
        "internal/agentcli/client.go",
        "internal/agentcli/operator_test.go",
        "internal/desk/db.go",
        "openspec/architecture.yaml",
        "internal/desk/db_socket_test.go",
        "scripts/pagesgen/vitepress_pages.go",
      ],
      affectedC4: ["agent", "desk"],
      affectedSpecs: [
        "agent-inbox",
        "work-review",
        "context-sources",
        "mail",
        "spec-governance",
        "worktree-git",
      ],
      affectedAdrs: Array.from(
        { length: 24 },
        (_, i) => `ADR-${String(i + 1).padStart(4, "0")}`,
      ),
      activeTaskOverlaps: [],
      reflexionOk: true,
    },
    ...overrides,
  });
}

describe("EntitySheet reading order & mergeBlocked deduplication", () => {
  it("renders h2 title above quarantine and git-impact cards for OOB commits", () => {
    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(makeOob())),
    );

    const h2Idx = html.indexOf("<h2");
    const quarantineIdx = html.indexOf('data-quarantine-banner="true"');
    const impactIdx = html.indexOf('data-oob-impact-card="true"');

    expect(h2Idx).toBeGreaterThan(-1);
    expect(quarantineIdx).toBeGreaterThan(h2Idx);
    expect(impactIdx).toBeGreaterThan(quarantineIdx);
    expect(html).toContain('data-slot="markdown-prose"');
    expect(html).toMatch(/<code\b[^>]*>main<\/code>/);
    expect(html).not.toContain("`main`");
  });

  it("renders h2 title above quarantine strip for External AI messages", () => {
    const extAi = makeEntity({
      id: "MAIL-911",
      code: "MAIL-911",
      number: 911,
      title: "Замечания по пагинации /api/state",
      origin: "external_ai",
      quarantined: true,
      isPending: true,
      channelLabel: "Claude",
      summary: "Ответ `/api/state` превышает лимит",
      auditFindings: ["Внешний AI ссылается на непроверенный размер ответа"],
    });

    const html = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(extAi)),
    );

    expect(html.indexOf("<h2")).toBeLessThan(
      html.indexOf('data-quarantine-banner="true"'),
    );
    expect(html).toMatch(/<code\b[^>]*>\/api\/state<\/code>/);
    expect(html).toContain(
      "Внешний AI ссылается на непроверенный размер ответа",
    );
  });

  it("omits duplicate mergeBlocked banner while keeping active run banner", () => {
    const blockedMerge = makeEntity({
      state: "merge_due",
      kind: "merge",
      level: "L4",
      isPending: true,
      liveRef: {
        taskId: "task-549",
        merge: {
          repo: "vernier",
          target: "main",
          sha: "abcdef1234567890",
          commits: [],
          tasks: [],
          canMerge: false,
          mergeBlocked: "Нет команды L4 для сценария bun test",
        },
      },
    });

    const blockedHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(blockedMerge)),
    );
    expect(blockedHtml).not.toContain("к сверке ↓");

    const runningTask = makeEntity({
      runs: [
        {
          id: 723,
          part: "R1",
          branch: "pair/card-redesign",
          base: "main",
          root: "/repo",
        },
      ],
    });
    const runningHtml = renderToStaticMarkup(
      React.createElement(EntitySheet, makeSheetProps(runningTask)),
    );
    expect(runningHtml).toContain('data-entity-live-worker="true"');
    expect(runningHtml).toContain("Агент работает");
  });
});

describe("EntityGitImpact compact contour & files", () => {
  const renderImpact = (oobFilesExpanded: boolean) =>
    renderToStaticMarkup(
      React.createElement(EntityGitImpact, {
        entity: makeOob(),
        onOpenRelatedTask: noop,
        oobFilesExpanded,
        setOobFilesExpanded: noop,
        driftChecking: false,
        driftResult: null,
        driftError: null,
        handleCheckOobDrift: async () => {},
        openDocLink: noop,
        openC4Link: noop,
      }),
    );

  it("collapses extra specs, all 24 ADRs into one chip, and limits files to 4", () => {
    const html = renderImpact(false);

    expect(html).toContain('data-flow-link="c4:agent"');
    expect(html).toContain('data-flow-link="c4:desk"');
    expect(html).toContain('data-flow-link="doc:openspec/specs/agent-inbox"');
    expect(html).toContain('data-flow-link="doc:openspec/specs/work-review"');
    expect(html).not.toContain('data-flow-link="doc:openspec/specs/mail"');
    expect(html).toContain('data-oob-specs-toggle="true"');
    expect(html).toContain("+4 спеки ▾");

    expect(html).toContain('data-oob-adr-toggle="true"');
    expect(html).toContain("ADR (24) ▾");
    expect(html).not.toContain('data-oob-adr-grid="true"');
    expect(html).not.toContain('data-flow-link="doc:adr-0001"');

    expect(html).toContain("internal/agentcli/client.go");
    expect(html).toContain("openspec/architecture.yaml");
    expect(html).not.toContain("internal/desk/db_socket_test.go");
    expect(html).toContain('data-oob-files-toggle="true"');
    expect(html).toContain("+2 файла ▾");

    const driftMatches = html.match(/data-oob-check-drift="true"/g) ?? [];
    expect(driftMatches).toHaveLength(1);
  });

  it("renders all files and collapse label when oobFilesExpanded is true", () => {
    const html = renderImpact(true);
    expect(html).toContain("internal/desk/db_socket_test.go");
    expect(html).toContain("scripts/pagesgen/vitepress_pages.go");
    expect(html).toContain("Свернуть ▴");
  });
});

describe("EntityQuarantine compact strip", () => {
  it("renders compact quarantine bar with controls and audit findings", () => {
    const html = renderToStaticMarkup(
      React.createElement(EntityQuarantine, {
        entity: makeEntity({ origin: "external_ai", channelLabel: "Claude" }),
        onOpenRelatedTask: noop,
        quarantinePending: null,
        selectedLinkTask: "",
        setSelectedLinkTask: noop,
        supersededTarget: null,
        isQuarantined: true,
        suggestedTaskTarget: null,
        activeOpenTasks: [
          makeEntity({ code: "VRN-903", title: "L4 preflight" }),
        ],
        handleLinkSelectedTask: async () => {},
        auditFindings: ["Непроверенный размер ответа"],
        handleQuarantineClick: async () => {},
      }),
    );

    expect(html).toContain('data-quarantine-banner="true"');
    expect(html).toContain('data-quarantine-task-picker="true"');
    expect(html).toContain('data-quarantine-audit-findings="true"');
    expect(html).toContain("Карантин");
    expect(html).toContain("Claude");
    expect(html).toContain("Привязать к задаче");
    expect(html).toContain("Создать задачу");
    expect(html).toContain('aria-label="Оставить в карантине / отклонить"');
    expect(html).toContain("Непроверенный размер ответа");
    expect(html).not.toContain(
      "Внешнее сообщение изолировано от рабочего контекста",
    );
  });
});

describe("EntityOverview group card & Markdown summary", () => {
  it("renders progress bar, 3 metrics, and first 8 child tasks for a group", () => {
    const group = makeEntity({
      id: "group-101",
      code: "VRN-101",
      number: 101,
      title: "Разработка CTX Next",
      kind: "group",
      state: "open",
    });

    const childSpecs: Array<Partial<StreamEntity>> = [
      { state: "done", parentTaskId: "group-101" },
      { state: "evidence_complete", parentTaskId: "VRN-101" },
      { state: "plan_review", isPending: true, parentTaskId: "group-101" },
      { state: "results_due", parentTaskId: "VRN-101" },
      { state: "results_due", parentTaskId: "VRN-101" },
      ...Array.from({ length: 5 }, () => ({
        state: "done",
        parentTaskId: "group-101",
      })),
    ];
    const children = childSpecs.map((spec, idx) =>
      makeEntity({
        id: `c${idx + 1}`,
        code: `VRN-${201 + idx}`,
        title: `Task ${idx + 1}`,
        ...spec,
      }),
    );

    const html = renderToStaticMarkup(
      React.createElement(
        EntitySheet,
        makeSheetProps(group, [group, ...children]),
      ),
    );

    expect(html).toContain('data-group-summary="true"');
    expect(html).toContain('data-group-progress="true"');
    expect(html).toContain("7/10");
    expect(html).toContain("прогресс 70%");
    expect(html).toContain("В работе");
    expect(html).toContain("Ждут решения");
    expect(html).toContain("Завершены");
    expect(html).toContain('data-group-child="VRN-201"');
    expect(html).toContain('data-group-child="VRN-208"');
    expect(html).not.toContain('data-group-child="VRN-209"');
    expect(html).toContain('data-group-children-toggle="true"');
    expect(html).toContain("Показать все (+2)");
    expect(html).not.toContain("Подзадачи (");
  });

  it("renders empty message when a group has no child tasks", () => {
    const emptyGroup = makeEntity({
      id: "group-empty",
      code: "VRN-102",
      number: 102,
      title: "Пустая группа",
      kind: "group",
      state: "open",
    });

    const html = renderToStaticMarkup(
      React.createElement(EntityOverview, {
        entity: emptyGroup,
        allEntities: [emptyGroup],
        onOpenRelatedTask: noop,
      }),
    );

    expect(html).toContain('data-group-empty="true"');
    expect(html).toContain("В группе пока нет дочерних задач");
    expect(html).toContain("0/0");
  });
});
