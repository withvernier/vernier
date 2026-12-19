import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import {
  StreamEntityRow,
  type StreamEntityRowProps,
} from "@/features/desk/stream-entity-row";
import { buildActiveCollisionsMap } from "@/features/desk/stream-sheet-filters";
import type { StreamEntity } from "@/lib/stream-items";
import {
  computeEntityBlockers,
  detectStreamCollisions,
} from "@/lib/vernier-insights/collisions";
import { collectEntityPaths } from "@/lib/vernier-insights/paths";

const noop = () => {};

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-579",
    code: "VRN-579",
    number: 579,
    title: "Честные коллизии в Потоке",
    kind: "work",
    level: "L2",
    risk: "low",
    riskReason: "test",
    origin: "internal",
    isPending: false,
    state: "results_due",
    unread: false,
    time: "12:00",
    author: "Агент",
    summary: "test",
    branch: "feat/vrn-579-r1",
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

function makeOobMail(
  code: string,
  files: string[],
  overrides: Partial<StreamEntity> = {},
): StreamEntity {
  const num = Number(code.replace(/\D+/g, "")) || 1;
  return makeEntity({
    id: code,
    code,
    number: num,
    title: `OOB commit ${code}`,
    kind: "review",
    level: "L1",
    origin: "external_human",
    isPending: true,
    state: "open",
    branch: "main",
    paths: files,
    oobCommit: {
      id: num,
      repo: "local",
      commitSha: `abc${num}def`,
      branch: "main",
      author: "Dev",
      subject: `Direct commit ${code}`,
      committedAt: "2026-12-18T10:00:00Z",
      detectedAt: "2026-12-18T10:01:00Z",
      status: "unreviewed",
      files,
      affectedC4: [],
      affectedSpecs: [],
      affectedAdrs: [],
      activeTaskOverlaps: [],
    },
    ...overrides,
  });
}

function renderRow(
  item: StreamEntity,
  variant: StreamEntityRowProps["variant"],
  overrides: Partial<StreamEntityRowProps> = {},
): string {
  return renderToStaticMarkup(
    React.createElement(StreamEntityRow, {
      item,
      variant,
      entities: overrides.entities ?? [item],
      sheets: [],
      activeCollisionsByCode: new Map(),
      batchState: {
        selectionActive: false,
        greenByTaskCode: new Map(),
        selectedIds: new Set(),
        toggleGreenRequests: noop,
      } as unknown as StreamEntityRowProps["batchState"],
      query: "",
      hoveredCodeRef: { current: null },
      onOpenEntity: noop,
      onStackEntity: noop,
      ...overrides,
    }),
  );
}

