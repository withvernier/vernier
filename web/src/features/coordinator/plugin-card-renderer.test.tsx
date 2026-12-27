import { describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import * as React from "react";
import { createRoot, type Root } from "react-dom/client";
import {
  MAX_UI_CARD_BLOCKS,
  MAX_UI_COMMANDS,
  normalizePluginCommands,
  normalizePluginUICard,
  type PluginUICard,
} from "@/api/desk/plugin-cards";
import { t } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { PluginCardRenderer } from "./plugin-card-renderer";

interface Harness {
  dom: JSDOM;
  container: HTMLDivElement;
  unmount: () => Promise<void>;
}

async function mountCard(element: React.ReactElement): Promise<Harness> {
  const dom = new JSDOM(
    "<!doctype html><html><body><div id='root'></div></body></html>",
    {
      url: "http://127.0.0.1:8791/",
    },
  );
  const restore = overrideGlobals({
    IS_REACT_ACT_ENVIRONMENT: true,
    window: dom.window,
    document: dom.window.document,
    navigator: dom.window.navigator,
    HTMLElement: dom.window.HTMLElement,
    HTMLButtonElement: dom.window.HTMLButtonElement,
    HTMLImageElement: dom.window.HTMLImageElement,
    Node: dom.window.Node,
    Element: dom.window.Element,
    Event: dom.window.Event,
    MouseEvent: dom.window.MouseEvent,
    MutationObserver: dom.window.MutationObserver,
  });
  const container = dom.window.document.getElementById(
    "root",
  ) as HTMLDivElement;
  const root: Root = createRoot(container);
  await React.act(async () => {
    root.render(element);
    await Promise.resolve();
  });
  return {
    dom,
    container,
    unmount: async () => {
      await React.act(async () => {
        root.unmount();
      });
      restore();
      dom.window.close();
    },
  };
}

describe("normalizePluginUICard and normalizePluginCommands", () => {
  it("drops unknown block types, unsafe image_ref URLs, and clamps >16 blocks", () => {
    const rawBlocks: unknown[] = [
      { type: "html", value: "<div>raw</div>" },
      { type: "iframe", value: "https://evil.example" },
      { type: "script", value: "alert(1)" },
      {
        type: "image_ref",
        image_url: "javascript:alert(1)",
        alt_text: "bad js",
      },
      {
        type: "image_ref",
        image_url: "data:image/png;base64,AAAA",
        alt_text: "bad data",
      },
      {
        type: "image_ref",
        image_url: "https://evil.example/a.png",
        alt_text: "bad external",
      },
      {
        type: "image_ref",
        image_url: "//evil.example/a.png",
        alt_text: "bad protocol-relative",
      },
      {
        type: "image_ref",
        image_url: "/api/plugins/../secret.png",
        alt_text: "bad traversal",
      },
      { type: "image_ref", image_url: "/files/xss.svg", alt_text: "bad svg" },
      {
        type: "image_ref",
        file: {
          url: "/api/plugins/demo/files/a.png",
          mime_type: "image/svg+xml",
        },
        alt_text: "bad mime",
      },
      {
        type: "image_ref",
        file: {
          url: "/api/plugins/demo/files/chart.png",
          mime_type: "image/png",
        },
        label: "Valid chart",
        alt_text: "Chart PNG",
      },
    ];
    for (let i = 0; i < 20; i += 1) {
      rawBlocks.push({
        type: "key_value",
        label: `Metric ${i}`,
        value: `${i} ms`,
      });
    }

    const card = normalizePluginUICard({
      plugin_id: "vernier.metrics",
      surface: "entity",
      title: "Metrics Card",
      blocks: rawBlocks,
    });

    expect(card).not.toBeNull();
    expect(card?.blocks.length).toBe(MAX_UI_CARD_BLOCKS);
    expect(card?.blocks[0]?.type).toBe("image_ref");
    expect(card?.blocks[0]?.image_url).toBe(
      "/api/plugins/demo/files/chart.png",
    );
    expect(card?.blocks.every((b) => b.type !== ("html" as never))).toBe(true);
  });

  it("normalizes, deduplicates, and clamps plugin commands to 32", () => {
    const rawCommands = Array.from({ length: 40 }, (_, i) => ({
      id: `cmd.${i}`,
      plugin_id: "vernier.jira",
      label: `Command ${i}`,
      description: `Desc ${i}`,
      action_id: `jira.run.${i}`,
      confirm_required: i % 2 === 0,
    }));
    rawCommands.unshift(
      {
        id: "cmd.0",
        plugin_id: "vernier.jira",
        label: "Command 0",
        description: "Duplicate",
        action_id: "jira.run.0",
        confirm_required: true,
      },
      {
        id: "",
        plugin_id: "vernier.jira",
        label: "Invalid",
        description: "",
        action_id: "jira.bad",
        confirm_required: false,
      },
    );

    const commands = normalizePluginCommands({ commands: rawCommands });
    expect(commands.length).toBe(MAX_UI_COMMANDS);
    expect(commands[0]?.id).toBe("cmd.0");
    expect(commands[1]?.id).toBe("cmd.1");
  });
});

describe("PluginCardRenderer", () => {
  it("renders all 5 declarative block types cleanly and invokes non-confirm actions", async () => {
    const executed: Array<{ pluginId: string; actionId: string }> = [];
    const card: PluginUICard = {
      plugin_id: "vernier.metrics",
      surface: "diff",
      title: "Latency Summary",
      subtitle: "Compared to main",
      blocks: [
        { type: "key_value", label: "P95", value: "14.2 ms" },
        { type: "badge", label: "Gate", value: "Warning", tone: "warn" },
        { type: "text", label: "Notes", value: "First line\nSecond line" },
        {
          type: "image_ref",
          label: "Histogram",
          alt_text: "Latency histogram",
          image_url: "/files/metrics/hist.webp",
        },
        {
          type: "action_button",
          label: "Refresh metrics",
          action_id: "metrics.refresh",
          confirm_required: false,
        },
      ],
    };

    const h = await mountCard(
      <PluginCardRenderer
        card={card}
        onExecuteAction={(pluginId, actionId) => {
          executed.push({ pluginId, actionId });
        }}
      />,
    );
    try {
      expect(
        h.container.querySelector("[data-plugin-ui-card='vernier.metrics']"),
      ).not.toBeNull();
      expect(h.container.textContent).toContain("Latency Summary");
      expect(h.container.textContent).toContain("Compared to main");
      expect(
        h.container.querySelector("[data-plugin-block='key_value']")
          ?.textContent,
      ).toContain("14.2 ms");
      expect(
        h.container.querySelector("[data-plugin-badge-tone='warn']")
          ?.textContent,
      ).toBe("Warning");
      expect(
        h.container.querySelector("[data-plugin-block='text']")?.textContent,
      ).toContain("Second line");

      const img = h.container.querySelector("img") as HTMLImageElement | null;
      expect(img).not.toBeNull();
      expect(img?.getAttribute("src")).toBe("/files/metrics/hist.webp");
      expect(img?.getAttribute("alt")).toBe("Latency histogram");
      expect(img?.getAttribute("loading")).toBe("lazy");

      const btn = h.container.querySelector(
        "[data-plugin-action-button='metrics.refresh']",
      ) as HTMLButtonElement | null;
      expect(btn).not.toBeNull();
      await React.act(async () => {
        btn?.click();
      });
      expect(executed).toEqual([
        { pluginId: "vernier.metrics", actionId: "metrics.refresh" },
      ]);
    } finally {
      await h.unmount();
    }
  });

  it("renders HTML/XSS payloads strictly as escaped literal text with zero script or onerror execution", async () => {
    const xssPayload =
      "<img src=x onerror=alert(1)><script>window.__xss=1</script>";
    const card: PluginUICard = {
      plugin_id: "vernier.untrusted",
      surface: "stream",
      title: xssPayload,
      subtitle: xssPayload,
      blocks: [
        { type: "key_value", label: xssPayload, value: xssPayload },
        { type: "badge", value: xssPayload, tone: "danger" },
        { type: "text", value: xssPayload },
        { type: "action_button", label: xssPayload, action_id: "safe.act" },
      ],
    };

    const h = await mountCard(<PluginCardRenderer card={card} />);
    try {
      expect(h.container.querySelector("script")).toBeNull();
      expect(h.container.querySelector("iframe")).toBeNull();
      expect(h.container.querySelector("img")).toBeNull();
      expect(h.container.querySelector("[onerror]")).toBeNull();
      expect(
        (h.dom.window as unknown as { __xss?: unknown }).__xss,
      ).toBeUndefined();
      expect(h.container.textContent).toContain(xssPayload);
    } finally {
      await h.unmount();
    }
  });

  it("requires inline two-step confirmation when confirm_required is true", async () => {
    const executed: Array<{ pluginId: string; actionId: string }> = [];
    const card: PluginUICard = {
      plugin_id: "vernier.jira",
      surface: "entity",
      title: "Jira Issue",
      blocks: [
        {
          type: "action_button",
          label: "Опубликовать комментарий",
          action_id: "jira.publish",
          confirm_required: true,
        },
      ],
    };

    const h = await mountCard(
      <PluginCardRenderer
        card={card}
        onExecuteAction={(pluginId, actionId) => {
          executed.push({ pluginId, actionId });
        }}
      />,
    );
    try {
      const actionBtn = h.container.querySelector(
        "[data-plugin-action-button='jira.publish']",
      ) as HTMLButtonElement | null;
      expect(actionBtn).not.toBeNull();

      // First click opens inline confirmation and does NOT execute action.
      await React.act(async () => {
        actionBtn?.click();
      });
      expect(executed).toEqual([]);

      const confirmBtn = h.container.querySelector(
        "[data-plugin-action-confirm='jira.publish']",
      ) as HTMLButtonElement | null;
      const cancelBtn = h.container.querySelector(
        "[data-plugin-action-cancel='jira.publish']",
      ) as HTMLButtonElement | null;
      expect(confirmBtn?.textContent).toBe(t("plugins.actions.confirm"));
      expect(cancelBtn?.textContent).toBe(t("plugins.actions.cancel"));

      // Cancel dismisses confirmation without executing.
      await React.act(async () => {
        cancelBtn?.click();
      });
      expect(executed).toEqual([]);
      expect(
        h.container.querySelector(
          "[data-plugin-action-confirm='jira.publish']",
        ),
      ).toBeNull();

      // Re-open and confirm executes once.
      const reopenBtn = h.container.querySelector(
        "[data-plugin-action-button='jira.publish']",
      ) as HTMLButtonElement | null;
      await React.act(async () => {
        reopenBtn?.click();
      });
      const confirmBtn2 = h.container.querySelector(
        "[data-plugin-action-confirm='jira.publish']",
      ) as HTMLButtonElement | null;
      await React.act(async () => {
        confirmBtn2?.click();
      });
      expect(executed).toEqual([
        { pluginId: "vernier.jira", actionId: "jira.publish" },
      ]);
      expect(
        h.container.querySelector(
          "[data-plugin-action-confirm='jira.publish']",
        ),
      ).toBeNull();
    } finally {
      await h.unmount();
    }
  });
});
