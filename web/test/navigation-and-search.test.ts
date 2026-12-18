import { describe, expect, it } from "bun:test";
import {
  parseHashDeepLink,
  resolveHashDeepLinkEntity,
  serializeSheetToOpenParam,
} from "@/app";
import { MOCK_KNOWLEDGE_DOCS } from "@/data/mock-desk";
import { extractEntityLinks } from "@/lib/nav-graph";
import {
  buildRealityGraph,
  defaultLensForNode,
  selectForwardHorizon,
  sheetToGraphNodeId,
} from "@/lib/reality-graph";
import { buildStreamEntities } from "@/lib/stream-items";

describe("navigation links, knowledge resolution, and entry-agnostic graph", () => {
  it("extracts multiple task, ADR, and OpenSpec references separately without collapsing to the first", () => {
    const links = extractEntityLinks(
      "Сверьте VRN-259 и VRN-280 по ADR-0014, ADR-0015 и openspec/specs/work-review/spec.md + openspec/specs/mail/spec.md",
    );
    expect(links.tasks).toEqual(["VRN-259", "VRN-280"]);
    expect(links.docs.map((d) => d.query)).toEqual(["ADR-0014", "ADR-0015", "work-review", "mail"]);
  });

  it("maps exact C4, ADR, and OpenSpec sheets to distinct graph nodes without cross-source substitution", () => {
    const graph = buildRealityGraph({
      entities: [],
      docs: MOCK_KNOWLEDGE_DOCS,
    });

    const mailSpecId = sheetToGraphNodeId(
      { id: "doc:openspec/specs/mail/spec.md", kind: "doc", docQuery: "openspec/specs/mail/spec.md" },
      graph,
    );
    const missingSpecId = sheetToGraphNodeId(
      { id: "doc:openspec/specs/nonexistent/spec.md", kind: "doc", docQuery: "openspec/specs/nonexistent/spec.md" },
      graph,
    );
    const c4Id = sheetToGraphNodeId({ id: "c4:api", kind: "c4", nodeId: "api" }, graph);

    expect(mailSpecId).toBe("spec:mail");
    expect(missingSpecId).toBeNull();
    expect(c4Id).toBe("c4:api");

    expect(defaultLensForNode(graph.nodesById.get("c4:api") ?? null)).toBe("architecture");
    expect(defaultLensForNode(null)).toBe("work");

    const horizon = selectForwardHorizon(graph, {
      anchorNodeId: "c4:api",
      openTrailNodeIds: ["c4:api"],
      lens: "architecture",
    });
    expect(horizon.anchorNode?.id).toBe("c4:api");
    expect(horizon.items.length).toBeGreaterThan(0);
  });

  it("parses and resolves hash deep links (#task-280, #VRN-280, #day, #msg-42, #review-7)", () => {
    expect(parseHashDeepLink("#task-280")).toEqual({
      kind: "task",
      code: "VRN-280",
      number: 280,
    });
    expect(parseHashDeepLink("#VRN-280")).toEqual({
      kind: "task",
      code: "VRN-280",
      number: 280,
    });
    expect(parseHashDeepLink("#day")).toEqual({ kind: "day" });
    expect(parseHashDeepLink("#msg-42")).toEqual({ kind: "msg", id: 42 });
    expect(parseHashDeepLink("#review-7")).toEqual({ kind: "review", id: 7 });
    expect(parseHashDeepLink("")).toBeNull();
    expect(parseHashDeepLink("#unknown")).toBeNull();

    const entities = buildStreamEntities(
      [
        {
          id: "t-280",
          code: "VRN-280",
          number: 280,
          title: "Deep Link Target",
          kind: "work",
          parent: null,
          state: "in_progress",
          risk: "low",
          branch: "feat/vrn-280",
          parts: [],
          runs: [],
          inputChecks: [],
          letters: [
            {
              id: 42,
              parent: null,
              sender: "agent",
              title: "Question",
              body: "Body",
              createdAt: new Date().toISOString(),
              timeLabel: "1м",
              status: "open",
            },
          ],
          history: [
            {
              id: 7,
              key: "R1",
              decision: "",
              at: "2м",
              reason: "review",
            },
          ],
        },
      ],
      [],
      [],
    );

    expect(
      resolveHashDeepLinkEntity(parseHashDeepLink("#task-280")!, entities)?.code,
    ).toBe("VRN-280");
    expect(
      resolveHashDeepLinkEntity(parseHashDeepLink("#msg-42")!, entities)?.code,
    ).toBe("VRN-280");
    expect(
      resolveHashDeepLinkEntity(parseHashDeepLink("#review-7")!, entities)?.code,
    ).toBe("VRN-280");
    expect(
      resolveHashDeepLinkEntity(parseHashDeepLink("#day")!, entities),
    ).toBeNull();
  });

  it("serializes desk sheets cleanly to ?open= query values", () => {
    expect(
      serializeSheetToOpenParam({ id: "entity:VRN-280", kind: "entity", code: "VRN-280" }),
    ).toBe("entity:VRN-280");
    expect(
      serializeSheetToOpenParam({ id: "diff:VRN-280", kind: "diff", code: "VRN-280" }),
    ).toBe("diff:VRN-280");
    expect(
      serializeSheetToOpenParam({ id: "spec:VRN-280", kind: "spec", code: "VRN-280" }),
    ).toBe("plan:VRN-280");
    expect(
      serializeSheetToOpenParam({ id: "c4:api", kind: "c4", nodeId: "api" }),
    ).toBe("c4:api");
    expect(
      serializeSheetToOpenParam({ id: "doc:adr-0015", kind: "doc", docQuery: "ADR-0015" }),
    ).toBe("doc:ADR-0015");
    expect(
      serializeSheetToOpenParam({ id: "stream:root", kind: "stream" }),
    ).toBeNull();
  });
});
