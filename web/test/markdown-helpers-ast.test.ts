import { describe, expect, it } from "bun:test";
import * as fc from "fast-check";
import {
  extractInlineCodeEntityRefs,
  extractMarkdownLinks,
  extractMarkdownPlainText,
  findInlineEntityRefs,
  matchServerPlanBlock,
  normalizeIndentedPlanBlocks,
  stripYamlFrontmatter,
} from "@/components/ui/markdown-helpers";
import { extractProposalPlanDraft } from "@/lib/proposal-plan-draft";

describe("stripYamlFrontmatter via remark-frontmatter AST", () => {
  it("strips valid YAML frontmatter across LF, CRLF, UTF-8 BOM, trailing fence spaces, and empty body", () => {
    expect(
      stripYamlFrontmatter(
        "---\ntitle: Architecture\nstatus: accepted\n---\n\n# Body",
      ),
    ).toBe("# Body");

    expect(
      stripYamlFrontmatter(
        "\uFEFF---\r\nЗаголовок: Черновик\r\nstatus: draft\r\n---\r\n\r\nТекст",
      ),
    ).toBe("Текст");

    expect(
      stripYamlFrontmatter("---   \ntitle: Spaced\n---   \nBody line"),
    ).toBe("Body line");

    expect(stripYamlFrontmatter("---\ntitle: Only metadata\n---")).toBe("");

    expect(
      stripYamlFrontmatter(
        "---\ntags:\n- alpha\n  note: nested\n- beta\nsummary: |\n  line one\n---\n  indented body",
      ),
    ).toBe("  indented body");
  });

  it("preserves non-YAML horizontal rule blocks, empty rules, unclosed rules, and fenced rules", () => {
    const cases = [
      "---\nhttps://example.org/release\n---\nBody",
      "---\nОбычный абзац\n---\nПродолжение",
      "---\nNote: summary\n- item\n---\nTail",
      "---\nmeta:\n  author: alice\n- stray\n---\nTail",
      "---\n---\nBody",
      "---\ntitle: Unclosed\nBody",
      "Intro\n\n---\ntitle: Not leading\n---\nBody",
      "```yaml\n---\ntitle: Inside fence\n---\n```",
    ];

    for (const doc of cases) {
      expect(stripYamlFrontmatter(doc)).toBe(doc);
    }
  });
});

describe("findInlineEntityRefs via mdast text-node traversal", () => {
  it("ignores entity tokens inside frontmatter, code blocks, inline code, links, autolinks, images, and HTML", () => {
    const doc = [
      "---",
      "title: VRN-100",
      "ref: ADR-0001",
      "---",
      "",
      "Prose VRN-42 and *ADR-0021* and **openspec/specs/mail/spec.md**.",
      "",
      "Skip `VRN-101`, [VRN-102](#VRN-103), [ADR-0002][r], ![VRN-104](chart.png).",
      "Skip https://example.org/VRN-105 and <https://example.org/VRN-106> and a@VRN-107.org.",
      'Skip <span data-id="VRN-108">VRN-43</span>.',
      "",
      "```ts",
      "const code = 'VRN-109 ADR-0003 openspec/specs/mail';",
      "```",
      "",
      "~~~md",
      "VRN-110",
      "~~~",
      "",
      "    VRN-111",
      "",
      "> Quote RINT-7",
      "",
      "| Col |",
      "| --- |",
      "| PROJ2-9 |",
      "",
      "[r]: ./ADR-0004.md",
    ].join("\n");

    const matches = findInlineEntityRefs(doc);
    expect(matches.map((m) => [m.raw, m.descriptor.flowLink])).toEqual([
      ["VRN-42", "entity:VRN-42"],
      ["ADR-0021", "doc:adr-0021"],
      ["openspec/specs/mail/spec.md", "doc:openspec/specs/mail"],
      ["VRN-43", "entity:VRN-43"],
      ["RINT-7", "entity:RINT-7"],
      ["PROJ2-9", "entity:PROJ2-9"],
    ]);

    for (const match of matches) {
      expect(doc.slice(match.start, match.end)).toBe(match.raw);
    }
  });

  it("preserves exact offsets with UTF-8 BOM, CRLF, escaped tokens, and non-YAML horizontal-rule prose", () => {
    const bomCrlf = "\uFEFFПривет\r\nСмотри VRN-17 и ADR-0021\r\n";
    const bomMatches = findInlineEntityRefs(bomCrlf);
    expect(bomMatches.map((m) => m.raw)).toEqual(["VRN-17", "ADR-0021"]);
    for (const m of bomMatches) {
      expect(bomCrlf.slice(m.start, m.end)).toBe(m.raw);
    }

    const escaped = "Escaped VRN\\-17 vs real VRN-18";
    const escapedMatches = findInlineEntityRefs(escaped);
    expect(escapedMatches.map((m) => m.raw)).toEqual(["VRN-18"]);
    expect(escaped.slice(escapedMatches[0].start, escapedMatches[0].end)).toBe(
      "VRN-18",
    );

    const nonYamlRule = "---\nVRN-17\n---\nVRN-18";
    const ruleMatches = findInlineEntityRefs(nonYamlRule);
    expect(ruleMatches.map((m) => m.raw)).toEqual(["VRN-17", "VRN-18"]);
    for (const m of ruleMatches) {
      expect(nonYamlRule.slice(m.start, m.end)).toBe(m.raw);
    }
  });
});

