import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { MockDiffFile } from "@/data/mock-desk-types";
import { SUPPORTED_LOCALES } from "@/lib/i18n";
import { DiffDriftBanner } from "./diff-drift-banner";
import {
  analyzeIntentDrift,
  classifyDiffLayer,
  DIFF_FLOW_LABELS,
  DIFF_LAYER_ORDER,
  detectSubsystemGroup,
  getDiffFlowLabels,
  groupOrderedDiffFiles,
  isGeneratedNoise,
  matchesPlannedPath,
  orderDiffFiles,
} from "./diff-flow-order";
import { DiffFlowOutline, DiffSheetHeader } from "./diff-sheet";
import { computeEffectivePlanCheck } from "@/features/stream/stream-diff-data";
import { collectEntityDiffTargets, computeStaleFileSet } from "@/features/stream/stream-diff-pane";
import type { StreamEntity } from "@/lib/stream-items";
import {
  DIFF_FLOW_LABELS as DIRECT_DIFF_FLOW_LABELS,
  getDiffFlowLabels as getDirectDiffFlowLabels,
} from "./diff-flow-labels";

function makeMockFile(filePath: string, additions = 10, deletions = 2): MockDiffFile {
  return {
    filePath,
    additions,
    deletions,
    tag: "modified",
    lines: [{ type: "hunk", text: "@@ -1,1 +1,1 @@" }],
  };
}