describe("VRN-579: honest stream collisions (paths.ts & collisions.ts)", () => {
  it("excludes already-accepted parts from collectEntityPaths even when e.paths was flattened", () => {
    const entity = makeEntity({
      code: "VRN-570",
      paths: [
        "web/src/accepted-only.tsx",
        "web/test/",
        "web/src/shared.tsx",
        "web/src/active-r2.tsx",
      ],
      parts: [
        {
          key: "R1",
          text: "Accepted part",
          state: "accepted",
          paths: ["web/src/accepted-only.tsx", "web/test/", "web/src/shared.tsx"],
          requiredChecks: [],
        },
        {
          key: "R2",
          text: "Active part",
          state: "missing",
          paths: ["web/src/shared.tsx", "web/src/active-r2.tsx"],
          requiredChecks: [],
        },
      ],
    });

    const collected = collectEntityPaths(entity);
    expect(collected).toContain("web/src/shared.tsx");
    expect(collected).toContain("web/src/active-r2.tsx");
    expect(collected).not.toContain("web/src/accepted-only.tsx");
    expect(collected).not.toContain("web/test/");
  });

  it("drops paths of single accepted part on non-merge task, but keeps them for pending L4 merge", () => {
    const donePartTask = makeEntity({
      code: "VRN-571",
      state: "results_due",
      level: "L2",
      paths: ["web/src/already-merged.tsx"],
      parts: [
        {
          key: "R1",
          text: "Accepted",
          state: "approved",
          paths: ["web/src/already-merged.tsx"],
          requiredChecks: [],
        },
      ],
    });
    expect(collectEntityPaths(donePartTask)).toEqual([]);

    const pendingMergeTask = makeEntity({
      code: "VRN-572",
      kind: "merge",
      level: "L4",
      isPending: true,
      state: "merge_due",
      paths: ["web/src/waiting-merge.tsx"],
      parts: [
        {
          key: "R1",
          text: "Accepted waiting L4 merge",
          state: "accepted",
          paths: ["web/src/waiting-merge.tsx"],
          requiredChecks: [],
        },
      ],
    });
    expect(collectEntityPaths(pendingMergeTask)).toEqual([
      "web/src/waiting-merge.tsx",
    ]);
  });

  it("does not raise false MAIL-* oob_overlap on broad directory prefixes like web/test/, e2e/, internal/desk/", () => {
    const task = makeEntity({
      code: "VRN-579",
      runs: [{ id: 767, part: "R1", branch: "feat/vrn-579-r1", base: "main", root: "/wt" }],
      paths: ["web/test/", "e2e/", "internal/desk/", "web/src/features/desk/stream-entity-row.tsx"],
      parts: [
        {
          key: "R1",
          text: "Work",
          state: "missing",
          paths: ["web/test/", "e2e/", "internal/desk/", "web/src/features/desk/stream-entity-row.tsx"],
          requiredChecks: [],
        },
      ],
    });
    const mailTest = makeOobMail("MAIL-667", ["web/test/unrelated.test.tsx", "e2e/smoke.spec.ts"]);
    const mailDesk = makeOobMail("MAIL-361", ["internal/desk/other_handler.go"]);

    const collisions = detectStreamCollisions([task, mailTest, mailDesk]);
    expect(collisions).toEqual([]);
  });

  it("keeps honest exact-file oob_overlap and ignores resolved or MAIL-vs-MAIL OOB pairs", () => {
    const task = makeEntity({
      code: "VRN-580",
      paths: ["web/src/lib/vernier-insights/collisions.ts"],
      parts: [
        {
          key: "R1",
          text: "Work",
          state: "review",
          paths: ["web/src/lib/vernier-insights/collisions.ts"],
          requiredChecks: [],
        },
      ],
    });
    const activeMail = makeOobMail("MAIL-668", [
      "web/src/lib/vernier-insights/collisions.ts",
    ]);
    const otherMail = makeOobMail("MAIL-669", [
      "web/src/lib/vernier-insights/collisions.ts",
    ]);
    const resolvedMail = makeOobMail(
      "MAIL-670",
      ["web/src/lib/vernier-insights/collisions.ts"],
      {
        isPending: false,
        state: "acknowledged",
        oobCommit: {
          id: 670,
          repo: "local",
          commitSha: "abc670",
          branch: "main",
          author: "Dev",
          subject: "Resolved OOB",
          committedAt: "2026-12-18T10:00:00Z",
          detectedAt: "2026-12-18T10:01:00Z",
          status: "acknowledged",
          files: ["web/src/lib/vernier-insights/collisions.ts"],
          affectedC4: [],
          affectedSpecs: [],
          affectedAdrs: [],
          activeTaskOverlaps: [],
        },
      },
    );

    const collisions = detectStreamCollisions([
      task,
      activeMail,
      otherMail,
      resolvedMail,
    ]);
    expect(collisions.map((c) => c.id)).toEqual([
      "MAIL-668::VRN-580",
      "MAIL-669::VRN-580",
    ]);
    expect(collisions.every((c) => c.kind === "oob_overlap")).toBe(true);
    expect(collisions.some((c) => c.id.includes("MAIL-670"))).toBe(false);
    expect(collisions.some((c) => c.id === "MAIL-668::MAIL-669")).toBe(false);
  });

  it("ranks live VRN-* active_run collisions above MAIL-* oob_overlap in stream map, blockers, and row alarm", () => {
    const sharedFile = "web/src/lib/vernier-insights/collisions.ts";
    const vrnA = makeEntity({
      code: "VRN-581",
      paths: [sharedFile],
      runs: [{ id: 1, part: "R1", branch: "feat/vrn-581", base: "main", root: "/wt/1" }],
      parts: [{ key: "R1", text: "A", state: "missing", paths: [sharedFile], requiredChecks: [] }],
    });
    const vrnB = makeEntity({
      code: "VRN-582",
      paths: [sharedFile],
      runs: [{ id: 2, part: "R1", branch: "feat/vrn-582", base: "main", root: "/wt/2" }],
      parts: [{ key: "R1", text: "B", state: "missing", paths: [sharedFile], requiredChecks: [] }],
    });
    const mailOob = makeOobMail("MAIL-667", [sharedFile]);

    const entities = [mailOob, vrnA, vrnB];
    const collisions = detectStreamCollisions(entities);
    expect(collisions[0]?.kind).toBe("active_run");
    expect(collisions[0]?.id).toBe("VRN-581::VRN-582");
    expect(collisions.slice(1).every((c) => c.kind === "oob_overlap")).toBe(true);

    const map = buildActiveCollisionsMap(entities);
    expect(map.get("VRN-581")?.[0]?.kind).toBe("active_run");
    expect(map.get("VRN-581")?.[0]?.bCode).toBe("VRN-582");

    const blockers = computeEntityBlockers(vrnA, entities);
    expect(blockers[0]?.peerCode).toBe("VRN-582");

    const rowHtml = renderRow(vrnA, "work", {
      entities,
      activeCollisionsByCode: map,
    });
    expect(rowHtml).toContain("≠ VRN-582 · collisions.ts (+1)");
    expect(rowHtml).not.toContain("≠ MAIL-667");
  });

  it("ignores accepted part paths when checking collisions between two VRN-* tasks", () => {
    const taskWithAcceptedR1 = makeEntity({
      code: "VRN-583",
      paths: ["web/src/old-r1.tsx", "web/src/live-r2.tsx"],
      parts: [
        { key: "R1", text: "Done", state: "accepted", paths: ["web/src/old-r1.tsx"], requiredChecks: [] },
        { key: "R2", text: "Live", state: "missing", paths: ["web/src/live-r2.tsx"], requiredChecks: [] },
      ],
      runs: [{ id: 3, part: "R2", branch: "feat/vrn-583-r2", base: "main", root: "/wt/3" }],
    });
    const otherTask = makeEntity({
      code: "VRN-584",
      paths: ["web/src/old-r1.tsx"],
      parts: [{ key: "R1", text: "Live", state: "missing", paths: ["web/src/old-r1.tsx"], requiredChecks: [] }],
      runs: [{ id: 4, part: "R1", branch: "feat/vrn-584-r1", base: "main", root: "/wt/4" }],
    });

    expect(detectStreamCollisions([taskWithAcceptedR1, otherTask])).toEqual([]);
  });
});

