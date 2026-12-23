import { describe, expect, test } from "bun:test";
import {
  stripLeadingYamlFrontmatter,
  stripMarkdownInline,
} from "@/lib/strip-markdown";

describe("stripLeadingYamlFrontmatter via remark-frontmatter AST", () => {
  test("strips valid YAML frontmatter with CRLF and UTF-8 BOM", () => {
    const input = "\uFEFF---\r\ntitle: Architecture\r\nstatus: accepted\r\n---\r\n\r\n# Heading\r\nBody";
    expect(stripLeadingYamlFrontmatter(input)).toBe("# Heading\r\nBody");
  });

  test("preserves thematic break with plain prose that is not YAML mappings", () => {
    const input = "---\nJust a regular paragraph\n---\nNext";
    expect(stripLeadingYamlFrontmatter(input)).toBe(input);
  });

  test("stripMarkdownInline ignores leading YAML frontmatter node cleanly", () => {
    const input = "---\ntitle: Ignored\ntags:\n  - a\n---\n\nVisible **summary** text.";
    expect(stripMarkdownInline(input)).toBe("Visible summary text.");
  });
});