describe("extractInlineCodeEntityRefs via mdast inlineCode nodes", () => {
  it("extracts standalone entity inline code while skipping links, fenced code, frontmatter, and commands", () => {
    const doc = [
      "---",
      "title: `VRN-1`",
      "---",
      "Use `VRN-42`, `ADR-0021`, `openspec/specs/mail/spec.md`.",
      "Ignore [`VRN-17`](#VRN-99), `git show vrn-17`, and `VRN-1\nVRN-2`.",
      "",
      "```",
      "`VRN-500`",
      "```",
    ].join("\n");

    const refs = extractInlineCodeEntityRefs(doc);
    expect(refs.map((r) => [r.raw, r.descriptor.flowLink])).toEqual([
      ["VRN-42", "entity:VRN-42"],
      ["ADR-0021", "doc:adr-0021"],
      ["openspec/specs/mail/spec.md", "doc:openspec/specs/mail"],
    ]);
    for (const r of refs) {
      expect(doc.slice(r.start, r.end)).toBe(`\`${r.raw}\``);
    }
  });
});

describe("extractMarkdownLinks and extractMarkdownPlainText via mdast + mdast-util-to-string", () => {
  it("extracts inline, reference, autolink, and image links with flattened labels while ignoring code and frontmatter", () => {
    const doc = [
      "---",
      "note: See [fake](https://ignored.example)",
      "---",
      "Task [VRN-42](#VRN-42), formatted [**ADR-0021** (`chief`)][adr],",
      "image [![Схема](chart.png)](notes.md),",
      "spaced [Team Guide](<docs/team guide.md>),",
      "repo [Makefile](./Makefile#L2),",
      "auto https://example.org/docs,",
      "and unresolved [Broken][missing].",
      "",
      "Ignore inline `[not a link](docs/skip.md)`.",
      "",
      "```md",
      "[fenced](docs/skip-fence.md)",
      "```",
      "",
      "[adr]: ./ADR-0021-chief.md",
      "[adr]: ./ADR-9999-duplicate.md",
    ].join("\n");

    const links = extractMarkdownLinks(doc, { includeRepositoryFiles: true });
    expect(
      links.map((l) => ({
        label: l.label,
        href: l.href,
        target: l.target,
        repoPath: l.repositoryFile?.path,
        repoLine: l.repositoryFile?.line,
        referenceType: l.referenceType,
      })),
    ).toEqual([
      {
        label: "VRN-42",
        href: "#VRN-42",
        target: { kind: "task", code: "VRN-42" },
        repoPath: undefined,
        repoLine: undefined,
        referenceType: "inline",
      },
      {
        label: "ADR-0021 (chief)",
        href: "./ADR-0021-chief.md",
        target: { kind: "doc", docQuery: "ADR-0021" },
        repoPath: undefined,
        repoLine: undefined,
        referenceType: "reference",
      },
      {
        label: "Схема",
        href: "notes.md",
        target: { kind: "doc", docQuery: "notes.md" },
        repoPath: "notes.md",
        repoLine: undefined,
        referenceType: "inline",
      },
      {
        label: "Team Guide",
        href: "docs/team guide.md",
        target: { kind: "doc", docQuery: "docs/team guide.md" },
        repoPath: undefined,
        repoLine: undefined,
        referenceType: "inline",
      },
      {
        label: "Makefile",
        href: "./Makefile#L2",
        target: { kind: "blocked", href: "./Makefile#L2" },
        repoPath: "Makefile",
        repoLine: 2,
        referenceType: "inline",
      },
      {
        label: "https://example.org/docs",
        href: "https://example.org/docs",
        target: { kind: "external", href: "https://example.org/docs" },
        repoPath: undefined,
        repoLine: undefined,
        referenceType: "inline",
      },
    ]);
  });

  it("extracts plain text without YAML frontmatter or reference definitions while preserving non-YAML rules", () => {
    const withFm = [
      "---",
      "title: Hidden",
      "---",
      "",
      "# Заголовок",
      "",
      "Текст с **выделением**, `кодом` и [ссылкой][r].",
      "",
      "[r]: https://example.org",
    ].join("\n");

    expect(extractMarkdownPlainText(withFm)).toBe(
      "Заголовок\nТекст с выделением, кодом и ссылкой.",
    );

    const nonYaml = "---\nhttps://example.org/release\n---\nСверить";
    expect(extractMarkdownPlainText(nonYaml)).toBe(
      "https://example.org/release\nСверить",
    );
  });
});

