import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import {
  stripPartKeyPrefix,
  TaskPartsList,
} from "@/features/task-timeline/task-timeline-parts";
import {
  formatReadableProse,
  isClosedReasonInLetters,
  isTextRedundantWithBody,
  TaskDescriptionBlock,
} from "@/features/task-timeline/task-timeline-prose";
import { ProposalBody, TaskTimeline } from "@/features/task-timeline/task-timeline";
import { originalLetter } from "@/features/task-timeline/timeline";
import { getLocale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-567",
    code: "VRN-567",
    number: 567,
    title: "Verify rollout",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "in_progress",
    unread: false,
    time: "12:00",
    author: "Agent",
    summary: "",
    branch: "feat/verify-rollout",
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
    hasConversation: true,
    hasDiff: false,
    ...overrides,
  };
}

function makeLetter(
  overrides: Partial<StreamEntity["letters"][number]> = {},
): StreamEntity["letters"][number] {
  return {
    id: 1,
    parent: null,
    sender: "Agent",
    title: "Verify rollout",
    body: "Original rollout proposal",
    createdAt: "2026-12-20T12:00:00Z",
    timeLabel: "12:00",
    status: "accepted",
    ...overrides,
  };
}

const digest = "0123456789abcdef".repeat(4);
const hashAssignment = "sha256=" + digest;
const proseDigest = "Digest: " + hashAssignment;
const shortenedDigest = "Digest: `sha256=0123456789ab…`";

describe("Timeline checksum formatting", () => {
  it("shortens prose while preserving complete URL destinations and references", () => {
    const url = "https://example.test/bundle?" + hashAssignment;
    const relative = "./bundle?" + hashAssignment;
    const body = [
      "[Bundle](" + url + ")",
      "<" + url + ">",
      url,
      "[Reference][artifact]",
      "[Local](" + relative + ")",
      proseDigest,
      "[artifact]: " + url,
    ].join("\n\n");

    const formatted = formatReadableProse(body);
    expect(formatted).toBe(body.replace(proseDigest, shortenedDigest));
    const html = renderToStaticMarkup(<MarkdownProse content={formatted} />);
    expect(html.split('href="' + url + '"')).toHaveLength(5);
    expect(html).toContain('title="' + relative + '"');
    expect(html).toContain("<code>sha256=0123456789ab…</code>");
  });

  const cases = [
    "```sh\nCOMMAND\n```",
    "> ```sh\n> COMMAND\n> ```",
    "> 1. ~~~sh\n>    COMMAND\n>    ~~~",
    "- ```sh\n  COMMAND\n  ```",
    "    COMMAND",
    "\tCOMMAND",
    "Run `COMMAND`",
    "Run `` COMMAND with `literal` ticks ``",
    "Run `` COMMAND\nwith `literal` ticks ``",
  ];
  for (const source of cases) {
    it("keeps the command intact in " + JSON.stringify(source), () => {
      const code = source.replace("COMMAND", "echo " + hashAssignment);
      expect(formatReadableProse(code + "\n\n" + proseDigest)).toBe(
        code + "\n\n" + shortenedDigest,
      );
    });
  }
});