describe("diff-flow-order classification and ordering", () => {
  it("classifies files across contracts, domain, adapters, tests, and other layers", () => {
    expect(classifyDiffLayer("openspec/changes/vrn-805/spec.md")).toBe("contracts");
    expect(classifyDiffLayer("docs/adr/ADR-0014.md")).toBe("contracts");
    expect(classifyDiffLayer("openapi.json")).toBe("contracts");
    expect(classifyDiffLayer("internal/db/migrations/0012.sql")).toBe("contracts");
    expect(classifyDiffLayer("web/src/api/generated/model/taskItem.ts")).toBe("contracts");
    expect(classifyDiffLayer("contracts/events.json")).toBe("contracts");
    expect(classifyDiffLayer("web/src/types/desk.ts")).toBe("contracts");

    expect(classifyDiffLayer("internal/desk/orchestration/engine.go")).toBe("domain");
    expect(classifyDiffLayer("internal/desk/transaction/tx.go")).toBe("domain");
    expect(classifyDiffLayer("internal/desk/runtime/loop.go")).toBe("domain");
    expect(classifyDiffLayer("internal/eval/runner.go")).toBe("domain");
    expect(classifyDiffLayer("internal/spec/validate.go")).toBe("domain");
    expect(classifyDiffLayer("internal/arch/reflexion.go")).toBe("domain");
    expect(classifyDiffLayer("internal/gitcheck/scope.go")).toBe("domain");
    expect(classifyDiffLayer("web/src/lib/stream-items.ts")).toBe("domain");

    expect(classifyDiffLayer("cmd/vrn/main.go")).toBe("adapters");
    expect(classifyDiffLayer("internal/agentcli/submit.go")).toBe("adapters");
    expect(classifyDiffLayer("internal/desk/api_tasks.go")).toBe("adapters");
    expect(classifyDiffLayer("internal/desk/api/routes.go")).toBe("adapters");
    expect(classifyDiffLayer("web/src/features/desk/sheets/diff-sheet.tsx")).toBe("adapters");
    expect(classifyDiffLayer("web/src/components/ui/badge.tsx")).toBe("adapters");
    expect(classifyDiffLayer("macos/Vernier/App.swift")).toBe("adapters");
    expect(classifyDiffLayer("skills/vernier/SKILL.md")).toBe("adapters");

    expect(classifyDiffLayer("internal/desk/orchestration/engine_test.go")).toBe("tests");
    expect(classifyDiffLayer("web/src/features/desk/sheets/diff-flow-order.test.tsx")).toBe("tests");
    expect(classifyDiffLayer("web/src/lib/helper.test.ts")).toBe("tests");
    expect(classifyDiffLayer("e2e/review.spec.ts")).toBe("tests");
    expect(classifyDiffLayer("macos/VernierTests/DeskTests.swift")).toBe("tests");

    expect(classifyDiffLayer("README.md")).toBe("other");
    expect(classifyDiffLayer("web/bun.lock")).toBe("other");
    expect(classifyDiffLayer("go.sum")).toBe("other");
    expect(classifyDiffLayer("internal/db/queries.sql.go")).toBe("other");
  });

  it("detects C4 subsystem groups and mechanical noise markers", () => {
    expect(detectSubsystemGroup("openspec/specs/desk/spec.md")).toBe("openspec");
    expect(detectSubsystemGroup("internal/desk/orchestration/engine.go")).toBe("desk/orchestration");
    expect(detectSubsystemGroup("internal/desk/runtime/loop.go")).toBe("desk/runtime");
    expect(detectSubsystemGroup("internal/agentcli/submit.go")).toBe("agentcli");
    expect(detectSubsystemGroup("internal/eval/runner.go")).toBe("eval");
    expect(detectSubsystemGroup("web/src/features/desk/sheets/diff-sheet.tsx")).toBe("web/desk");
    expect(detectSubsystemGroup("macos/Vernier/App.swift")).toBe("macos");
    expect(detectSubsystemGroup("docs/guide.md")).toBe("docs");

    expect(isGeneratedNoise("internal/db/queries.sql.go")).toBe(true);
    expect(isGeneratedNoise("web/src/api/generated/desk.ts")).toBe(true);
    expect(isGeneratedNoise("web/bun.lock")).toBe(true);
    expect(isGeneratedNoise("go.sum")).toBe(true);
    expect(isGeneratedNoise("package-lock.json")).toBe(true);
    expect(isGeneratedNoise("web/public/bundle.min.js")).toBe(true);
    expect(isGeneratedNoise("web/src/features/desk/sheets/diff-sheet.tsx")).toBe(false);
  });

  it("orders files by contracts -> domain -> adapters -> tests -> other in flow mode and alphabetically in alpha mode", () => {
    const input = [
      makeMockFile("web/bun.lock"),
      makeMockFile("web/src/features/desk/sheets/diff-sheet.tsx"),
      makeMockFile("internal/desk/orchestration/engine_test.go"),
      makeMockFile("internal/desk/runtime/loop.go"),
      makeMockFile("openspec/specs/desk/spec.md"),
      makeMockFile("internal/desk/orchestration/engine.go"),
      makeMockFile("docs/adr/ADR-0001.md"),
      makeMockFile("cmd/vrn/main.go"),
    ];

    const flow = orderDiffFiles(input, "flow");
    expect(flow.map((item) => item.layer)).toEqual([
      "contracts",
      "contracts",
      "domain",
      "domain",
      "adapters",
      "adapters",
      "tests",
      "other",
    ]);
    expect(flow.map((item) => item.path)).toEqual([
      "docs/adr/ADR-0001.md",
      "openspec/specs/desk/spec.md",
      "internal/desk/orchestration/engine.go",
      "internal/desk/runtime/loop.go",
      "cmd/vrn/main.go",
      "web/src/features/desk/sheets/diff-sheet.tsx",
      "internal/desk/orchestration/engine_test.go",
      "web/bun.lock",
    ]);

    const alpha = orderDiffFiles(input, "alpha");
    expect(alpha.map((item) => item.path)).toEqual([
      "cmd/vrn/main.go",
      "docs/adr/ADR-0001.md",
      "internal/desk/orchestration/engine.go",
      "internal/desk/orchestration/engine_test.go",
      "internal/desk/runtime/loop.go",
      "openspec/specs/desk/spec.md",
      "web/bun.lock",
      "web/src/features/desk/sheets/diff-sheet.tsx",
    ]);

    const sections = groupOrderedDiffFiles(flow);
    expect(sections.map((s) => s.layer)).toEqual([...DIFF_LAYER_ORDER]);
  });

  it("classifies and groups external polyglot repositories (Java/Spring, Python, Rust, TypeScript monorepo)", () => {
    // Java / Spring Boot
    expect(classifyDiffLayer("src/main/resources/api/v1/orders.yaml")).toBe("contracts");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/dto/OrderDto.java")).toBe("contracts");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/model/Order.java")).toBe("contracts");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/service/OrderService.java")).toBe("domain");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/controller/OrderController.java")).toBe("adapters");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/repository/OrderRepository.java")).toBe("adapters");
    expect(classifyDiffLayer("src/test/java/com/acme/orders/OrderServiceTest.java")).toBe("tests");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/OrderServiceTest.kt")).toBe("tests");
    expect(classifyDiffLayer("src/main/java/com/acme/orders/Contest.java")).toBe("other");
    expect(detectSubsystemGroup("src/main/java/com/acme/orders/service/OrderService.java")).toBe("src/main");

    // Python
    expect(classifyDiffLayer("schemas/billing.avsc")).toBe("contracts");
    expect(classifyDiffLayer("app/services/billing.py")).toBe("domain");
    expect(classifyDiffLayer("app/usecases/charge.py")).toBe("domain");
    expect(classifyDiffLayer("app/routes/billing.py")).toBe("adapters");
    expect(classifyDiffLayer("services/payments/handlers/webhook.py")).toBe("adapters");
    expect(classifyDiffLayer("tests/test_billing.py")).toBe("tests");
    expect(classifyDiffLayer("app/services/billing_test.py")).toBe("tests");
    expect(detectSubsystemGroup("services/payments/handlers/webhook.py")).toBe("services/payments");
    expect(detectSubsystemGroup("src/billing/services/invoice.py")).toBe("src/billing");

    // Rust workspace
    expect(classifyDiffLayer("proto/engine/v1/engine.proto")).toBe("contracts");
    expect(classifyDiffLayer("crates/engine/src/core/planner.rs")).toBe("domain");
    expect(classifyDiffLayer("crates/cli/src/main.rs")).toBe("adapters");
    expect(classifyDiffLayer("crates/engine/src/planner_test.rs")).toBe("tests");
    expect(classifyDiffLayer("crates/engine/tests/integration.rs")).toBe("tests");
    expect(detectSubsystemGroup("crates/engine/src/core/planner.rs")).toBe("crates/engine");
    expect(detectSubsystemGroup("src/main.rs")).toBe("src");

    // TypeScript monorepo
    expect(classifyDiffLayer("packages/db/prisma/schema.prisma")).toBe("contracts");
    expect(classifyDiffLayer("packages/api/schema.graphql")).toBe("contracts");
    expect(classifyDiffLayer("packages/api/queries/user.gql")).toBe("contracts");
    expect(classifyDiffLayer("packages/billing/src/domain/invoice.ts")).toBe("domain");
    expect(classifyDiffLayer("packages/shared/src/lib/money.ts")).toBe("domain");
    expect(classifyDiffLayer("packages/ui/src/components/Button.tsx")).toBe("adapters");
    expect(classifyDiffLayer("apps/web/src/pages/Home.tsx")).toBe("adapters");
    expect(classifyDiffLayer("packages/billing/__tests__/invoice.ts")).toBe("tests");
    expect(detectSubsystemGroup("packages/billing/src/domain/invoice.ts")).toBe("packages/billing");
    expect(detectSubsystemGroup("apps/web/src/pages/Home.tsx")).toBe("apps/web");
    expect(detectSubsystemGroup("proto/engine/v1/engine.proto")).toBe("proto");
  });
});

