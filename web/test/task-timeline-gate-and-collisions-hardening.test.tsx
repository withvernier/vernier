import { afterEach, describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { Integration } from "@/api/generated/model";
import { humanPartStateLabel } from "@/features/desk/sheets/sheet-labels";
import { EvidenceList } from "@/features/task-timeline/review-proof";
import { TaskTimeline } from "@/features/task-timeline/task-timeline";
import { MergeAirlockProof } from "@/features/task-timeline/task-timeline-gate";
import { getLocale, type Locale, setLocale } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import {
  computeEntityBlockers,
  detectStreamCollisions,
  resolveEntityGate,
} from "@/lib/vernier-insights/collisions";

const initialLocale = getLocale();
const localeOptions = { persist: false, notifyBridge: false };
afterEach(() => {
  setLocale(initialLocale, localeOptions);
});

function makeEntity(number: number, overrides: Partial<StreamEntity> = {}): StreamEntity {
  const code = `VRN-${number}`;
  return {
    id: code,
    code,
    number,
    title: `Task ${number}`,
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "",
    origin: "internal",
    isPending: false,
    state: "results_due",
    unread: false,
    time: "",
    author: "Agent",
    summary: "",
    branch: `feat/${code.toLowerCase()}`,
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

function makeMerge(overrides: Partial<Integration> = {}): Integration {
  return {
    canMerge: true,
    commits: [],
    conflicts: [],
    repo: "project",
    sha: "1".repeat(40),
    source: "feat/fix",
    target: "release",
    tasks: [],
    ...overrides,
  };
}

describe("localized task timeline and part labels", () => {
  const durations: [Locale, string, string][] = [
    ["en", "23 ms", "1.3 sec"],
    ["ru", "23 мс", "1,3 с"],
    ["fr", "23 ms", "1,3 s"],
  ];
  for (const [locale, ms, seconds] of durations) {
    it(`formats milliseconds and decimal seconds in ${locale} review proof`, () => {
      setLocale(locale, localeOptions);
      const html = renderToStaticMarkup(
        <EvidenceList
          evidence={[]}
          partKey="R1"
          outcomes={[23, 1300].map((duration, index) => ({
            check_key: `check-${index}`,
            source: "evaluate",
            passed: true,
            exit_code: 0,
            duration_ms: duration,
          }))}
        />,
      ).replace(/\s+/g, " ");
      expect(html).toContain(`${ms} · exit 0`);
      expect(html).toContain(`${seconds} · exit 0`);
    });
  }

  const dirtyHeadings = [
    ["en", "Uncommitted files"],
    ["ru", "Незакоммиченные файлы"],
    ["fr", "Fichiers non commités"],
  ] as const;
  for (const [locale, heading] of dirtyHeadings) {
    it(`localizes the ${locale} dirty-file heading with and without a branch`, () => {
      setLocale(locale, localeOptions);
      for (const dirtyBranch of ["release", undefined]) {
        const merge = makeMerge({ dirtyBranch, dirtyPaths: ["src/index.ts"], mergeBlocked: "Dirty checkout" });
        const html = renderToStaticMarkup(<MergeAirlockProof merge={merge} parts={[]} mergeEvidence={[]} />);
        expect(html).toContain(`${heading}${dirtyBranch ? " (release)" : ""}:`);
        expect(html).toContain("src/index.ts");
      }
    });
  }

  const partLabels = [
    ["en", "resubmission required", "waiting"],
    ["ru", "требуется повторная сдача", "ожидает"],
  ] as const;
  for (const [locale, resubmit, waiting] of partLabels) {
    it(`distinguishes a required resubmission from a missing result in ${locale}`, () => {
      setLocale(locale, localeOptions);
      expect(humanPartStateLabel(" RESUBMIT ")).toBe(resubmit);
      expect(humanPartStateLabel("missing")).toBe(waiting);
    });
  }
});

describe("task timeline merge gate and plan preflight", () => {
  const paths = Array.from({ length: 7 }, (_, index) => `src/shared-${index + 1}.ts`);
  const plan = makeEntity(1100, { paths, state: "plan_review", isPending: true });

  it("shows all five overlapping tasks and counts five hidden files when two of seven are shown", () => {
    setLocale("en", localeOptions);
    const peers = [1101, 1102, 1103, 1104, 1105].map((number) =>
      makeEntity(number, { paths, state: "merge_due", isPending: true, liveRef: { merge: makeMerge() } }),
    );
    const allEntities = [plan, ...peers];
    expect(detectStreamCollisions(allEntities)[0]?.sharedPaths).toEqual(paths.slice(0, 4));
    const html = renderToStaticMarkup(
      <TaskTimeline entity={plan} allEntities={allEntities} onOpenRelatedTask={() => {}} />,
    );
    expect(html).toContain('data-preflight-blockers="5"');
    expect(html).toContain("Plan preflight: overlaps with active branches");
    expect(html.match(/>Open<svg/g)).toHaveLength(5);
    for (const peer of peers) expect(html).toContain(peer.code);
    expect(html.match(/src\/shared-1\.ts, src\/shared-2\.ts \(\+5\)/g)).toHaveLength(5);
    expect(html).not.toContain("(+2)");
  });

  it("uses the actual target and recommends merging only when readiness is confirmed", () => {
    const cases = [
      [makeMerge(), "Готово к слиянию в release — лучше влить сначала"],
      [makeMerge({ target: "main" }), "Готово к слиянию в main — лучше влить сначала"],
      [makeMerge({ canMerge: false, mergeBlocked: "Busy" }), "Слияние в release заблокировано"],
      [makeMerge({ canMerge: true, mergeBlocked: "Busy" }), "Слияние в release заблокировано"],
      [makeMerge({ canMerge: false }), "Слияние в release заблокировано"],
      [makeMerge({ canMerge: undefined }), "Ожидает слияния в release"],
      [makeMerge({ target: "" }), "Ожидает слияния"],
    ] as const;
    for (const [merge, reason] of cases) {
      const peer = makeEntity(1110, {
        paths,
        isPending: true,
        state: "merge_due",
        liveRef: { merge },
      });
      expect(computeEntityBlockers(plan, [plan, peer]).map((b) => b.reason)).toEqual([reason]);
    }
  });

  it("keeps evidence-complete tasks with a pending merge in the merge gate and collision analysis", () => {
    const awaitingMerge = makeEntity(1120, {
      paths,
      isPending: true,
      state: "evidence_complete",
      liveRef: { merge: makeMerge() },
      parts: [{ key: "R1", state: "accepted", text: "Approved", paths, requiredChecks: [] }],
    });
    const checksOnly = { ...awaitingMerge, isPending: false, liveRef: undefined };
    const explicitlyClosed = { ...awaitingMerge, closedStatus: "merged" };
    expect(resolveEntityGate(awaitingMerge)).toBe("merge_airlock");
    expect(resolveEntityGate({ ...awaitingMerge, state: "merge_due" })).toBe("merge_airlock");
    expect(resolveEntityGate(checksOnly)).toBe("closed");
    expect(resolveEntityGate(explicitlyClosed)).toBe("closed");
    expect(renderToStaticMarkup(<TaskTimeline entity={awaitingMerge} />)).toContain('data-entity-gate="merge_airlock"');
    expect(computeEntityBlockers(plan, [plan, awaitingMerge]).map((b) => b.peerCode)).toEqual([awaitingMerge.code]);
    expect(computeEntityBlockers(plan, [plan, checksOnly])).toEqual([]);
    expect(computeEntityBlockers(plan, [plan, explicitlyClosed])).toEqual([]);
  });
});
