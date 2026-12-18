import type { StateSnapshot } from "@/api/generated/model";

export function taskProvenanceSnapshot() {
  return {
    risks: {
      "task:task-301": { tier: "high", file_count: 12, changed_lines: 640 },
    },
    data: {
      rev: 42,
      tasks: [
        {
          id: "task-301",
          number: 301,
          title: "Обновить пайплайн приёмки",
          kind: "work",
          state: "review",
          superseded_by: "VRN-305",
          request: 901,
          branch: "feat/vrn-301",
          parts: [
            {
              key: "R1",
              text: "Часть R1",
              state: "review",
              request: 901,
              paths: ["internal/desk/work_submit.go"],
            },
          ],
          history: [
            {
              id: 901,
              plan: 2,
              key: "R1",
              body: "Сдача части R1",
              ref: "deadbeef1234",
              at: "2026-05-01T10:00:00Z",
              decision: "",
              reason: "",
              result_risk: {
                tier: "high",
                label: "Строгое ревью",
                source_lines: 180,
                generated_lines: 420,
                unknown_lines: 12,
                reasons: ["Затронуты критические пути."],
              },
            },
          ],
        },
      ],
      letters: [
        {
          id: 10,
          title: "Старое уточнение",
          body: "Это сообщение устарело после правки плана",
          sender: "Агент",
          status: "open",
          task: "task-301",
          thread: "thread-301",
          obsolete: true,
          created_at: "2026-05-01T09:00:00Z",
        },
        {
          id: 11,
          title: "Письмо от коллеги по Slack",
          body: "Посмотрите контракт биллинга",
          sender: "Анна (PM)",
          status: "open",
          task: null,
          thread: "thread-ext-human",
          created_at: "2026-05-01T10:05:00Z",
          provenance: {
            channel: "slack",
            sender_kind: "human",
            integrity: "untrusted",
            suggested_task_id: "task-301",
            audit_findings: [
              "link-stripped",
              { rule_id: "secret-token", description: "Замаскирован токен" },
            ],
          },
        },
        {
          id: 12,
          title: "Предложение от внешнего AI",
          body: "Старый API уже удалён",
          sender: "External Bot",
          status: "open",
          task: null,
          thread: "thread-ext-ai",
          created_at: "2026-05-01T10:10:00Z",
          provenance: {
            channel: "external",
            sender_kind: "agent_external",
            integrity: "untrusted",
            status: "quarantined",
            audit_findings: ["unverified-claim"],
          },
        },
      ],
    },
  } as unknown as StateSnapshot;
}

export function archiveSnapshot() {
  const baseTime = Date.parse("2026-05-10T12:00:00Z");
  const closedArchiveLetters = Array.from({ length: 45 }, (_, idx) => ({
    id: 200 + idx,
    title: `Закрытый архивный тред #${idx}`,
    body: "Закрыто",
    sender: "Vernier",
    status: "closed",
    task: null,
    thread: `closed-thread-${idx}`,
    created_at: new Date(baseTime - idx * 60_000).toISOString(),
  }));

  // Older than all 45 closed threads — would have been dropped by .slice(0, 40)!
  const oldPending = {
    id: 10,
    title: "Старый открытый вопрос",
    body: "Нужно решение",
    sender: "Агент",
    status: "open",
    task: null,
    thread: "old-pending-thread",
    created_at: new Date(baseTime - 100 * 60_000).toISOString(),
  };
  const oldExternal = {
    id: 11,
    title: "Старое внешнее письмо",
    body: "От клиента",
    sender: "Партнёр",
    status: "linked",
    task: null,
    thread: "old-external-thread",
    created_at: new Date(baseTime - 110 * 60_000).toISOString(),
    provenance: {
      channel: "email",
      sender_kind: "human",
      integrity: "untrusted",
    },
  };

  return {
    data: {
      rev: 10,
      tasks: [],
      letters: [...closedArchiveLetters, oldPending, oldExternal],
    },
  } as unknown as StateSnapshot;
}