describe("analyzeIntentDrift", () => {
  it("supports exact paths, directory prefixes, globs, high-risk zones, and missing planned files", () => {
    const report = analyzeIntentDrift(
      [
        "web/src/features/desk/sheets/diff-sheet.tsx",
        "web/src/features/desk/sheets/diff-flow-order.ts",
        "internal/desk/runtime/loop.go",
        "internal/security/taint.go",
        ".github/workflows/ci.yml",
        "internal/desk/author.go",
        "web/bun.lock",
      ],
      [
        "web/src/features/desk/sheets/diff-sheet.tsx",
        "web/src/features/desk/sheets/*.ts",
        "internal/desk/runtime/",
        "web/src/features/desk/sheets/missing-file.tsx",
      ],
    );

    expect(report.hasPlan).toBe(true);
    expect(report.inPlan).toEqual([
      "web/src/features/desk/sheets/diff-sheet.tsx",
      "web/src/features/desk/sheets/diff-flow-order.ts",
      "internal/desk/runtime/loop.go",
    ]);
    expect(report.outOfPlan).toEqual([
      "internal/security/taint.go",
      ".github/workflows/ci.yml",
      "internal/desk/author.go",
      "web/bun.lock",
    ]);
    expect(report.highRiskOutOfPlan).toEqual([
      "internal/security/taint.go",
      ".github/workflows/ci.yml",
    ]);
    expect(report.missingFromDiff).toEqual([
      "web/src/features/desk/sheets/missing-file.tsx",
    ]);
    expect(report.generatedNoiseCount).toBe(1);
  });

  it("handles empty plannedPaths without false drift alarms", () => {
    const report = analyzeIntentDrift(
      ["web/src/features/desk/sheets/diff-sheet.tsx", "go.sum", "internal/db/queries.sql.go"],
      [],
    );
    expect(report.hasPlan).toBe(false);
    expect(report.inPlan).toEqual([]);
    expect(report.outOfPlan).toEqual([]);
    expect(report.highRiskOutOfPlan).toEqual([]);
    expect(report.missingFromDiff).toEqual([]);
    expect(report.generatedNoiseCount).toBe(2);
  });

  it("flags all documented sensitive zones in highRiskOutOfPlan", () => {
    const sensitive = [
      "openspec/specs/a/spec.md",
      "docs/adr/ADR-0009.md",
      "sql/schema.sql",
      "migrations/0003.sql",
      "internal/security/policy.go",
      "internal/auth/session.go",
      "internal/testguard/guard.go",
      "internal/eval/runner.go",
      "internal/desk/transaction/tx.go",
      ".github/workflows/release.yml",
    ];
    const report = analyzeIntentDrift(sensitive, ["web/src/features/desk/sheets/diff-sheet.tsx"]);
    expect(report.highRiskOutOfPlan).toEqual(sensitive);
  });
});

