import { describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { acceptCompose, DraftFiles, type TaskDraft } from "@/app/draft-files";
import { ReviewArtifactsPanel } from "@/features/desk/sheets/review-artifacts-panel";
import { CodeDiffCard } from "./code-diff";
import { isPreviewSpace, previewKind } from "./file-preview";
import { MarkdownProse, resolveMarkdownLink } from "./markdown";

const note = new File(["text"], "note.md");
const shot = new File(["img"], "screen.png", { type: "image/png" });
const draft = { title: "Work", body: "Unsaved", files: [note] };

function compose(detail: unknown, current: TaskDraft = draft) {
  const event = new CustomEvent("vernier:compose", { cancelable: true, detail });
  let accepted: TaskDraft | undefined;
  acceptCompose(event, current, value => { accepted = value; });
  return { accepted, handled: event.defaultPrevented };
}

describe("local compose", () => {
  it("acknowledges synchronously, preserving unsaved text and files without submission", () => {
    const next = { title: "Share", body: "Details", files: [shot] };
    expect(compose(next, { title: "", body: "", files: [] })).toEqual({ accepted: next, handled: true });
    const result = compose(next);
    expect(result.handled).toBe(true);
    expect(result.accepted?.title).toBe("Work");
    expect(result.accepted?.body).toBe("Unsaved\n\nShare\n\nDetails");
    expect(result.accepted?.files).toEqual([note, shot]);
    expect(draft.files).toHaveLength(1);
  });

  it("lets the sender handle invalid shares, overflow and drafts awaiting a letter retry", () => {
    for (const files of [Array(8).fill(note), [{}], null, ["file:///etc"]]) {
      expect(compose({ title: "test", body: "", files })).toEqual({ handled: false, accepted: undefined });
    }
    expect(compose({ title: "", body: "", files: [] }).handled).toBe(false);
    expect(compose(draft, { ...draft, taskId: "id" }).handled).toBe(false);
  });

  it("shows files with separate preview and remove buttons, none of which submit", () => {
    const html = renderToStaticMarkup(<DraftFiles files={[note, shot]} add={() => {}} remove={() => {}}
      disabled={false} invalid={false} />);
    expect(html).toContain("note.md");
    expect(html).toContain("screen.png");
    expect(html.match(/aria-keyshortcuts="Space"/g)).toHaveLength(2);
    expect(html.match(/type="button"/g)).toHaveLength(5);
    expect(html).not.toContain('type="submit"');
  });
});

describe("Quick Look", () => {
  it("only handles unmodified space outside editing controls", () => {
    const key = (overrides = {}) => isPreviewSpace({ code: "Space", ...overrides } as KeyboardEvent);
    expect(key()).toBe(true);
    expect(key({ code: "KeyA" })).toBe(false);
    for (const flag of ["defaultPrevented", "isComposing", "ctrlKey", "altKey", "metaKey", "shiftKey"]) {
      expect(key({ [flag]: true })).toBe(false);
    }
    expect(key({ target: { isContentEditable: true } })).toBe(false);
    for (const field of ["input", "textarea", "select", "[contenteditable]", '[role="textbox"]']) {
      expect(key({ target: { closest: (selector: string) => selector.includes(field) } })).toBe(false);
    }
  });

  it("accepts only local manifest links and does not fetch files during render", () => {
    const id = "a".repeat(64);
    const href = "#vrn-file-" + id;
    expect(resolveMarkdownLink(href)).toEqual({ kind: "file", id });
    for (const bad of [href + "x", href.slice(0, -1), href + "/../", "https://example.org/" + href]) {
      expect(resolveMarkdownLink(bad).kind).not.toBe("file");
    }
    const html = renderToStaticMarkup(<MarkdownProse content={`[file 1](${href})`} />);
    expect(html).toContain('aria-keyshortcuts="Space"');
    expect(html).not.toContain(id);
    expect(html).not.toContain("data-file-preview");
  });

  it("exposes Space on a collapsed diff and on review screenshots", () => {
    const diff = renderToStaticMarkup(<CodeDiffCard filePath="x.go" additions={1} deletions={0}
      collapsed lines={[{ type: "add", text: "new" }]} />);
    expect(diff).toMatch(/data-slot="code-diff-header"[^>]+aria-keyshortcuts="Space"/);
    const panel = renderToStaticMarkup(<ReviewArtifactsPanel initialArtifacts={[{
      id: 1, caption: "screen", kind: "screenshot", provenance: "agent_uploaded", content_url: "/api/review-artifacts/1/content",
      task_key: "VRN-1", part_key: "R1", tree_sha: "", group_key: "", variant: "",
      media_type: "image/png", size_bytes: 3, blob_sha256: "", created_at: "",
    }]} />);
    expect(panel).toMatch(/<button[^>]+aria-keyshortcuts="Space"[^>]+data-artifact-open="1"/);
  });

  it("renders markup as text and limits inline image formats", () => {
    expect(previewKind(note)).toBe("text");
    expect(previewKind(shot)).toBe("image");
    expect(previewKind(new File([], "x.svg", { type: "image/svg+xml" }))).toBe("text");
    expect(previewKind(new File([], "x.html", { type: "text/html" }))).toBe("text");
    expect(previewKind(new File([], "x.bin"))).toBe("binary");
  });
});