describe("AST-backed vrn-plan fence matching and indented plan normalization", () => {
  it("normalizes 4-space and tab indented vrn-plan blocks while leaving 0-space and 2-space fences intact", () => {
    const twoSpace = '  ```vrn-plan\n  [{"Text":"OK"}]\n  ```';
    const twoBlocks = extractProposalPlanDraft(twoSpace).blocks;
    const twoRes = normalizeIndentedPlanBlocks(twoSpace, twoBlocks);
    expect(twoRes.text).toBe(twoSpace);

    const fourSpace =
      'Intro\n\n    ```vrn-plan\n    [{"Text":"Indented"}]\n    ```';
    const fourBlocks = extractProposalPlanDraft(fourSpace).blocks;
    const fourRes = normalizeIndentedPlanBlocks(fourSpace, fourBlocks);
    expect(fourRes.text).toBe(
      'Intro\n\n```vrn-plan\n    [{"Text":"Indented"}]\n```',
    );
    expect(fourRes.blocks).toHaveLength(1);

    const tabIndented = '\t```vrn-plan\n\t[{"Text":"Tab"}]\n\t```';
    const tabRes = normalizeIndentedPlanBlocks(
      tabIndented,
      extractProposalPlanDraft(tabIndented).blocks,
    );
    expect(tabRes.text).toBe('```vrn-plan\n\t[{"Text":"Tab"}]\n```');
    expect(tabRes.blocks).toHaveLength(1);
  });

  it("matches backtick vrn-plan AST nodes and rejects tilde fences or mismatched secondary blocks", () => {
    const fourTickClose =
      "```vrn-plan\n" +
      '[{"Text":"Пример"}]\n' +
      "````\n\n" +
      "```vrn-plan\n" +
      '[{"Text":"Второй"}]\n' +
      "```";
    const { text, blocks } = normalizeIndentedPlanBlocks(
      fourTickClose,
      extractProposalPlanDraft(fourTickClose).blocks,
    );
    expect(text).toBe(fourTickClose);
    expect(blocks).toHaveLength(1);

    const firstEnd = fourTickClose.indexOf("````") + 4;
    const secondStart = fourTickClose.lastIndexOf("```vrn-plan");
    expect(
      matchServerPlanBlock(
        blocks,
        text,
        { position: { start: { offset: 0 }, end: { offset: firstEnd } } },
        '[{"Text":"Пример"}]\n',
      ),
    ).toBe(blocks[0]);
    expect(
      matchServerPlanBlock(
        blocks,
        text,
        {
          position: {
            start: { offset: secondStart },
            end: { offset: fourTickClose.length },
          },
        },
        '[{"Text":"Второй"}]\n',
      ),
    ).toBeNull();

    const tilde = '~~~vrn-plan\n[{"Text":"Tilde"}]\n~~~';
    expect(
      matchServerPlanBlock(
        blocks,
        tilde,
        { position: { start: { offset: 0 }, end: { offset: tilde.length } } },
        '[{"Text":"Tilde"}]\n',
      ),
    ).toBeNull();
  });
});

describe("Property-based AST invariants for markdown-helpers", () => {
  const taskKeyArb = fc
    .tuple(
      fc.constantFrom("VRN", "RINT", "PROJ2"),
      fc.integer({ min: 1, max: 999 }),
    )
    .map(([prefix, num]) => `${prefix}-${num}`);

  it("never matches entity refs inside backtick inline code, links, fenced code, or valid YAML frontmatter", () => {
    fc.assert(
      fc.property(
        taskKeyArb,
        taskKeyArb,
        taskKeyArb,
        taskKeyArb,
        (fmKey, codeKey, linkKey, proseKey) => {
          const doc = [
            "---",
            `ref: ${fmKey}`,
            "---",
            `Inline \`${codeKey}\`, link [${linkKey}](#${linkKey}), prose ${proseKey}.`,
            "",
            "```",
            codeKey,
            "```",
          ].join("\n");

          const matches = findInlineEntityRefs(doc);
          expect(matches).toHaveLength(1);
          expect(matches[0]?.raw).toBe(proseKey);
          expect(doc.slice(matches[0].start, matches[0].end)).toBe(proseKey);
        },
      ),
      { seed: 104101, numRuns: 60 },
    );
  });

  it("never extracts links wrapped in inline code or fenced code blocks", () => {
    const slugArb = fc.stringMatching(/^[a-z][a-z0-9-]{1,10}$/);

    fc.assert(
      fc.property(slugArb, slugArb, slugArb, (hidden, fenced, visible) => {
        const doc = [
          `Ignore \`[${hidden}](docs/${hidden}.md)\` and open [${visible}](docs/${visible}.md).`,
          "",
          "```md",
          `[${fenced}](docs/${fenced}.md)`,
          "```",
        ].join("\n");

        const links = extractMarkdownLinks(doc);
        expect(links).toHaveLength(1);
        expect(links[0]?.label).toBe(visible);
        expect(links[0]?.target).toEqual({
          kind: "doc",
          docQuery: `docs/${visible}.md`,
        });
      }),
      { seed: 104102, numRuns: 60 },
    );
  });
});