describe("9-locale dictionary completeness", () => {
  it("provides complete non-empty labels for all 9 supported locales", () => {
    expect(Object.keys(DIFF_FLOW_LABELS).sort()).toEqual(
      SUPPORTED_LOCALES.map((l) => l.code).sort(),
    );

    expect(DIRECT_DIFF_FLOW_LABELS).toBe(DIFF_FLOW_LABELS);
    for (const meta of SUPPORTED_LOCALES) {
      const labels = getDiffFlowLabels(meta.code);
      expect(getDirectDiffFlowLabels(meta.code)).toBe(labels);
      expect(labels.orderFlow.trim().length).toBeGreaterThan(0);
      expect(labels.orderAlpha.trim().length).toBeGreaterThan(0);
      expect(labels.driftTitle.trim().length).toBeGreaterThan(0);
      expect(labels.driftAligned.trim().length).toBeGreaterThan(0);
      expect(labels.driftDetected.trim().length).toBeGreaterThan(0);
      expect(labels.driftHighRisk.trim().length).toBeGreaterThan(0);
      expect(labels.driftNoPlan.trim().length).toBeGreaterThan(0);
      expect(labels.hideGenerated.trim().length).toBeGreaterThan(0);
      expect(labels.showGenerated.trim().length).toBeGreaterThan(0);
      expect(labels.showOutOfPlan.trim().length).toBeGreaterThan(0);
      expect(labels.hideOutOfPlan.trim().length).toBeGreaterThan(0);
      expect(labels.staleBadge.trim().length).toBeGreaterThan(0);
      expect(labels.staleCountNote.trim().length).toBeGreaterThan(0);
      expect(labels.staleFileTitle.trim().length).toBeGreaterThan(0);
      expect(labels.decisionDeltaBadge.trim().length).toBeGreaterThan(0);
      for (const layer of DIFF_LAYER_ORDER) {
        expect(labels.layers[layer].trim().length).toBeGreaterThan(0);
      }
    }
  });
});

