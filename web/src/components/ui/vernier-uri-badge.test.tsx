import { afterEach, beforeEach, describe, expect, it } from "bun:test";
import { JSDOM } from "jsdom";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { getLocale, setLocale } from "@/lib/i18n";
import {
  parseVernierAction,
  parseVernierUri,
  type ResourceRef,
} from "@/lib/vernier-uri";
import { overrideGlobals } from "../../../test/with-window";
import { VernierURIBadge } from "./vernier-uri-badge";

const instanceId = "AAAAAAAA-1111-4111-8111-111111111111";
const projectId = "BBBBBBBB-2222-4222-8222-222222222222";
const repositoryId = "CCCCCCCC-3333-4333-8333-333333333333";
const scope =
  "vernier://s-aaaaaaaa-1111-4111-8111-111111111111/id/bbbbbbbb-2222-4222-8222-222222222222/-/";
const file: ResourceRef = {
  instance_id: instanceId,
  project_id: projectId,
  repository_id: repositoryId,
  kind: "file",
  object_id: { path: ["docs", "тема 1.md"] },
  revision: { kind: "git_ref", value: "refs/heads/main" },
};
const fileUri = `${scope}repos/cccccccc-3333-4333-8333-333333333333/files/docs/%D1%82%D0%B5%D0%BC%D0%B0%201.md?ref=refs/heads/main`;
const result: ResourceRef = {
  channel_id: "726bd2aa5ae7017bd0ad69d09e783167",
  kind: "published_result",
  object_id: { key: "QA-17" },
  revision: { kind: "result_revision", number: 3 },
};
const resultUri =
  "vernier://c-726bd2aa5ae7017bd0ad69d09e783167/-/results/QA-17/revisions/3";

describe("VernierURIBadge", () => {
  let dom: JSDOM;
  let container: HTMLElement;
  let root: Root;
  let restoreGlobals: () => void;
  let initialLocale: ReturnType<typeof getLocale>;
  const clipboardWrites: string[] = [];

  beforeEach(() => {
    dom = new JSDOM("<div id='root'></div>", { url: "http://localhost" });
    clipboardWrites.length = 0;
    restoreGlobals = overrideGlobals({
      window: dom.window,
      document: dom.window.document,
      navigator: {
        clipboard: {
          async writeText(text: string) {
            clipboardWrites.push(text);
          },
        },
      },
      IS_REACT_ACT_ENVIRONMENT: true,
    });
    initialLocale = getLocale();
    setLocale("en", { persist: false, notifyBridge: false });
    container = document.getElementById("root")!;
    root = createRoot(container);
  });

  afterEach(async () => {
    await act(async () => root.unmount());
    setLocale(initialLocale, { persist: false, notifyBridge: false });
    restoreGlobals();
    dom.window.close();
  });

  it("displays the canonical file URI and opens it through the ADR-0057 action", async () => {
    await act(async () => root.render(<VernierURIBadge resource={file} />));

    const link = container.querySelector("a")!;
    expect(link.textContent).toBe(fileUri);
    expect(link.title).toBe(fileUri);
    expect(parseVernierAction(link.href)).toEqual({
      kind: "open",
      target: parseVernierUri(fileUri),
    });
  });

  it("copies the public result URI including its revision and announces success", async () => {
    await act(async () => root.render(<VernierURIBadge resource={result} />));

    const copy = container.querySelector("button")!;
    expect(copy.getAttribute("aria-label")).toBe("Copy URI");
    await act(async () => copy.click());

    expect(clipboardWrites).toEqual([resultUri]);
    expect(container.querySelector('[role="status"]')?.textContent).toBe(
      "URI copied",
    );
  });

  it("hands ordinary link activation to the host with the current canonical URI", async () => {
    const opened: string[] = [];
    const onOpen = (uri: string) => opened.push(uri);
    await act(async () =>
      root.render(<VernierURIBadge resource={file} onOpen={onOpen} />),
    );
    await act(async () =>
      root.render(<VernierURIBadge resource={result} onOpen={onOpen} />),
    );

    const event = new dom.window.MouseEvent("click", {
      bubbles: true,
      cancelable: true,
    });
    container.querySelector("a")!.dispatchEvent(event);

    expect(event.defaultPrevented).toBe(true);
    expect(opened).toEqual([resultUri]);
    expect(clipboardWrites).toEqual([]);
  });

  it("omits the badge when the address has no stable project ID", async () => {
    await act(async () =>
      root.render(
        <VernierURIBadge resource={{ ...file, project_id: undefined }} />,
      ),
    );

    expect(container.textContent).toBe("");
    expect(container.querySelector("a, button")).toBeNull();
  });
});
