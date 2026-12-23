import { describe, expect, it } from "bun:test";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { mapKnowledgeToDocs } from "@/api/desk/knowledge";
import type { KnowledgeResponse, UniversalSearchHit } from "@/api/generated/model";
import { mapSnapshotToLiveItems, type DeskInboxItem } from "@/api/use-desk-data";
import {
  parseDeepLinkOpenParam,
  parseHashDeepLink,
  parseInitialOverlayDeepLink,
  resolveHashDeepLinkEntity,
} from "@/app/deep-links";
import { resolveInitialDeepLink } from "@/app/use-desk-trail";
import { INITIAL_INBOX_ITEMS } from "@/data/mock-desk";
import {
  findKnowledgeDoc,
  isIndexedKnowledgeDocPath,
  type DeskSheet,
} from "@/features/desk/sliding/desk-sheets";
import type { UniversalSearchActionInput } from "@/features/search/types";
import {
  inferClientCategory,
  mergeUniversalResults,
} from "@/features/search/universal-search-merge";
import { TaskTimeline } from "@/features/task-timeline/task-timeline";
import { buildStreamEntities, type StreamEntity } from "@/lib/stream-items";
import { buildCausalWavesGraph } from "@/lib/vernier-insights/causal-waves";
import {
  computeEntityBlockers,
  resolveEntityGate,
} from "@/lib/vernier-insights/collisions";
import { withWindow } from "./with-window";

const STREAM_SHEET: DeskSheet = { id: "stream:root", kind: "stream" };
const noop = () => {};

function makeKnowledgeResponse(overrides: Partial<KnowledgeResponse>): KnowledgeResponse {
  return { branch: "main", sha: "abc1234", specs: [], adrs: [], ...overrides } as KnowledgeResponse;
}

function makeMailInbox(id: string, task: string, title: string): DeskInboxItem {
  return {
    id, task, title, kind: "question", level: "L1", risk: "low", riskReason: "",
    author: "Colleague", time: "10:00", unread: true, status: "pending",
    summary: "letter", body: ["letter body"], messages: [], paths: [], unblocks: [], timeline: [],
  };
}

function makeTaskEntity(
  overrides: Partial<StreamEntity> & { code: string; number: number },
): StreamEntity {
  return {
    id: overrides.code, title: `Task ${overrides.code}`, kind: "work", level: "L2",
    risk: "low", riskReason: "test", origin: "internal", isPending: false, state: "in_progress",
    unread: false, time: "12:00", author: "Agent", summary: "summary",
    branch: `feat/${overrides.code.toLowerCase()}`, parentTaskId: null,
    paths: [], unblocks: [], openspecFiles: [], parts: [], runs: [],
    inputChecks: [], history: [], letters: [], timeline: [], markdownBody: "",
    hasConversation: true, hasDiff: false,
    ...overrides,
  };
}

describe("R3 C1: hash deep-link #task-N ignores non-task MAIL-N entities", () => {
  it("does not resolve #task-17 to MAIL-17 when task 17 is absent and keeps VRN-17 fallback", () => {
    const mailOnly = buildStreamEntities([], [makeMailInbox("m17", "MAIL-17", "Unlinked mail 17")], []);

    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#task-17")!, mailOnly)).toBeNull();
    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#task-18")!, mailOnly)).toBeNull();
    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#msg-17")!, mailOnly)?.code).toBe("MAIL-17");

    const initial = withWindow({ location: { search: "", hash: "#task-17" } }, () =>
      resolveInitialDeepLink([], mailOnly, null, {}, STREAM_SHEET),
    );
    expect(initial.handledSheets?.root).toBe("VRN-17");
    expect(initial.handledSheets?.focusedId).toBe("entity:VRN-17");
  });

  it("resolves #task-17 to the real task when present alongside MAIL-17", () => {
    const withTask = buildStreamEntities(
      [{
        id: "t-17", code: "VRN-17", number: 17, title: "Real task 17", kind: "work",
        parent: null, state: "in_progress", risk: "low", branch: "feat/vrn-17",
        parts: [], runs: [], inputChecks: [], letters: [], history: [],
      }],
      [makeMailInbox("m17", "MAIL-17", "Mail 17")],
      [],
    );

    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#task-17")!, withTask)?.code).toBe("VRN-17");
    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#msg-17")!, withTask)?.code).toBe("MAIL-17");
    expect(resolveHashDeepLinkEntity(parseHashDeepLink("#task-18")!, withTask)).toBeNull();
  });
});