describe("DiffDriftBanner and DiffFlowOutline rendering", () => {
  it("renders aligned state cleanly when all diff files are within plan", () => {
    const html = renderToStaticMarkup(
      <DiffDriftBanner
        diffPaths={["web/src/features/desk/sheets/diff-sheet.tsx"]}
        plannedPaths={["web/src/features/desk/sheets/diff-sheet.tsx"]}
        locale="en"
      />,
    );
    expect(html).toContain('data-diff-drift-banner="success"');
    expect(html).toContain("Aligned with plan");
    expect(html).toContain("1 in plan");
    expect(html).not.toContain("out of plan");
  });

  it("renders high-risk drift state with expandable out-of-plan paths and missing planned paths", () => {
    const html = renderToStaticMarkup(
      <DiffDriftBanner
        diffPaths={[
          "web/src/features/desk/sheets/diff-sheet.tsx",
          "internal/security/taint.go",
          "web/bun.lock",
        ]}
        plannedPaths={[
          "web/src/features/desk/sheets/diff-sheet.tsx",
          "web/src/features/desk/sheets/diff-flow-order.ts",
        ]}
        defaultExpanded
        onSelectFile={() => {}}
        onToggleHideGenerated={() => {}}
        locale="en"
      />,
    );
    expect(html).toContain('data-diff-drift-banner="danger"');
    expect(html).toContain("High-risk drift");
    expect(html).toContain("1 in plan");
    expect(html).toContain("2 out of plan");
    expect(html).toContain("1 high-risk");
    expect(html).toContain("1 untouched");
    expect(html).toContain('data-drift-file="internal/security/taint.go"');
    expect(html).toContain('data-drift-high-risk="true"');
    expect(html).toContain("web/src/features/desk/sheets/diff-flow-order.ts");
    expect(html).toContain("Hide noise (1)");
  });

  it("renders calm layer overview without false drift alarms when plan is empty", () => {
    const html = renderToStaticMarkup(
      <DiffDriftBanner
        diffPaths={[
          "openspec/specs/desk/spec.md",
          "web/src/features/desk/sheets/diff-sheet.tsx",
          "web/bun.lock",
        ]}
        plannedPaths={[]}
        onToggleHideGenerated={() => {}}
        locale="ru"
      />,
    );
    expect(html).toContain('data-diff-drift-banner="neutral"');
    expect(html).toContain("Сводка по слоям");
    expect(html).toContain("Контракты 1");
    expect(html).toContain("Адаптеры 1");
    expect(html).toContain("Скрыть шум (1)");
    expect(html).not.toContain("Отклонение от плана");
  });

  it("renders DiffFlowOutline with layer headers in flow mode and hides generated noise when enabled", () => {
    const ordered = orderDiffFiles(
      [
        makeMockFile("openspec/specs/desk/spec.md", 12, 0),
        makeMockFile("web/src/features/desk/sheets/diff-sheet.tsx", 30, 5),
        makeMockFile("web/bun.lock", 100, 40),
      ],
      "flow",
    );
    const html = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={ordered}
        orderMode="flow"
        hideGenerated
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(html).toContain('data-diff-flow-outline="flow"');
    expect(html).toContain('data-diff-layer="contracts"');
    expect(html).toContain('data-diff-layer="adapters"');
    expect(html).toContain('data-diff-group="openspec"');
    expect(html).toContain('data-diff-group="web/desk"');
    expect(html).not.toContain('data-flow-file="web/bun.lock"');
    expect(html).toContain("1 generated hidden");
  });
});