describe("Timeline description comparison", () => {
  const cases = [
    ["Run the rollout after the preflight validation passes in west", "Run the rollout after the preflight validation passes in east"],
    ["# Run\n\n```sh\necho west\n```", "# Run\n\n```sh\necho east\n```"],
    ["Retry\n\n~~~sh\necho west\n~~~", "Retry"],
    ["Run `printf 'a  b'`", "Run `printf 'a b'`"],
    ["Run `rm Report.txt`", "Run `rm report.txt`"],
    ["OK", "broken"],
    ["Enable caching", "Reenable caching"],
    ["Use C#", "Use C"],
    ["Use C", "Use C#"],
    ["Filter x > 0", "Filter x 0"],
    ["Move a_b", "Move a b"],
    ["Use API_KEY", "Use API KEY"],
    ["Open proposal", "Open proposal.md"],
  ];
  for (const [summary, body] of cases) {
    it("keeps " + JSON.stringify(summary) + " visible alongside " + JSON.stringify(body), () => {
      expect(isTextRedundantWithBody(summary, body)).toBe(false);
    });
  }

  it("suppresses a complete repeated phrase and an identical fenced command", () => {
    expect(isTextRedundantWithBody("Enable caching", "**Enable caching**. Then run checks.")).toBe(true);
    const command = "```sh\necho west\n```";
    expect(isTextRedundantWithBody(command, "# Run\n\n" + command)).toBe(true);
  });

  it("deduplicates an ellipsis preview only when its complete text opens the body", () => {
    const opening = "Run the rollout after the preflight validation passes in";
    const body = opening + " east, then confirm deployment.";
    expect(isTextRedundantWithBody(opening + " east…", body)).toBe(true);
    expect(isTextRedundantWithBody(opening + " west…", body)).toBe(false);
    expect(isTextRedundantWithBody(opening + " ea…", body)).toBe(false);
  });

  it("preserves code indentation at the start of every description source", () => {
    const body = "\n    # shell comment";
    const fixtures = [
      { entity: makeEntity(), sourceBody: body },
      { entity: makeEntity({ openspecFiles: [{ path: "changes/rollout/proposal.md", body }] }) },
      { entity: makeEntity({ summary: body }) },
    ];
    for (const props of fixtures) {
      const html = renderToStaticMarkup(
        <TaskDescriptionBlock {...props} incoming={false} cleanTitle="Verify rollout" />,
      );
      expect(html).toContain("<code># shell comment");
      expect(html).not.toContain("<h1");
    }
  });

  it("selects the exact proposal filename when a similarly named file appears first", () => {
    const html = renderToStaticMarkup(
      <TaskDescriptionBlock
        entity={makeEntity({
          openspecFiles: [
            { path: "changes/rollout/not-proposal.md", body: "Wrong proposal body" },
            { path: "changes/rollout/proposal.md", body: "Expected proposal body" },
          ],
        })}
        incoming={false}
        cleanTitle="Verify rollout"
      />,
    );
    expect(html).toContain("Expected proposal body");
    expect(html).not.toContain("Wrong proposal body");
  });

  it("keeps commands in the description when only the heading repeats in the result", () => {
    const html = renderToStaticMarkup(
      <TaskDescriptionBlock
        entity={makeEntity()}
        sourceBody="Retry\n\n```sh\necho west\n```"
        excludeText="Retry"
        incoming={false}
        cleanTitle="Verify rollout"
      />,
    );
    expect(html).toContain("echo west");
  });

  it("deduplicates only a complete system close reason, preserving negations and line endings", () => {
    const notice = makeLetter({ body: "Task closed by operator.\r\n\r\nReason: Not Fixed" });
    expect(isClosedReasonInLetters("Fixed", [notice])).toBe(false);
    expect(isClosedReasonInLetters("Not Fixed", [notice])).toBe(true);
    expect(isClosedReasonInLetters("Fixed\nVerified", [
      makeLetter({ body: "Task closed by operator.\r\n\r\nReason: Fixed\r\nVerified" }),
    ])).toBe(true);
    expect(isClosedReasonInLetters("Fixed", [
      makeLetter({ senderKind: "system", body: "Not Fixed" }),
    ])).toBe(false);
  });
});