describe("R3 C5: initial #day overlay resolves to today even in an empty project", () => {
  it("returns today for #day and preserves #chat and #coordinator", () => {
    const read = (hash: string) =>
      withWindow({ location: { search: "", hash } }, () => parseInitialOverlayDeepLink());

    expect(read("#day")).toEqual({ kind: "today" });
    expect(read("#chat")).toEqual({ kind: "chat" });
    expect(read("#coordinator")).toEqual({ kind: "coordinator", tab: undefined });
    expect(read("#coordinator/runners")).toEqual({ kind: "coordinator", tab: "runners" });
  });
});

describe("R3 C2 & C7: findKnowledgeDoc preserves exact indexed paths and prefers code over title", () => {
  it("C2: keeps docs/notes/ADR-0100-followup.md unhijacked while resolving direct ADR paths and codes", () => {
    const withAdr = mapKnowledgeToDocs(makeKnowledgeResponse({
      adrs: [{
        id: "ADR-0100", path: "docs/adr/ADR-0100-choice.md", title: "Choice",
        body: "First", status: "accepted", affects_c4: [], capabilities: [],
      }],
    }));
    const withoutAdr = mapKnowledgeToDocs(makeKnowledgeResponse({ adrs: [] }));

    expect(isIndexedKnowledgeDocPath("docs/notes/ADR-0100-followup.md")).toBe(true);
    expect(findKnowledgeDoc(withAdr, "docs/notes/ADR-0100-followup.md")).toBeUndefined();
    expect(findKnowledgeDoc(withoutAdr, "docs/notes/ADR-0100-followup.md")).toBeUndefined();
    expect(findKnowledgeDoc(withAdr, "docs/notes/ADR-0101-followup.md")).toBeUndefined();
    expect(findKnowledgeDoc(withAdr, "docs/adr/ADR-0100-choice.md")?.code).toBe("ADR-0100");
    expect(findKnowledgeDoc(withAdr, "ADR-0100")?.code).toBe("ADR-0100");

    const parsed = withWindow(
      { location: { search: "?open=doc:docs/notes/ADR-0100-followup.md", hash: "" } },
      () => parseDeepLinkOpenParam(withAdr),
    );
    expect(parsed).toEqual({
      id: "doc:docs/notes/adr-0100-followup.md",
      kind: "doc",
      docQuery: "docs/notes/ADR-0100-followup.md",
    });
  });

  it("C7: resolves exact ADR-0100 code to the ADR even when openspec/specs/adr-0100/spec.md precedes it", () => {
    const docs = mapKnowledgeToDocs(makeKnowledgeResponse({
      specs: [{
        name: "adr-0100", path: "openspec/specs/adr-0100/spec.md", body: "# Spec", requirements: [],
      }],
      adrs: [{
        id: "ADR-0100", path: "docs/adr/ADR-0100-decision.md", title: "Decision",
        body: "# ADR-0100", status: "accepted", affects_c4: [], capabilities: [],
      }],
    }));

    expect(docs[0]?.category).toBe("spec");
    expect(findKnowledgeDoc(docs, "ADR-0100")?.code).toBe("ADR-0100");
    expect(findKnowledgeDoc([...docs].reverse(), "ADR-0100")?.code).toBe("ADR-0100");
    expect(findKnowledgeDoc(docs, "Decision")?.code).toBe("ADR-0100");
    expect(findKnowledgeDoc(docs, "openspec/specs/adr-0100/spec.md")?.code).toBe(
      "openspec/specs/adr-0100/spec.md",
    );
  });
});

