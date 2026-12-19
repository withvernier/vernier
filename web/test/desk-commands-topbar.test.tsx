import { afterEach, describe, expect, it } from "bun:test";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import * as React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { DeskCommands } from "@/app/desk-commands";
import { TooltipProvider } from "@/components/ui/tooltip";
import { getLocale, setLocale, t } from "@/lib/i18n";

const INITIAL_LOCALE = getLocale();

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

describe("DeskCommands topbar hygiene", () => {
  it("omits the duplicate new-task button in Russian and English while keeping navigation controls", () => {
    for (const locale of ["ru", "en"] as const) {
      setLocale(locale, { persist: false, notifyBridge: false });
      const qc = new QueryClient();
      const html = renderToStaticMarkup(
        React.createElement(
          QueryClientProvider,
          { client: qc },
          React.createElement(
            TooltipProvider,
            null,
            React.createElement(DeskCommands, {
              activeOverlay: null,
              toggleOverlay: () => {},
              openOverlay: () => {},
              activeRunsCount: 0,
              dark: false,
              notifyEnabled: false,
              toggleNotifications: async () => {},
              setShortcutsOpen: () => {},
            }),
          ),
        ),
      );

      expect(html).not.toContain(`aria-label="${t("header.newTask")}"`);
      expect(html).not.toContain(t("header.newTaskShort"));
      expect(html).toContain('data-desk-chat-trigger="true"');
      expect(html).toContain('data-onboarding-trigger="true"');
    }
  });
});
