import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { CodeDiffCard } from "@/components/ui/code-diff";
import type { MockDiffFile } from "@/data/mock-desk-types";
import type { StreamEntity } from "@/lib/stream-items";
import { buildDiffCommentsByFile, type EntityDiffTarget, type UnifiedRemark } from "./stream-diff-pane";

const sampleFile: MockDiffFile = {
  filePath: "internal/desk/work_submit.go",
  additions: 2,
  deletions: 0,
  tag: "modified",
  lines: [
    { type: "hunk", text: "@@ -70,2 +70,4 @@" },
    { type: "ctx", oldLine: 70, newLine: 70, text: "func applyVerdict() {" },
    { type: "add", newLine: 71, text: "  saveDiffComments()" },
  ],
};

describe("StreamDiffPane inline diff comments", () => {
  it("merges persisted server comments (read-only + sha) with draft remarks and resolves line keys by line number", () => {
    const entity = {
      code: "VRN-310",
      history: [
        {
          id: 601,
          key: "R1",
          decision: "return",
          at: "12:00",
          reason: "Доработать",
          commitSha: "abcdef1234567890",
          diffComments: [
            {
              id: 9,
              filePath: "internal/desk/work_submit.go",
              lineNumber: 71,
              commitSha: "abcdef1234567890",
              body: "Сохранить в review_diff_comment",
              author: "Вы",
            },
          ],
        },
      ],
    } as unknown as StreamEntity;

    const target: EntityDiffTarget = {
      id: "hist:601:R1",
      label: "R1",
      kind: "history",
      partKey: "R1",
      requestId: 601,
      head: "abcdef1234567890",
    };
    const drafts: UnifiedRemark[] = [
      {
        id: "draft-1",
        source: "code",
        anchor: "internal/desk/work_submit.go:70",
        filePath: "internal/desk/work_submit.go",
        lineNum: 70,
        lineKey: "internal/desk/work_submit.go:1",
        commitSha: "abcdef1234567890",
        note: "Черновик нового комментария",
      },
    ];

    const byFile = buildDiffCommentsByFile(drafts, entity, target, [sampleFile]);
    const list = byFile["internal/desk/work_submit.go"];
    expect(list).toHaveLength(2);
    expect(list[0]).toEqual({
      id: "srv-9",
      filePath: "internal/desk/work_submit.go",
      lineKey: "internal/desk/work_submit.go:2",
      lineNumber: 71,
      commitSha: "abcdef1234567890",
      readOnly: true,
      author: "Вы",
      time: "возврат L3",
      text: "Сохранить в review_diff_comment",
    });
    expect(list[1]).toEqual({
      id: "draft-1",
      filePath: "internal/desk/work_submit.go",
      lineKey: "internal/desk/work_submit.go:1",
      lineNumber: 70,
      commitSha: "abcdef1234567890",
      author: "Вы",
      time: "черновик",
      text: "Черновик нового комментария",
    });

    const html = renderToStaticMarkup(
      <CodeDiffCard
        filePath={sampleFile.filePath}
        additions={sampleFile.additions}
        deletions={sampleFile.deletions}
        lines={sampleFile.lines}
        comments={list}
        onDeleteComment={() => {}}
      />,
    );
    expect(html).toContain("Сохранить в review_diff_comment");
    expect(html).toContain("abcdef1");
    expect(html).toContain("возврат L3");
    // Exactly one delete button (for the draft comment; persisted readOnly comment has none).
    expect(html.match(/aria-label="Удалить замечание"/g)?.length).toBe(1);
  });
});