describe("R3 C3 & C6: universal-search-merge preserves case-sensitive Git paths and separates spec vs ADR keys", () => {
  it("C3: keeps src/A.ts and src/a.ts separate in both orders while deduplicating identical paths", () => {
    const makeHit = (path: string, line: number): UniversalSearchHit => ({
      id: `code:${path}`, kind: "code", target_kind: "code", target_id: path,
      path, title: path, line, score: 10,
    });

    for (const paths of [["src/A.ts", "src/a.ts"], ["src/a.ts", "src/A.ts"]]) {
      const opened: Array<{ path: string; line?: number }> = [];
      const results = mergeUniversalResults({
        clientActions: [],
        serverHits: paths.map((path, i) => makeHit(path, i + 1)),
        cleanQuery: ".ts",
        filter: "code",
        code: { suggestions: [], openFile: (t) => opened.push({ path: t.path, line: t.line }) },
        onOpenHit: noop,
        serverGroupLabel: "results",
      });

      expect(results).toHaveLength(2);
      for (const item of results) item.onSelect();
      expect(results.map((r) => [r.canonicalKey, r.path, r.line, r.fileTarget?.path, r.fileTarget?.line]))
        .toEqual(results.map((r) => [`code:${r.path}`, r.path, r.line, r.path, r.line]));
      expect(opened).toEqual(results.map((r) => ({ path: r.path!, line: r.line })));
    }

    const dupOpened: Array<{ path: string; line?: number }> = [];
    const deduped = mergeUniversalResults({
      clientActions: [],
      serverHits: [makeHit("src/A.ts", 1), makeHit("src/A.ts", 2)],
      cleanQuery: ".ts",
      filter: "code",
      code: { suggestions: [], openFile: (t) => dupOpened.push({ path: t.path, line: t.line }) },
      onOpenHit: noop,
      serverGroupLabel: "results",
    });
    expect(deduped).toHaveLength(1);
    deduped[0].onSelect();
    expect(deduped[0].fileTarget).toEqual({ kind: "repository", path: "src/A.ts", line: 1 });
    expect(deduped[0].line).toBe(1);
    expect(dupOpened).toEqual([{ path: "src/A.ts", line: 1 }]);

    const localResults = mergeUniversalResults({
      clientActions: [],
      serverHits: [],
      cleanQuery: "a",
      filter: "code",
      code: {
        suggestions: [{ path: "src/A.ts", group: "opened" }, { path: "src/a.ts", group: "opened" }],
        openFile: noop,
      },
      onOpenHit: noop,
      serverGroupLabel: "results",
    });
    expect(localResults.map((r) => r.canonicalKey)).toEqual(["code:src/A.ts", "code:src/a.ts"]);
  });

  it("C6: gives spec adr-0100-import and ADR-0100 distinct keys across client, server, and merged inputs", () => {
    const specAction = (selected: string[]): UniversalSearchActionInput => ({
      id: "doc-adr-0100-import", label: "OpenSpec · adr-0100-import", code: "adr-0100-import",
      kind: "spec", category: "docs", path: "openspec/specs/adr-0100-import/spec.md",
      group: "Docs", onSelect: () => selected.push("spec:adr-0100-import"),
    });
    const adrAction = (selected: string[]): UniversalSearchActionInput => ({
      id: "doc-adr-0100", label: "ADR-0100 · Choice", code: "ADR-0100",
      kind: "adr", category: "docs", path: "docs/adr/ADR-0100-choice.md",
      group: "Docs", onSelect: () => selected.push("adr:adr-0100"),
    });
    const specHit: UniversalSearchHit = {
      id: "spec:adr-0100-import", kind: "spec", target_kind: "doc", code: "adr-0100-import",
      title: "adr-0100-import", path: "openspec/specs/adr-0100-import/spec.md",
      target_id: "openspec/specs/adr-0100-import/spec.md", score: 20,
    };
    const adrHit: UniversalSearchHit = {
      id: "adr:ADR-0100", kind: "adr", target_kind: "doc", code: "ADR-0100",
      title: "Choice", path: "docs/adr/ADR-0100-choice.md",
      target_id: "docs/adr/ADR-0100-choice.md", score: 20,
    };

    expect(inferClientCategory({
      id: "doc-spec-adr-0100-import", label: "OpenSpec · adr-0100-import", hint: "OpenSpec",
      path: "openspec/specs/adr-0100-import/spec.md", group: "Docs", onSelect: noop,
    })).toEqual({ category: "docs", kind: "spec" });

    const expectedKeys = ["adr:adr-0100", "spec:adr-0100-import"];
    for (const specFirst of [true, false]) {
      const selected: string[] = [];
      const actions = specFirst
        ? [specAction(selected), adrAction(selected)]
        : [adrAction(selected), specAction(selected)];
      const hits = specFirst ? [specHit, adrHit] : [adrHit, specHit];
      const base = { cleanQuery: "0100", filter: "docs" as const, onOpenHit: noop, serverGroupLabel: "results" };

      expect(mergeUniversalResults({ ...base, clientActions: actions, serverHits: [] })
        .map((i) => i.canonicalKey).sort()).toEqual(expectedKeys);
      expect(mergeUniversalResults({ ...base, clientActions: [], serverHits: hits })
        .map((i) => i.canonicalKey).sort()).toEqual(expectedKeys);

      const merged = mergeUniversalResults({ ...base, clientActions: actions, serverHits: hits });
      expect(merged.map((i) => i.canonicalKey).sort()).toEqual(expectedKeys);
      for (const item of merged) item.onSelect();
      expect(selected.sort()).toEqual(expectedKeys);
    }
  });
});