describe("matchesPlannedPath strictness and serverOutside precedence", () => {
  it("rejects empty and invalid rules and enforces exact vs trailing-slash directory semantics", () => {
    expect(matchesPlannedPath("internal/desk/a.go", "")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "   ")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "/")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "./")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", ".")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "..")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "internal/../desk/a.go")).toBe(false);
    expect(matchesPlannedPath(".git/config", ".git/config")).toBe(false);

    // Without trailing slash or glob, matching is strictly exact (aligned with gitcheck).
    expect(matchesPlannedPath("internal/desk/a.go", "internal/desk/a.go")).toBe(true);
    expect(matchesPlannedPath("./internal/desk/a.go", "internal/desk/a.go")).toBe(true);
    expect(matchesPlannedPath("internal/desk/a.go", "internal/desk")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go/extra.go", "internal/desk/a.go")).toBe(false);
    expect(matchesPlannedPath("internal/desk/a.go", "internal/desk/")).toBe(true);
    expect(matchesPlannedPath("internal/desk_extra/a.go", "internal/desk/")).toBe(false);

    // Legacy globs: "*" must not collapse to "" or allow nested subdirectories.
    expect(matchesPlannedPath("README.md", "*")).toBe(true);
    expect(matchesPlannedPath("internal/security/taint.go", "*")).toBe(false);
    expect(matchesPlannedPath("web/src/a.ts", "web/src/?.ts")).toBe(true);
    expect(matchesPlannedPath("web/src/ab.ts", "web/src/?.ts")).toBe(false);
    expect(matchesPlannedPath("web/src/deep/file.ts", "web/src/**/*.ts")).toBe(true);
  });

  it("keeps analyzeIntentDrift and computeEffectivePlanCheck aligned on identical rules", () => {
    const files = [
      makeMockFile("README.md"),
      makeMockFile("internal/desk/a.go"),
      makeMockFile("internal/desk/b.go"),
      makeMockFile("internal/security/taint.go"),
    ];
    const rules = ["*", "internal/desk/a.go", "internal/desk", ""];

    const drift = analyzeIntentDrift(
      files.map((f) => f.filePath),
      rules,
    );
    const planCheck = computeEffectivePlanCheck({
      activeTarget: { id: "hist:1:R1", label: "R1", kind: "history", head: "aaaaaaa" },
      activePartPaths: rules,
      entityPaths: [],
      rawDiffFiles: files,
    });

    expect(drift.outOfPlan).toEqual([
      "internal/desk/b.go",
      "internal/security/taint.go",
    ]);
    expect(planCheck?.outside).toEqual(drift.outOfPlan);
  });

  it("gives serverOutside priority over client-side plannedPaths in analyzeIntentDrift and DiffDriftBanner", () => {
    const overriddenOut = analyzeIntentDrift(
      ["internal/desk/a.go", "internal/desk/b.go"],
      ["internal/desk/a.go", "internal/desk/b.go"],
      ["internal/desk/b.go"],
    );
    expect(overriddenOut.hasPlan).toBe(true);
    expect(overriddenOut.inPlan).toEqual(["internal/desk/a.go"]);
    expect(overriddenOut.outOfPlan).toEqual(["internal/desk/b.go"]);

    const overriddenClean = analyzeIntentDrift(
      ["internal/desk/a.go"],
      [],
      [],
    );
    expect(overriddenClean.hasPlan).toBe(true);
    expect(overriddenClean.inPlan).toEqual(["internal/desk/a.go"]);
    expect(overriddenClean.outOfPlan).toEqual([]);

    const bannerHtml = renderToStaticMarkup(
      <DiffDriftBanner
        diffPaths={["internal/desk/a.go", "internal/desk/b.go"]}
        plannedPaths={["internal/desk/a.go", "internal/desk/b.go"]}
        serverOutside={["internal/desk/b.go"]}
        defaultExpanded
        locale="en"
      />,
    );
    expect(bannerHtml).toContain('data-diff-drift-banner="warning"');
    expect(bannerHtml).toContain('data-drift-file="internal/desk/b.go"');
    expect(bannerHtml).toContain("1 out of plan");
  });
});