describe("Timeline part criteria", () => {
  it("preserves part ranges while stripping a duplicated standalone key", () => {
    expect(stripPartKeyPrefix("R1", "R1-R3: update all")).toBe("R1-R3: update all");
    expect(stripPartKeyPrefix("R1", "R1 – R3: update all")).toBe("R1 – R3: update all");
    expect(stripPartKeyPrefix("R1", "R1: update first")).toBe("update first");
    expect(stripPartKeyPrefix("R1", "R1 — update first")).toBe("update first");
  });

  it("renders a double-backtick code span with a literal backtick alongside a simple span", () => {
    const html = renderToStaticMarkup(
      <TaskPartsList
        parts={[{
          key: "R1",
          text: "R1: Render `` a`b `` and `ordinary`",
          state: "pending",
          paths: [],
          requiredChecks: [],
        }]}
        containerClassName=""
        itemTextClassName=""
        pendingIconClassName=""
      />,
    );
    expect(html).toMatch(/<code[^>]*>a`b<\/code> and <code[^>]*>ordinary<\/code>/);
    expect(html).not.toContain("``");
  });
});

describe("Timeline source letter selection", () => {
  it("shows the active proposal body and source number in either root letter order", () => {
    const rejected = makeLetter({ id: 1, status: "rejected", body: "Old proposal body" });
    const current = makeLetter({ id: 2, status: "pending", body: "Current proposal body" });
    for (const letters of [[rejected, current], [current, rejected]]) {
      const entity = makeEntity({ isPending: true, liveRef: { letterId: 2 }, letters });
      expect(originalLetter(entity)).toBe(current);
      const html = renderToStaticMarkup(<TaskTimeline entity={entity} />);
      expect(html).toContain("Current proposal body");
      expect(html).toContain('data-task-source-meta="true"');
      expect(html).toContain('title="№2"');
      expect(html).toContain(">Agent · 12:00<");
      expect(html).not.toContain("№2 · Agent");
      expect(html).not.toContain("Old proposal body");
    }
  });

  it("finds the oldest accepted root for an existing task without selecting a private reply", () => {
    const original = makeLetter({ id: 4 });
    const later = makeLetter({ id: 5 });
    const reply = makeLetter({ id: 3, parent: 4 });
    const privateRoot = makeLetter({ id: 2, private: true });
    const obsoleteRoot = makeLetter({ id: 1, obsolete: true });
    const letters = [later, reply, privateRoot, original, obsoleteRoot];
    for (const order of [letters, [...letters].reverse()]) {
      expect(originalLetter(makeEntity({ letters: order }))).toBe(original);
    }
  });
});

describe("Timeline localized labels", () => {
  const draft = "```vrn-plan\n[{\"Text\":\"Verify rollout settings\"}]\n```";
  const locales = [
    { locale: "en", show: "Show full description", original: "Plan from letter", parts: "Plan parts", review: "Requires separate approval", auto: "Server approves on acceptance", multiple: "Server accepts and approves · block 1 of 2", blocked: "Block 1 of 2 · no automatic approval", returned: "After return · #2" },
    { locale: "ru", show: "Показать полностью", original: "План из письма", parts: "Части плана", review: "На отдельное утверждение", auto: "Утвердится сервером при принятии", multiple: "Примет и утвердит сервер · блок 1 из 2", blocked: "Блок 1 из 2 · без автоутверждения", returned: "После возврата · №2" },
  ] as const;

  for (const labels of locales) {
    it("renders description, plan and return labels in " + labels.locale, () => {
      const previous = getLocale();
      setLocale(labels.locale, { persist: false, notifyBridge: false });
      try {
        const description = renderToStaticMarkup(
          <TaskDescriptionBlock entity={makeEntity()} sourceBody={"a".repeat(901)} incoming={false} cleanTitle="Verify rollout" />,
        );
        expect(description).toContain(labels.show);
        const original = renderToStaticMarkup(<ProposalBody body={draft} original />);
        expect(original).toContain(labels.original);
        expect(original).toContain(labels.parts);
        expect(renderToStaticMarkup(<ProposalBody body={draft} approvalReason="plan_review" />)).toContain(labels.review);
        expect(renderToStaticMarkup(<ProposalBody body={draft} allowOneClickPlanDraft />)).toContain(labels.auto);
        const multiple = draft + "\n\n" + draft.replace("settings", "logs");
        expect(renderToStaticMarkup(<ProposalBody body={multiple} allowOneClickPlanDraft />)).toContain(labels.multiple);
        expect(renderToStaticMarkup(<ProposalBody body={multiple} approvalReason="private" />)).toContain(labels.blocked);

        const entity = makeEntity({
          isPending: true,
          liveRef: { requestId: 3, partKey: "R1" },
          markdownBody: '[{"Text":"Verify rollout settings"}]',
          history: [{ id: 2, key: "R1", decision: "return", at: "12:00", reason: "Check region" }],
        });
        const html = renderToStaticMarkup(<TaskTimeline entity={entity} />);
        expect(html).toContain(labels.parts);
        expect(html).toContain(labels.returned);
        const otherPart = { ...entity, liveRef: { ...entity.liveRef, partKey: "R2" } };
        expect(renderToStaticMarkup(<TaskTimeline entity={otherPart} />)).not.toContain(labels.returned);
      } finally {
        setLocale(previous, { persist: false, notifyBridge: false });
      }
    });
  }

  it("renders localized test-guard badge in TaskPartsList across en, ru, and Tier-2 locales", () => {
    const previous = getLocale();
    const cases = [
      { locale: "en" as const, guardLabel: "Test guard" },
      { locale: "ru" as const, guardLabel: "Контроль тестов" },
      { locale: "de" as const, guardLabel: "Testwächter" },
      { locale: "ja" as const, guardLabel: "テストガード" },
    ];
    try {
      for (const c of cases) {
        setLocale(c.locale, { persist: false, notifyBridge: false });
        const html = renderToStaticMarkup(
          <TaskPartsList
            parts={[
              {
                key: "R1",
                text: "Verify checks",
                state: "review",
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
        expect(html).toContain('data-part-test-guard="fail"');
        expect(html).toContain(`>${c.guardLabel}<`);
      }
    } finally {
      setLocale(previous, { persist: false, notifyBridge: false });
    }
  });
});