describe("R1 W2: L2 plan_review classifies as plan and shows pre-flight blockers even with R1 and reviewItem", () => {
  function buildPlanReviewScenario(planPath: string, activePath: string) {
    const snapshot = mapSnapshotToLiveItems({
      data: {
        letters: [],
        tasks: [
          {
            id: "t-71", number: 71, title: "Plan awaiting L2 review", kind: "work",
            state: "plan_review", request: 17,
            parts: [{ key: "R1", text: "Implement ticket parser", state: "open", paths: [planPath], required_checks: ["go test ./..."] }],
            history: [{ id: 17, decision: "", at: "2026-12-20T10:00:00Z", body: "Plan body" }],
          },
          {
            id: "t-72", number: 72, title: "Active worktree touching ticket", kind: "work",
            state: "results_due",
            parts: [{ key: "R1", text: "Edit ticket parser", state: "open", paths: [activePath], required_checks: [] }],
            runs: [{ id: 99, part: "R1", branch: "feat/vrn-72-r1", base: "main", root: "/tmp/wt-72" }],
            history: [],
          },
        ],
      },
      merges: [], project: "test", repos: {}, scope: "project", unblocks: {},
    });
    const entities = buildStreamEntities(snapshot.tasks, snapshot.items, snapshot.reviews);
    return { planEntity: entities.find((e) => e.code === "VRN-71")!, entities };
  }

  it("classifies plan_review with R1 and reviewItem as plan and renders PreflightBlockersCard on overlap", () => {
    const { planEntity, entities } = buildPlanReviewScenario("pkg/ticket.ts", "pkg/ticket.ts");

    expect(planEntity.part).toBe("R1");
    expect(planEntity.reviewItem).toBeDefined();
    expect(planEntity.liveRef?.partKey).toBeUndefined();
    expect(resolveEntityGate(planEntity)).toBe("plan");

    const blockers = computeEntityBlockers(planEntity, entities);
    expect(blockers.map((b) => b.peerCode)).toEqual(["VRN-72"]);

    const html = renderToStaticMarkup(
      React.createElement(TaskTimeline, { entity: planEntity, allEntities: entities }),
    );
    expect(html).toContain('data-entity-gate="plan"');
    expect(html).toContain('data-preflight-blockers="1"');
    expect(html).toContain("VRN-72");
  });

  it("finds zero blockers when paths differ and preserves genuine part_review classification", () => {
    const { planEntity, entities } = buildPlanReviewScenario("pkg/other.ts", "pkg/ticket.ts");
    expect(resolveEntityGate(planEntity)).toBe("plan");
    expect(computeEntityBlockers(planEntity, entities)).toHaveLength(0);
    expect(renderToStaticMarkup(
      React.createElement(TaskTimeline, { entity: planEntity, allEntities: entities }),
    )).not.toContain("data-preflight-blockers");

    const partReviewSnapshot = mapSnapshotToLiveItems({
      data: {
        letters: [],
        tasks: [{
          id: "t-73", number: 73, title: "Part R1 submitted for review", kind: "work",
          state: "results_due",
          parts: [{ key: "R1", text: "Implement ticket parser", state: "review", request: 18, paths: ["pkg/ticket.ts"], required_checks: [] }],
          history: [{ id: 18, key: "R1", decision: "", at: "2026-12-20T10:15:00Z", body: "Submitted R1" }],
        }],
      },
      merges: [], project: "test", repos: {}, scope: "project", unblocks: {},
    });
    const [partReviewEntity] = buildStreamEntities(
      partReviewSnapshot.tasks, partReviewSnapshot.items, partReviewSnapshot.reviews,
    );
    expect(partReviewEntity.liveRef?.partKey).toBe("R1");
    expect(resolveEntityGate(partReviewEntity)).toBe("part_review");
  });
});