describe("stale file markers in DiffFlowOutline and DiffSheetHeader", () => {
  it("highlights stale files with count and badge in both flow and alpha modes", () => {
    const files = [
      makeMockFile("web/src/features/desk/sheets/diff-sheet.tsx", 14, 3),
      makeMockFile("web/src/features/desk/sheets/diff-flow-order.ts", 4, 2),
    ];
    const staleSet = new Set(["./web/src/features/desk/sheets/diff-sheet.tsx"]);

    const flowHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles(files, "flow")}
        orderMode="flow"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        staleFileSet={staleSet}
        onSelectFile={() => {}}
        locale="ru"
      />,
    );
    expect(flowHtml).toContain('data-diff-stale-count="1"');
    expect(flowHtml).toContain("1 изм. после решения");
    expect(flowHtml).toContain('data-flow-file="web/src/features/desk/sheets/diff-sheet.tsx" data-flow-stale="true"');
    expect(flowHtml).toContain('data-stale-badge="true"');
    expect(flowHtml).toContain("обновлён");
    expect(flowHtml).toContain('data-flow-file="web/src/features/desk/sheets/diff-flow-order.ts" title="web/src/features/desk/sheets/diff-flow-order.ts"');

    const alphaHtml = renderToStaticMarkup(
      <DiffFlowOutline
        orderedFiles={orderDiffFiles(files, "alpha")}
        orderMode="alpha"
        hideGenerated={false}
        outOfPlanSet={new Set()}
        highRiskSet={new Set()}
        staleFileSet={staleSet}
        onSelectFile={() => {}}
        locale="en"
      />,
    );
    expect(alphaHtml).toContain('data-diff-stale-count="1"');
    expect(alphaHtml).toContain("1 changed since decision");
    expect(alphaHtml).toContain('data-flow-stale="true"');
    expect(alphaHtml).toContain(">stale<");
  });

  it("renders decision_delta and stale badges in DiffSheetHeader from gitSnapshot target and omits them without snapshots", () => {
    const entity = {
      code: "VRN-1198",
      title: "Tree diff",
      parts: [],
      paths: [],
      history: [
        {
          id: 20, key: "R7", commitSha: "2222222222222222222222222222222222222222",
          baseSha: "0000000000000000000000000000000000000000",
          gitSnapshot: {
            treeSha: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
            fileBlobs: { "web/src/a.ts": "blob-new", "web/src/b.ts": "blob-same" },
          },
        },
        {
          id: 10, key: "R7", decision: "return", commitSha: "1111111111111111111111111111111111111111",
          baseSha: "0000000000000000000000000000000000000000",
          gitSnapshot: {
            treeSha: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
            fileBlobs: { "web/src/a.ts": "blob-old", "web/src/b.ts": "blob-same" },
          },
        },
      ],
    } as unknown as StreamEntity;

    const deltaTarget = collectEntityDiffTargets(entity).find((t) => t.kind === "decision_delta");
    expect(deltaTarget).toBeDefined();
    const staleSet = computeStaleFileSet(deltaTarget);
    expect([...staleSet]).toEqual(["web/src/a.ts"]);

    const baseProps = {
      entity, diffFilesCount: 2, totalAdd: 10, totalDel: 3, codeRemarksCount: 0,
      orderMode: "flow" as const, onOrderModeChange: () => {},
      labels: getDirectDiffFlowLabels("en"), onCloseSheet: () => {},
    };
    const headerWithStale = renderToStaticMarkup(
      <DiffSheetHeader {...baseProps} staleFilesCount={staleSet.size} isDecisionDelta={deltaTarget?.kind === "decision_delta"} />,
    );
    expect(headerWithStale).toContain('data-diff-decision-delta="true"');
    expect(headerWithStale).toContain("Δ since decision");
    expect(headerWithStale).toContain('data-diff-stale-badge="true"');
    expect(headerWithStale).toContain("1 stale");

    const headerClean = renderToStaticMarkup(<DiffSheetHeader {...baseProps} />);
    expect(headerClean).not.toContain("data-diff-decision-delta");
    expect(headerClean).not.toContain("data-diff-stale-badge");
  });
});