export function gitActivitySnapshot() {
  return {
    data: {
      rev: 88,
      tasks: [
        {
          id: "task-601",
          number: 601,
          title: "Парная доработка API",
          kind: "work",
          state: "in_progress",
          branch: "feat/vrn-601",
          runs: [
            {
              id: 501,
              part: "R1",
              branch: "feat/vrn-601",
              base: "main",
              root: ".worktrees/vrn-601",
              session_mode: "pair",
            },
          ],
          parts: [
            {
              key: "R1",
              text: "API handler",
              state: "open",
              paths: ["internal/desk/api.go"],
            },
          ],
        },
        {
          id: "task-602",
          number: 602,
          title: "Воркер волны",
          kind: "work",
          state: "in_progress",
          branch: "feat/vrn-602",
          parts: [],
        },
      ],
      runs: [
        {
          id: 502,
          task_id: "task-602",
          part: "R1",
          session_mode: "wave_worker",
          wave_id: "wave-42",
        },
      ],
      letters: [
        {
          id: 701,
          title: "Прямой коммит в main: горячий фикс API",
          body: "Обновлён internal/desk/api.go напрямую в main",
          sender: "Алексей",
          status: "open",
          task: null,
          thread: "oob-701",
          created_at: "2026-12-15T01:00:00Z",
          provenance: {
            channel: "git",
            sender_kind: "human",
            integrity: "untrusted",
            status: "quarantined",
          },
        },
        {
          id: 702,
          title: "Прямой коммит с дрифтом C4",
          body: "Незадекларированный импорт",
          sender: "Иван",
          status: "open",
          task: null,
          thread: "oob-702",
          created_at: "2026-12-15T01:05:00Z",
          provenance: {
            channel: "git",
            sender_kind: "human",
            integrity: "untrusted",
          },
        },
        {
          id: 703,
          title: "Чистый прямой коммит документации",
          body: "Поправил README",
          sender: "Мария",
          status: "open",
          task: null,
          thread: "oob-703",
          created_at: "2026-12-15T01:10:00Z",
          provenance: {
            channel: "git",
            sender_kind: "human",
            integrity: "untrusted",
          },
        },
      ],
      oob_commits: gitActivityCommits(),
    },
  } as unknown as StateSnapshot;
}

function gitActivityCommits() {
  return [
    {
      id: 11,
      repo: "sdd-harness-next",
      branch: "main",
      commit_sha: "abc1234567890",
      parent_sha: "000999888",
      author: "Алексей",
      committed_at: "2026-12-15T01:00:00Z",
      subject: "hotfix: api retry",
      files: ["internal/desk/api.go", "internal/desk/router.go"],
      affected_c4: ["desk"],
      affected_specs: ["mail"],
      affected_adrs: ["ADR-0004"],
      active_task_overlaps: [
        {
          task_key: "VRN-601",
          task_id: "task-601",
          overlapping_paths: ["internal/desk/api.go"],
        },
      ],
      reflexion_ok: true,
      letter_id: 701,
      status: "unreviewed",
      detected_at: "2026-12-15T01:00:05Z",
    },
    {
      id: 12,
      repo: "sdd-harness-next",
      branch: "release/v2",
      commit_sha: "def5678901234",
      author: "Иван",
      committed_at: "2026-12-15T01:05:00Z",
      subject: "refactor: bypass layer",
      files: ["web/src/app.tsx"],
      affected_c4: ["mail-ui"],
      affected_specs: [],
      affected_adrs: [],
      active_task_overlaps: [],
      reflexion_ok: false,
      letter_id: 702,
      status: "unreviewed",
      detected_at: "2026-12-15T01:05:05Z",
    },
    {
      id: 13,
      repo: "sdd-harness-next",
      branch: "main",
      commit_sha: "9998887776665",
      author: "Мария",
      committed_at: "2026-12-15T01:10:00Z",
      subject: "docs: typo fix",
      files: ["README.md"],
      affected_c4: [],
      affected_specs: [],
      affected_adrs: [],
      active_task_overlaps: [],
      reflexion_ok: true,
      letter_id: 703,
      status: "unreviewed",
      detected_at: "2026-12-15T01:10:05Z",
    },
  ];
}