describe("R1 W1: causal-waves extracts task keys from suffixed unblock labels", () => {
  it("produces the same EXT-321 -> VRN-281 edge for 'VRN-281 · Desk UI' and bare 'VRN-281'", () => {
    const defaultGraph = buildCausalWavesGraph(buildStreamEntities([], INITIAL_INBOX_ITEMS, []), []);
    const bareItems = INITIAL_INBOX_ITEMS.map((item) =>
      item.task === "EXT-321" ? { ...item, unblocks: ["VRN-281"] } : item,
    );
    const bareGraph = buildCausalWavesGraph(buildStreamEntities([], bareItems, []), []);

    const pickEdge = (g: ReturnType<typeof buildCausalWavesGraph>) =>
      g.edges.filter((e) => e.fromCode === "EXT-321" && e.toCode === "VRN-281" && e.kind === "unblocks");
    expect(pickEdge(defaultGraph)).toHaveLength(1);
    expect(pickEdge(defaultGraph)).toEqual(pickEdge(bareGraph));
  });

  it("supports custom project prefixes and ignores unknown targets and self-references", () => {
    const driver = makeTaskEntity({
      code: "PROJ-71", number: 71,
      unblocks: ["PROJ-72 · Target feature", "PROJ-72", "PROJ-999 · Unknown task", "PROJ-71 · Self reference"],
    });
    const target = makeTaskEntity({ code: "PROJ-72", number: 72 });

    for (const prefix of [undefined, "PROJ"]) {
      const graph = buildCausalWavesGraph([driver, target], [], prefix);
      expect(graph.edges.filter((e) => e.kind === "unblocks")).toEqual([{
        id: "unb:PROJ-71->PROJ-72", fromCode: "PROJ-71", toCode: "PROJ-72",
        kind: "unblocks", label: "разблокирует", sharedPaths: [],
      }]);
      expect(graph.nodes.find((n) => n.code === "PROJ-71")?.lane).toBe("drivers");
      expect(graph.nodes.find((n) => n.code === "PROJ-72")?.lane).toBe("blocked");
    }
  });
});
