import { describe, expect, it } from "bun:test";
import { readdirSync, readFileSync } from "node:fs";
import { join, relative } from "node:path";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { EmptyState } from "@/components/ui/empty-state";
import { Popover, PopoverContent, PopoverTrigger } from "@/components/ui/popover";

const WEB_SRC = new URL("../src", import.meta.url).pathname;

function collectSourceFiles(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) {
      out.push(...collectSourceFiles(full));
      continue;
    }
    if (!/\.(ts|tsx)$/.test(entry.name) || /\.test\.(ts|tsx)$/.test(entry.name)) {
      continue;
    }
    out.push(full);
  }
  return out;
}

describe("Web API boundary and Base UI guardrails", () => {
  it("forbids direct deskFetch( or raw fetch( calls in features, components, and app", () => {
    const violations: string[] = [];
    for (const subdir of ["features", "components", "app"]) {
      for (const file of collectSourceFiles(join(WEB_SRC, subdir))) {
        const content = readFileSync(file, "utf8");
        if (/\bdeskFetch\s*(?:<[^>]*>)?\s*\(/.test(content) || /\bfetch\s*\(/.test(content)) {
          violations.push(relative(WEB_SRC, file));
        }
      }
    }
    expect(violations).toEqual([]);
  });

  it("forbids direct @base-ui/react imports and raw createPortal outside components/ui", () => {
    const baseUiViolations: string[] = [];
    const portalViolations: string[] = [];
    for (const subdir of ["features", "components", "app"]) {
      for (const file of collectSourceFiles(join(WEB_SRC, subdir))) {
        const rel = relative(WEB_SRC, file);
        const content = readFileSync(file, "utf8");
        if (/\bcreatePortal\s*\(/.test(content)) {
          portalViolations.push(rel);
        }
        if (rel.startsWith("components/ui/")) continue;
        if (/from\s+["']@base-ui\/react\//.test(content)) {
          baseUiViolations.push(rel);
        }
      }
    }
    expect(baseUiViolations).toEqual([]);
    expect(portalViolations).toEqual([]);
  });
});

describe("ADR-0025 shared UI primitives and craft invariants", () => {
  it("renders shared EmptyState and exports Popover primitives", () => {
    const html = renderToStaticMarkup(
      React.createElement(EmptyState, {
        title: "No entries",
        description: "Quiet precision empty surface.",
        action: React.createElement("button", { type: "button" }, "Reset"),
      }),
    );
    expect(html).toContain('data-slot="empty-state"');
    expect(html).toContain("No entries");
    expect(html).toContain("Quiet precision empty surface.");
    expect(html).toContain("Reset");
    expect(Popover).toBeDefined();
    expect(PopoverTrigger).toBeDefined();
    expect(PopoverContent).toBeDefined();
  });

  it("keeps coordinator/types.ts pure, eliminates synthetic Cmd+K, emoji, hardcoded mermaid hex, and nested SegmentedTrack", () => {
    const coordTypes = readFileSync(join(WEB_SRC, "features/coordinator/types.ts"), "utf8");
    expect(coordTypes).not.toContain("window.dispatchEvent");
    expect(coordTypes).not.toContain("history.replaceState");

    const knowledgeSheet = readFileSync(join(WEB_SRC, "features/desk/knowledge-sheet.tsx"), "utf8");
    expect(knowledgeSheet).not.toContain("new KeyboardEvent");

    const taskFiles = readFileSync(join(WEB_SRC, "api/desk/task-files.ts"), "utf8");
    const navGraph = readFileSync(join(WEB_SRC, "lib/nav-graph.ts"), "utf8");
    expect(taskFiles).not.toContain("\u{1F4CE}");
    expect(navGraph).not.toContain("\u{1F4CE}");

    const mermaidBlock = readFileSync(join(WEB_SRC, "components/ui/mermaid-block.tsx"), "utf8");
    expect(mermaidBlock).not.toMatch(/#[0-9a-fA-F]{6}\b/);

    for (const rel of [
      "features/coordinator/chat-settings-drawer.tsx",
      "features/stream/stream-diff-toolbar.tsx",
      "features/desk/graph-overlay-controls.tsx",
    ]) {
      const src = readFileSync(join(WEB_SRC, rel), "utf8");
      const count = (src.match(/<SegmentedTrack\b/g) ?? []).length;
      expect(count).toBeLessThanOrEqual(1);
    }
  });
});
