import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { CoordinatorRunnersPanel } from "@/features/coordinator/coordinator-runners-panel";
import type { DetectedRunner, RunnersConfig } from "@/features/coordinator/types";

function overrideGlobals(values: Record<string, unknown>): () => void {
  const previous = new Map<string, PropertyDescriptor | undefined>();
  for (const [key, value] of Object.entries(values)) {
    previous.set(key, Object.getOwnPropertyDescriptor(globalThis, key));
    Object.defineProperty(globalThis, key, {
      value,
      configurable: true,
      writable: true,
    });
  }
  return () => {
    for (const [key, desc] of previous.entries()) {
      if (desc) Object.defineProperty(globalThis, key, desc);
      else Reflect.deleteProperty(globalThis, key);
    }
  };
}

function createDomEnv() {
  const dom = new JSDOM("<!doctype html><html><body><div id='root'></div></body></html>", {
    url: "http://127.0.0.1:8791/",
  });
  const restore = overrideGlobals({
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    HTMLSelectElement: dom.window.HTMLSelectElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
    ResizeObserver: class {
      observe() {}
      unobserve() {}
      disconnect() {}
    },
    getComputedStyle: dom.window.getComputedStyle.bind(dom.window),
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  const container = dom.window.document.getElementById("root")!;
  return {
    dom,
    container,
    cleanup() {
      restore();
      dom.window.close();
    },
  };
}

function setSelectValue(select: HTMLSelectElement, value: string, dom: JSDOM) {
  const setter = Object.getOwnPropertyDescriptor(dom.window.HTMLSelectElement.prototype, "value")?.set;
  setter?.call(select, value);
  select.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
}

function makeRunners(): DetectedRunner[] {
  return [
    {
      id: "codex",
      label: "Codex CLI (codex)",
      binary: "codex",
      resolved_path: "/usr/local/bin/codex",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: true,
      builtin: true,
      profile: {
        label: "Codex CLI (codex)",
        binary: "codex",
        args: ["--sandbox", "workspace-write", "exec", "--json", "-"],
        parser: "codex_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
    {
      id: "claude",
      label: "Claude Code (claude)",
      binary: "claude",
      resolved_path: "/usr/local/bin/claude",
      available: true,
      hook_supported: true,
      hook_status: "not_configured",
      default: false,
      builtin: true,
      profile: {
        label: "Claude Code (claude)",
        binary: "claude",
        args: ["-p", "--output-format", "stream-json"],
        parser: "claude_jsonl",
        prompt_mode: "stdin",
        enabled: true,
      },
    },
    {
      id: "acp-agent",
      label: "ACP Agent",
      binary: "acp-agent",
      resolved_path: "/usr/local/bin/acp-agent",
      available: true,
      hook_supported: true,
      hook_status: "ready",
      default: false,
      builtin: false,
      profile: {
        label: "ACP Agent",
        binary: "acp-agent",
        args: ["--acp"],
        parser: "acp",
        prompt_mode: "acp",
        enabled: true,
      },
    },
  ];
}

describe("CoordinatorRunnersPanel ACP runner support", () => {
  it("renders ACP Gatekeeper badge only for ACP profiles and not for codex/claude", () => {
    const html = renderToStaticMarkup(
      React.createElement(CoordinatorRunnersPanel, {
        runners: makeRunners(),
        defaultProfile: "codex",
        enabled: true,
        busyAction: null,
        onSaveRunners: () => {},
        onDryRun: async () => null,
      }),
    );

    const dom = new JSDOM(html);
    try {
      const codexCard = dom.window.document.querySelector('[data-runner-profile-card="codex"]');
      const claudeCard = dom.window.document.querySelector('[data-runner-profile-card="claude"]');
      const acpCard = dom.window.document.querySelector('[data-runner-profile-card="acp-agent"]');

      expect(codexCard).not.toBeNull();
      expect(claudeCard).not.toBeNull();
      expect(acpCard).not.toBeNull();

      expect(codexCard?.querySelector('[data-runner-acp-badge="true"]')).toBeNull();
      expect(claudeCard?.querySelector('[data-runner-acp-badge="true"]')).toBeNull();

      const acpBadge = acpCard?.querySelector('[data-runner-acp-badge="true"]');
      expect(acpBadge).not.toBeNull();
      expect(acpBadge?.textContent).toBe("ACP · Gatekeeper");
    } finally {
      dom.window.close();
    }
  });

  it("synchronizes parser and prompt mode when toggling ACP and saves paired acp values", async () => {
    const env = createDomEnv();
    const savedConfigs: RunnersConfig[] = [];
    let root: Root | null = null;

    try {
      root = createRoot(env.container);
      await act(async () => {
        root!.render(
          React.createElement(CoordinatorRunnersPanel, {
            runners: makeRunners(),
            defaultProfile: "codex",
            enabled: true,
            busyAction: null,
            onSaveRunners: (cfg) => {
              savedConfigs.push(cfg);
            },
            onDryRun: async () => null,
          }),
        );
      });

      const editCodexBtn = env.container.querySelector<HTMLButtonElement>('[data-runner-edit="codex"]');
      expect(editCodexBtn).not.toBeNull();
      await act(async () => {
        editCodexBtn!.click();
      });

      const editor = env.container.querySelector('[data-runner-editor="codex"]');
      expect(editor).not.toBeNull();

      const parserSelect = editor!.querySelector<HTMLSelectElement>('select[aria-label="Парсер вывода"]');
      const promptSelect = editor!.querySelector<HTMLSelectElement>('select[aria-label="Способ передачи промпта"]');
      expect(parserSelect).not.toBeNull();
      expect(promptSelect).not.toBeNull();
      expect(parserSelect!.value).toBe("codex_jsonl");
      expect(promptSelect!.value).toBe("stdin");

      // Selecting parser="acp" must sync promptMode to "acp".
      await act(async () => {
        setSelectValue(parserSelect!, "acp", env.dom);
      });
      expect(parserSelect!.value).toBe("acp");
      expect(promptSelect!.value).toBe("acp");

      // Switching promptMode away from "acp" must reset parser to safe default "text".
      await act(async () => {
        setSelectValue(promptSelect!, "arg", env.dom);
      });
      expect(promptSelect!.value).toBe("arg");
      expect(parserSelect!.value).toBe("text");

      // Selecting promptMode="acp" must sync parser back to "acp".
      await act(async () => {
        setSelectValue(promptSelect!, "acp", env.dom);
      });
      expect(parserSelect!.value).toBe("acp");
      expect(promptSelect!.value).toBe("acp");

      // Switching parser away from "acp" must reset promptMode to safe default "stdin".
      await act(async () => {
        setSelectValue(parserSelect!, "claude_jsonl", env.dom);
      });
      expect(parserSelect!.value).toBe("claude_jsonl");
      expect(promptSelect!.value).toBe("stdin");

      // Set back to ACP and save via onSaveRunners.
      await act(async () => {
        setSelectValue(parserSelect!, "acp", env.dom);
      });
      expect(parserSelect!.value).toBe("acp");
      expect(promptSelect!.value).toBe("acp");

      const saveBtn = editor!.querySelector<HTMLButtonElement>('[data-runner-save="codex"]');
      expect(saveBtn).not.toBeNull();
      await act(async () => {
        saveBtn!.click();
      });

      expect(savedConfigs).toHaveLength(1);
      expect(savedConfigs[0].profiles?.codex?.parser).toBe("acp");
      expect(savedConfigs[0].profiles?.codex?.prompt_mode).toBe("acp");
    } finally {
      if (root) {
        await act(async () => {
          root!.unmount();
        });
      }
      env.cleanup();
    }
  });
});