describe("VRN-579: StreamEntityRow animate-ping leading dot clipping guard", () => {
  it("renders the leading animate-ping worker dot outside any edge-flush overflow-hidden wrapper", () => {
    const liveWork = makeEntity({
      code: "VRN-579",
      isPending: false,
      state: "in_progress",
      runs: [
        {
          id: 767,
          part: "R1",
          branch: "feat/vrn-579-r1",
          base: "main",
          root: "/wt/vrn-579-r1",
        },
      ],
    });

    const html = renderRow(liveWork, "work");
    const pingMarkerIdx = html.indexOf('aria-label="Активный агент"');
    expect(pingMarkerIdx).toBeGreaterThan(-1);

    // The flex parent immediately preceding the leading icon must NOT carry overflow-hidden.
    const beforeLeadingIcon = html.slice(0, pingMarkerIdx);
    const parentDivStart = beforeLeadingIcon.lastIndexOf("<div ");
    const parentDivTag = beforeLeadingIcon.slice(parentDivStart);
    expect(parentDivTag).toContain("min-w-0");
    expect(parentDivTag).not.toContain("overflow-hidden");

    // The leading dot container itself allows the ping halo to expand cleanly.
    const dotSpanStart = html.lastIndexOf("<span ", pingMarkerIdx);
    const dotSpanEnd = html.indexOf("</span></span>", pingMarkerIdx);
    const dotMarkup = html.slice(dotSpanStart, dotSpanEnd + 14);
    expect(dotMarkup).toContain("animate-ping");
    expect(dotMarkup).toContain("overflow-visible");

    // Sibling text/badge container after the leading icon keeps overflow-hidden for truncation.
    const afterDot = html.slice(dotSpanEnd + 14);
    expect(afterDot).toMatch(/^<div[^>]*overflow-hidden[^>]*>/);
  });
});
