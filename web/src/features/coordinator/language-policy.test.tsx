import { afterEach, describe, expect, it } from "bun:test";
import { renderToStaticMarkup } from "react-dom/server";
import { postCoordinatorChiefWake } from "@/api/generated/desk";
import { deskFetch } from "@/api/mutator";
import { applyExternalLocale, getLocale, setLocale, withCoordinatorRequestLocale } from "@/lib/i18n";
import { overrideGlobals } from "../../../test/with-window";
import { SettingsLanguagesSection } from "./chat-settings-drawer";
import { loadCoordinatorLanguagePolicy } from "./global-settings-dialog";

const initialLocale = getLocale();
const localeOptions = { persist: false, notifyBridge: false };

afterEach(() => {
  setLocale(initialLocale, localeOptions);
});

describe("Coordinator language policy", () => {
  it("uses the current interface language for Chief requests and preserves explicit headers", async () => {
    const calls: Array<{ url: string; language: string | null }> = [];
    const fetchRequest = (async (input, init) => {
      calls.push({ url: String(input), language: new Headers(init?.headers).get("Accept-Language") });
      return Response.json({});
    }) as typeof fetch;
    const restore = overrideGlobals({
      fetch: withCoordinatorRequestLocale(fetchRequest, "https://desk.example/"),
    });

    try {
      setLocale("en", localeOptions);
      await postCoordinatorChiefWake({ instruction: "Summarize the queue" });
      applyExternalLocale("pt_BR");
      await postCoordinatorChiefWake({ instruction: "Resuma a fila" }, { baseURL: "https://desk.example/p/demo" });
      await postCoordinatorChiefWake({ instruction: "Résume la file" }, { headers: { "Accept-Language": "fr" } });
      await deskFetch("/api/state");
      await deskFetch("/api/state", { baseURL: "https://desk.example/p/demo" });
      await fetch("/api/coordinator/unrelated");
      await deskFetch("/api-status");

      expect(calls).toEqual([
        { url: "/api/coordinator/chief/wake", language: "en" },
        { url: "https://desk.example/p/demo/api/coordinator/chief/wake", language: "pt-BR" },
        { url: "/api/coordinator/chief/wake", language: "fr" },
        { url: "/api/state", language: "pt-BR" },
        { url: "https://desk.example/p/demo/api/state", language: "pt-BR" },
        { url: "/api/coordinator/unrelated", language: null },
        { url: "/api-status", language: null },
      ]);
    } finally {
      restore();
    }
  });

  it("shows the repository documentation language and follows the interface for communication", async () => {
    const restore = overrideGlobals({
      fetch: (async (input) => {
        expect(String(input)).toBe("/api/git/file?path=.vernier%2Fpolicy.yaml");
        return Response.json({
          path: ".vernier/policy.yaml",
          head: "1".repeat(40),
          text: 'languages:\n  document: "es-MX" # Project documentation\n  enforce: warn\n',
        });
      }) as typeof fetch,
    });
    try {
      const policy = await loadCoordinatorLanguagePolicy();
      expect(policy).toEqual({ document_language: "es", communication_language: null });
      setLocale("en", localeOptions);
      const english = renderToStaticMarkup(<SettingsLanguagesSection policy={policy} />);
      expect(english).toContain("Communication language");
      expect(english).toContain('data-language="communication">English');
      expect(english).toContain('data-language="document">Español');
      setLocale("ru", localeOptions);
      const russian = renderToStaticMarkup(<SettingsLanguagesSection policy={policy} />);
      expect(russian).toContain("Язык ответов");
      expect(russian).toContain('data-language="communication">Русский');
      expect(russian).toContain('data-language="document">Español');
    } finally {
      restore();
    }
  });

  it("honors an explicit communication override with a separate documentation value", async () => {
    const restore = overrideGlobals({
      fetch: (async () => Response.json({
        path: ".vernier/policy.yaml",
        head: "1".repeat(40),
        text: "languages: {document: en, communication: jp_JP.UTF-8}",
      })) as typeof fetch,
    });
    try {
      const policy = await loadCoordinatorLanguagePolicy();
      setLocale("ru", localeOptions);
      const html = renderToStaticMarkup(<SettingsLanguagesSection policy={policy} />);
      expect(html).toContain('data-language="communication">日本語');
      expect(html).toContain('data-language="document">English');
      expect(html).toContain("(.vernier/policy.yaml)");
    } finally {
      restore();
    }
  });

  it("uses the repository convention when the policy file is absent", async () => {
    const restore = overrideGlobals({
      fetch: (async () => Response.json({}, { status: 404 })) as typeof fetch,
    });
    try {
      const policy = await loadCoordinatorLanguagePolicy();
      setLocale("en", localeOptions);
      const html = renderToStaticMarkup(<SettingsLanguagesSection policy={policy} />);
      expect(html).toContain('data-language="communication">English');
      expect(html).toContain('data-language="document">Repository convention');
    } finally {
      restore();
    }
  });
});
