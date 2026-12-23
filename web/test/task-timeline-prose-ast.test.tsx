import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { MarkdownProse } from "@/components/ui/markdown";
import {
  formatReadableProse,
  isTextRedundantWithBody,
  TaskDescriptionBlock,
} from "@/features/task-timeline/task-timeline-prose";
import type { StreamEntity } from "@/lib/stream-items";

const digest = "0123456789ABCDEF".repeat(4);
const hash = `sha256=${digest}`;
const trimmedHash = "`sha256=0123456789AB…`";

describe("Timeline prose checksum formatting", () => {
  it("preserves source spelling and line endings around prose edits", () => {
    const raw = `\uFEFF# **${hash}**\r\n\r\n😀 Verify &amp; evidence_${hash}.  \r\nDone.`;
    const expected = `\uFEFF# **${trimmedHash}**\r\n\r\n😀 Verify &amp; \`evidence_sha256=0123456789AB…\`.  \r\nDone.`;
    expect(formatReadableProse(raw)).toBe(expected);
    expect(formatReadableProse(expected)).toBe(expected);
  });

  it("keeps YAML frontmatter intact when shortening the body", () => {
    const frontmatter = `\uFEFF---\r\ntitle: ${hash}\r\n---\r\n\r\n`;
    expect(formatReadableProse(frontmatter + hash)).toBe(frontmatter + trimmedHash);
  });

  it("keeps nested quotes and their lazy continuation intact", () => {
    const quoted = `> > Quoted ${hash}\nLazy continuation: ${hash}`;
    const formatted = formatReadableProse(`${quoted}\n\nCurrent: ${hash}`);
    expect(formatted).toBe(`${quoted}\n\nCurrent: ${trimmedHash}`);
    const html = renderToStaticMarkup(<MarkdownProse content={formatted} />);
    expect(html).toContain(`<blockquote>\n<blockquote>\n<p>Quoted ${hash}`);
    expect(html).toContain("<code>sha256=0123456789AB…</code>");
  });

  it("keeps link and image syntax, bare URIs and adjacent code spans intact", () => {
    const url = `https://example.test/a;${hash}`;
    const protectedSource = [
      `[**${hash}**](${url} "${hash}")`,
      `[${hash}][artifact]`,
      `![${hash}](${url})`,
      url,
      `ftp://example.test/a;${hash}`,
      `${hash}\`adjacent\` then \`adjacent\`${hash}`,
      `[artifact]: ${url}`,
    ].join("\n\n");
    expect(formatReadableProse(`${protectedSource}\n\nVerify ${hash}`)).toBe(
      `${protectedSource}\n\nVerify ${trimmedHash}`,
    );
  });
});

describe("Timeline prose comparison", () => {
  it("requires a whole quote match and preserves its distinction from prose", () => {
    const quote = "> Verify rollout\n> in the east.";
    expect(isTextRedundantWithBody("Verify rollout", quote)).toBe(false);
    expect(isTextRedundantWithBody("&gt; Verify rollout\nin the east.", quote)).toBe(false);
    expect(isTextRedundantWithBody(quote, `Notes\n\n${quote}`)).toBe(true);
    expect(isTextRedundantWithBody("> Verify rollout…", "> Verify rollout in the east.")).toBe(false);
  });

  it("compares headings by their prose and treats embedded literals as a unit", () => {
    const body = "Verify **rollout**\n=================\n\nRun `printf west`. Then [open the report](./report.md).";
    expect(isTextRedundantWithBody("## Verify rollout ##", body)).toBe(true);
    expect(isTextRedundantWithBody("Run ``printf west``", body)).toBe(true);
    expect(isTextRedundantWithBody("printf", body)).toBe(false);
    expect(isTextRedundantWithBody("the report", body)).toBe(false);
    expect(isTextRedundantWithBody("[open the report](./other.md)", body)).toBe(false);
  });
});

function renderSummary(summary: string): string {
  const entity: StreamEntity = {
    id: "VRN-1041",
    code: "VRN-1041",
    number: 1041,
    title: "Verify rollout",
    summary,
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
    branch: "verify-rollout",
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
  };
  return renderToStaticMarkup(
    <TaskDescriptionBlock entity={entity} incoming={false} cleanTitle={entity.title} />,
  );
}

describe("Timeline description headings", () => {
  it("omits summaries consisting solely of the same ATX or Setext heading", () => {
    expect(renderSummary("## Verify **rollout** ##")).toBe("");
    expect(renderSummary("Verify rollout\r\n================")).toBe("");
  });

  it("keeps a heading with accompanying prose and heading-like code or quotes", () => {
    expect(renderSummary("# Verify rollout\n\nConfirm recovery.")).toContain("Confirm recovery.");
    expect(renderSummary("# Verify rollback")).toContain("Verify rollback");
    expect(renderSummary("## Verify `rollout` ##")).toContain("<code>rollout</code>");
    expect(renderSummary("# Verify [rollout](https://example.test/rollout)")).toContain("https://example.test/rollout");
    expect(renderSummary("    # Verify rollout")).toContain("<code># Verify rollout");
    expect(renderSummary("> # Verify rollout")).toContain("<blockquote>");
  });
});
