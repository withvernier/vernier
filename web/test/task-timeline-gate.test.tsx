import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import type { Integration } from "@/api/generated/model";
import { MergeAirlockProof } from "@/features/task-timeline/task-timeline-gate";

const SHA_HEAD = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
const SHA_A = "1111111111111111111111111111111111111111";

function makeMerge(overrides: Partial<Integration> = {}): Integration {
  return {
    canMerge: false,
    commits: [SHA_A],
    conflicts: [],
    warnings: [],
    mergeBlocked: "",
    repo: "proj-1",
    sha: SHA_A,
    source: "feat/vrn-382",
    target: "main",
    targetHead: SHA_HEAD,
    tasks: ["VRN-382"],
    updateCheckout: false,
    ...overrides,
  };
}

describe("MergeAirlockProof L4 dirtyPaths display", () => {
  it("renders concrete dirtyPaths and branch inside the mergeBlocked alert", () => {
    const html = renderToStaticMarkup(
      <MergeAirlockProof
        merge={makeMerge({
          dirty: true,
          dirtyBranch: "main",
          dirtyPaths: ["internal/desk/candidate.go", "web/openapi.json"],
          mergeBlocked:
            "в целевой ветке есть изменения файлов или индекса (internal/desk/candidate.go, web/openapi.json). Сохраните их перед слиянием",
        })}
        parts={[
          {
            key: "R1",
            state: "accepted",
            text: "Dirty paths support",
            paths: [],
            requiredChecks: [],
          },
        ]}
        mergeEvidence={[{ scenario: "go test -race", status: "passed" }]}
      />,
    );

    expect(html).toContain('data-merge-blocked="true"');
    expect(html).toContain('data-dirty-paths="2"');
    expect(html).toContain("Незакоммиченные файлы (main):");
    expect(html).toContain("internal/desk/candidate.go");
    expect(html).toContain("web/openapi.json");
  });

  it("omits dirtyPaths list when mergeBlocked has no dirtyPaths", () => {
    const html = renderToStaticMarkup(
      <MergeAirlockProof
        merge={makeMerge({
          mergeBlocked: "целевая ветка открыта в другой рабочей копии",
        })}
        parts={[
          {
            key: "R1",
            state: "accepted",
            text: "Blocked by other worktree",
            paths: [],
            requiredChecks: [],
          },
        ]}
        mergeEvidence={[]}
      />,
    );

    expect(html).toContain('data-merge-blocked="true"');
    expect(html).toContain("целевая ветка открыта в другой рабочей копии");
    expect(html).not.toContain("data-dirty-paths");
  });

  it("omits mergeBlocked block when merge is ready", () => {
    const html = renderToStaticMarkup(
      <MergeAirlockProof
        merge={makeMerge({
          canMerge: true,
          mergeBlocked: "",
          dirtyPaths: [],
        })}
        parts={[
          {
            key: "R1",
            state: "accepted",
            text: "Ready to merge",
            paths: [],
            requiredChecks: [],
          },
        ]}
        mergeEvidence={[{ scenario: "go test -race", status: "passed" }]}
      />,
    );

    expect(html).not.toContain("data-merge-blocked");
    expect(html).not.toContain("data-dirty-paths");
  });
});
