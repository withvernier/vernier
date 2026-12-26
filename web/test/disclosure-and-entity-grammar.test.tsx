import { afterEach, describe, expect, it } from "bun:test";
import { ShieldCheck } from "lucide-react";
import * as React from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import type { ClaimView } from "@/api/generated/model";
import { DisclosureSection } from "@/components/ui/disclosure-section";
import { EntityClaims } from "@/features/desk/sheets/entity-claims";
import { EntityConversation } from "@/features/desk/sheets/entity-conversation";
import { EntityGitImpact } from "@/features/desk/sheets/entity-git-impact";
import { EntityProvenanceFooter } from "@/features/desk/sheets/entity-provenance-footer";
import {
  PlanAffectedScope,
  PlanCriteria,
  PlanHistory,
} from "@/features/desk/sheets/plan-sheet-sections";
import {
  ReviewArtifactsPanel,
  type ReviewArtifact,
} from "@/features/desk/sheets/review-artifacts-panel";
import { RunPassportStrip } from "@/features/desk/sheets/run-passport-strip";
import { getLocale, setLocale, SUPPORTED_LOCALES, t } from "@/lib/i18n";
import type { StreamEntity } from "@/lib/stream-items";
import { overrideGlobals } from "./with-window";

const INITIAL_LOCALE = getLocale();
const noop = () => {};

afterEach(() => {
  setLocale(INITIAL_LOCALE, { persist: false, notifyBridge: false });
});

interface FakeNode {
  nodeType: number;
  nodeName: string;
  tagName: string;
  ownerDocument: Record<string, unknown>;
  parentNode: FakeNode | null;
  childNodes: FakeNode[];
  children: FakeNode[];
  readonly firstChild: FakeNode | null;
  readonly lastChild: FakeNode | null;
  readonly nextSibling: FakeNode | null;
  nodeValue: string | null;
  textContent: string;
  style: Record<string, string>;
  setAttribute: (n: string, v: string) => void;
  removeAttribute: (n: string) => void;
  getAttribute: (n: string) => string | null;
  addEventListener: (t: string, fn: (e: unknown) => void) => void;
  removeEventListener: (t: string, fn: (e: unknown) => void) => void;
  dispatchEvent: (ev: Record<string, unknown>) => boolean;
  appendChild: (c: FakeNode) => FakeNode;
  insertBefore: (c: FakeNode, b: FakeNode | null) => FakeNode;
  removeChild: (c: FakeNode) => FakeNode;
  querySelectorAll: (selector: string) => FakeNode[];
  querySelector: (selector: string) => FakeNode | null;
}

function makeFakeNode(doc: Record<string, unknown>, nodeType: number, nodeName: string): FakeNode {
  const children: FakeNode[] = [];
  const attrs = new Map<string, string>();
  const listeners = new Map<string, Set<(e: unknown) => void>>();

  const node: FakeNode = {
    nodeType,
    nodeName,
    tagName: nodeName,
    ownerDocument: doc,
    parentNode: null,
    childNodes: children,
    nodeValue: null,
    style: {},
    get children() { return children.filter((c) => c.nodeType === 1); },
    get firstChild() { return children[0] ?? null; },
    get lastChild() { return children[children.length - 1] ?? null; },
    get nextSibling() {
      const siblings = node.parentNode?.childNodes;
      const idx = siblings ? siblings.indexOf(node) : -1;
      return idx >= 0 ? (siblings?.[idx + 1] ?? null) : null;
    },
    get textContent(): string {
      if (nodeType === 3) return node.nodeValue ?? "";
      return children.map((c) => c.textContent).join("");
    },
    set textContent(val: string) {
      children.length = 0;
      if (val) {
        const txt = makeFakeNode(doc, 3, "#text");
        txt.nodeValue = val;
        txt.parentNode = node;
        children.push(txt);
      }
    },
    appendChild(child) { child.parentNode = node; children.push(child); return child; },
    insertBefore(child, before) {
      child.parentNode = node;
      const idx = before ? children.indexOf(before) : -1;
      if (idx >= 0) children.splice(idx, 0, child);
      else children.push(child);
      return child;
    },
    removeChild(child) {
      const idx = children.indexOf(child);
      if (idx >= 0) children.splice(idx, 1);
      child.parentNode = null;
      return child;
    },
    setAttribute(n, v) { attrs.set(n, String(v)); },
    removeAttribute(n) { attrs.delete(n); },
    getAttribute(n) { return attrs.get(n) ?? null; },
    addEventListener(type, fn) {
      let set = listeners.get(type);
      if (!set) { set = new Set(); listeners.set(type, set); }
      set.add(fn);
    },
    removeEventListener(type, fn) { listeners.get(type)?.delete(fn); },
    dispatchEvent(ev) {
      const type = String(ev.type ?? "");
      ev.target = node;
      let cur: FakeNode | null = node;
      while (cur) {
        ev.currentTarget = cur;
        const set = (cur as unknown as { _listeners?: Map<string, Set<(e: unknown) => void>> })._listeners?.get(type);
        if (set) for (const fn of [...set]) fn(ev);
        if (!ev.bubbles) break;
        cur = cur.parentNode;
      }
      return true;
    },
    querySelectorAll(selector) {
      const match = /^\[([^=\]]+)(?:="([^"]*)")?\]$/.exec(selector);
      if (!match) return [];
      const [, attrName, attrVal] = match;
      const out: FakeNode[] = [];
      const visit = (n: FakeNode) => {
        for (const c of n.children) {
          const got = c.getAttribute(attrName);
          if (got !== null && (attrVal === undefined || got === attrVal)) out.push(c);
          visit(c);
        }
      };
      visit(node);
      return out;
    },
    querySelector(selector) { return node.querySelectorAll(selector)[0] ?? null; },
  };
  (node as unknown as { _listeners: Map<string, Set<(e: unknown) => void>> })._listeners = listeners;
  return node;
}

function clickNode(node: FakeNode) {
  node.dispatchEvent({
    type: "click",
    bubbles: true,
    cancelable: true,
    defaultPrevented: false,
    preventDefault() { this.defaultPrevented = true; },
    stopPropagation() {},
  });
}

function createInteractiveDom() {
  const doc: Record<string, unknown> = { nodeType: 9, nodeName: "#document", activeElement: null, defaultView: null };
  const FakeHTMLElement = class HTMLElement {};
  const FakeSVGElement = class SVGElement {};
  const win = {
    document: doc,
    navigator: { userAgent: "bun-test", onLine: true },
    HTMLElement: FakeHTMLElement,
    HTMLIFrameElement: class HTMLIFrameElement {},
    SVGElement: FakeSVGElement,
    Element: Object,
    Node: Object,
    Event,
    MouseEvent: Event,
    addEventListener: noop,
    removeEventListener: noop,
  };
  Object.assign(doc, {
    defaultView: win,
    documentElement: makeFakeNode(doc, 1, "HTML"),
    body: makeFakeNode(doc, 1, "BODY"),
    createElement: (tag: string) => makeFakeNode(doc, 1, tag.toUpperCase()),
    createElementNS: (_ns: string, tag: string) => makeFakeNode(doc, 1, tag.toUpperCase()),
    createTextNode: (text: string) => {
      const n = makeFakeNode(doc, 3, "#text");
      n.nodeValue = text;
      return n;
    },
    createComment: (text: string) => {
      const n = makeFakeNode(doc, 8, "#comment");
      n.nodeValue = text;
      return n;
    },
    addEventListener: noop,
    removeEventListener: noop,
  });
  const container = makeFakeNode(doc, 1, "DIV");
  (doc.body as FakeNode).appendChild(container);
  const restore = overrideGlobals({
    window: win,
    document: doc,
    HTMLElement: FakeHTMLElement,
    SVGElement: FakeSVGElement,
    IS_REACT_ACT_ENVIRONMENT: true,
  });
  return { container, cleanup: restore };
}

function makeEntity(overrides: Partial<StreamEntity> = {}): StreamEntity {
  return {
    id: "VRN-576", code: "VRN-576", number: 576, title: "Unified grammar",
    kind: "review", level: "L2", risk: "low", riskReason: "", origin: "internal",
    isPending: true, state: "review", unread: false, time: "12:00", author: "Agent",
    summary: "", branch: "feat/vrn-576-r1", parentTaskId: null, paths: [], unblocks: [],
    openspecFiles: [], parts: [], runs: [], inputChecks: [], history: [], letters: [],
    timeline: [], markdownBody: "", hasConversation: true, hasDiff: true, ...overrides,
  };
}

function makeArtifact(overrides: Partial<ReviewArtifact> = {}): ReviewArtifact {
  return {
    id: 1, request_id: 900, run_id: 774, task_key: "VRN-576", part_key: "R1",
    tree_sha: "aaaa1111bbbb2222cccc3333dddd4444eeee5555", kind: "command_log",
    provenance: "harness_captured", caption: "evaluate PASS: cd web && bun test",
    group_key: "", variant: "", media_type: "text/plain", size_bytes: 512,
    blob_sha256: "abc123", content_url: "/api/review-artifacts/1/content",
    created_at: "2026-12-19T02:00:00Z", ...overrides,
  };
}

describe("DisclosureSection unified single-border grammar", () => {
  it("renders a single outer border with divide-y body and toggles cleanly on click", async () => {
    const dom = createInteractiveDom();
    const root = createRoot(dom.container as unknown as Element);
    let actionClicks = 0;

    try {
      await React.act(async () => {
        root.render(
          <DisclosureSection
            testId="demo-disclosure"
            icon={<ShieldCheck className="size-3.5" />}
            title="Unified Group"
            count={2}
            meta="2/2 OK"
            collapsedSummary="2 items hidden"
            headerActions={
              <button
                type="button"
                data-header-action="true"
                onClick={() => { actionClicks += 1; }}
              >
                Action
              </button>
            }
          >
            <div data-row="1">Row 1</div>
            <div data-row="2">Row 2</div>
          </DisclosureSection>,
        );
      });

      const section = dom.container.querySelector('[data-testid="demo-disclosure"]')!;
      expect(section.getAttribute("data-disclosure-section")).toBe("true");
      expect(section.getAttribute("data-disclosure-open")).toBe("true");
      expect(section.getAttribute("class")).toContain("rounded-xl border");

      const body = dom.container.querySelector('[data-disclosure-body="true"]')!;
      expect(body.getAttribute("class")).toContain("divide-y divide-border-subtle");

      // Clicking header action does not toggle the disclosure section.
      const actionBtn = dom.container.querySelector('[data-header-action="true"]')!;
      await React.act(async () => {
        clickNode(actionBtn);
      });
      expect(actionClicks).toBe(1);
      expect(section.getAttribute("data-disclosure-open")).toBe("true");

      // Clicking the toggle button collapses the section and shows collapsedSummary.
      const toggleBtn = dom.container.querySelector('[aria-expanded="true"]')!;
      await React.act(async () => {
        clickNode(toggleBtn);
      });
      expect(section.getAttribute("data-disclosure-open")).toBe("false");
      expect(toggleBtn.getAttribute("aria-expanded")).toBe("false");
      expect(section.textContent).toContain("(2 items hidden)");

      await React.act(async () => { root.unmount(); });
    } finally {
      dom.cleanup();
    }
  });

  it("aligns hairline DisclosureSection header and RunPassportStrip on identical min-h-[42px] px-3.5 py-2", () => {
    const hairlineHtml = renderToStaticMarkup(
      <DisclosureSection variant="hairline" title="План" defaultOpen={false}>
        <div>Body</div>
      </DisclosureSection>,
    );
    const passportHtml = renderToStaticMarkup(
      <RunPassportStrip factSheet={{ base_sha: "1111111", head_sha: "2222222" }} />,
    );

    const hairlineHeaderMatch = /<div class="([^"]*min-h-\[42px\][^"]*)"/.exec(hairlineHtml);
    expect(hairlineHeaderMatch).not.toBeNull();
    const hairlineClasses = hairlineHeaderMatch![1].split(/\s+/);
    const passportMatch = /data-run-passport-strip="true"[^>]*class="([^"]+)"/.exec(passportHtml);
    expect(passportMatch).not.toBeNull();
    const passportClasses = passportMatch![1].split(/\s+/);

    for (const token of ["min-h-[42px]", "px-3.5", "py-2"]) {
      expect(hairlineClasses).toContain(token);
      expect(passportClasses).toContain(token);
    }
  });
});

describe("EntitySheet unified sections enforce no card-in-card", () => {
  it("renders ReviewArtifactsPanel inside DisclosureSection with flat divide-y rows (no nested card borders)", () => {
    const failedOld = makeArtifact({
      id: 10, caption: "evaluate FAIL: bun test", created_at: "2026-12-19T01:00:00Z",
    });
    const passedNew = makeArtifact({
      id: 11, caption: "evaluate PASS: bun test", created_at: "2026-12-19T02:00:00Z",
    });
    const shot = makeArtifact({
      id: 12, kind: "screenshot", caption: "Desk preview", media_type: "image/png",
      content_url: "/api/review-artifacts/12/content",
    });

    const html = renderToStaticMarkup(
      <ReviewArtifactsPanel
        requestId={900}
        expectedTreeSha={passedNew.tree_sha}
        initialArtifacts={[shot, failedOld, passedNew]}
        defaultSupersededExpanded
      />,
    );

    expect(html).toContain('data-disclosure-section="true"');
    expect(html).toContain('data-review-artifacts="900"');
    expect(html).toContain('data-artifact-logs="true" class="divide-y divide-border-subtle"');
    // Flat rows inside DisclosureSection: no nested bordered card wrappers on artifact rows or superseded group.
    expect(html).toMatch(/data-artifact-card="11"[^>]*class="bg-surface"/);
    expect(html).toMatch(/data-artifact-card="12"[^>]*class="group space-y-1\.5"/);
    expect(html).toMatch(/data-artifact-superseded-group="true"[^>]*class="bg-surface-subtle\/20"/);
    expect(html).not.toContain('data-artifact-card="11" data-artifact-kind="command_log" class="rounded-lg border');
  });

  it("unifies EntityProvenanceFooter, EntityClaims, EntityConversation, and EntityGitImpact onto DisclosureSection", () => {
    const entity = makeEntity({
      history: [{ id: 1, key: "R1", decision: "approve", at: "12:00", reason: "Good" }],
      oobCommit: {
        id: 5, repo: "vernier", commitSha: "a".repeat(40), branch: "main", author: "dev",
        committedAt: "2026-12-19T00:00:00Z", subject: "direct", status: "open",
        detectedAt: "2026-12-19T00:01:00Z",
        files: ["web/a.ts", "web/b.ts", "web/c.ts"],
        affectedC4: ["desk"], affectedSpecs: ["ui"], affectedAdrs: ["ADR-0025"],
        activeTaskOverlaps: [{ taskKey: "VRN-577", overlappingPaths: ["web/a.ts"] }],
        reflexionOk: true,
      },
    });

    const provenanceHtml = renderToStaticMarkup(<EntityProvenanceFooter entity={entity} />);
    expect(provenanceHtml).toContain('data-entity-provenance="VRN-576"');
    expect(provenanceHtml).toContain('data-disclosure-section="true"');
    expect(provenanceHtml).toContain(">История<");

    const claim: ClaimView = {
      id: "c1", statement: "Single outer border only", claim_state: "verified",
      confidentiality: "public", created_at: "", evidence: [], integrity: "trusted",
      scope: null, source_locator: null,
    };
    const claimsHtml = renderToStaticMarkup(
      <EntityClaims
        onAttestClaim={noop}
        attestingClaimId={null}
        taskClaims={[claim]}
        visibleClaims={[claim]}
        hiddenClaimsCount={0}
        handleClaimAttest={async () => {}}
        restoreHiddenClaims={noop}
      />,
    );
    expect(claimsHtml).toContain('data-epistemic-strip="true"');
    expect(claimsHtml).toContain('data-disclosure-section="true"');
    expect(claimsHtml).toMatch(/data-claim-id="c1"[^>]*class="flex flex-wrap items-center justify-between gap-2 py-2\.5/);

    const kid = makeEntity({ id: "VRN-577", code: "VRN-577", title: "Child task" });
    const convHtml = renderToStaticMarkup(
      <EntityConversation
        entity={entity}
        remarks={[{ id: "rm-1", source: "text", anchor: "quote", note: "fix spacing" }]}
        replyTargetId={null}
        onOpenRelatedTask={noop}
        onSelectReplyTarget={noop}
        onQuoteToReply={noop}
        onUpdateRemark={noop}
        onDeleteRemark={noop}
        onPromoteRemarkToSpec={noop}
        onAnswerQuestion={noop}
        onDecideCritical={noop}
        onOpenReturnDialog={noop}
        progress={{ done: 0, total: 1, percent: 0 }}
        handleVerifyMessage={noop}
        handleUseMessageInPlan={noop}
        handleDisputeMessage={noop}
        parentEntity={undefined}
        childEntities={[kid]}
      />,
    );
    expect(convHtml).toContain('data-remarks-draft="true"');
    expect(convHtml).toContain('data-subtasks-section="true"');
    expect(convHtml).toMatch(/data-remark-row="rm-1" class="px-3\.5 py-2\.5/);
    expect(convHtml).toMatch(/data-subtask-row="VRN-577"[^>]*class="flex w-full items-center justify-between gap-2\.5 py-2/);

    const gitHtml = renderToStaticMarkup(
      <EntityGitImpact
        entity={entity}
        onOpenRelatedTask={noop}
        oobFilesExpanded={false}
        setOobFilesExpanded={noop}
        driftChecking={false}
        driftResult={null}
        driftError={null}
        handleCheckOobDrift={async () => {}}
        openDocLink={noop}
        openC4Link={noop}
      />,
    );
    expect(gitHtml).toContain('data-oob-impact-card="true"');
    expect(gitHtml).toContain('data-disclosure-section="true"');
    expect(gitHtml).toContain('data-oob-files="true" class="divide-y divide-border-subtle/70"');
    expect(gitHtml).toContain('data-oob-file-row="web/a.ts"');
    expect(gitHtml).toContain('data-oob-overlaps="true" class="bg-warning-bg/25"');
  });
});

describe("PlanSheet unified sections and 4-ADR cap in ЗАТРАГИВАЕТ", () => {
  it("renders PlanCriteria and PlanHistory onto DisclosureSection with flat divide-y rows", () => {
    const entity = makeEntity({
      parts: [
        { key: "R1", text: "Part one", body: "Detail note", state: "accepted", paths: ["web/a.ts"], requiredChecks: ["bun test"] },
        { key: "R2", text: "Part two", state: "open", paths: [], requiredChecks: [] },
      ],
      history: [
        { id: 10, key: "R1", decision: "approve", at: "12:00", reason: "Clean", commitSha: "b".repeat(40) },
      ],
    });

    const criteriaHtml = renderToStaticMarkup(
      <PlanCriteria entity={entity} progress={{ done: 1, total: 2, percent: 50 }} />,
    );
    expect(criteriaHtml).toContain('data-plan-criteria="true"');
    expect(criteriaHtml).toContain('data-disclosure-section="true"');
    expect(criteriaHtml).toContain('data-plan-criterion="R1"');
    expect(criteriaHtml).not.toContain("coss-panel");

    const historyHtml = renderToStaticMarkup(
      <PlanHistory entity={entity} onOpenDiffSheet={noop} />,
    );
    expect(historyHtml).toContain('data-plan-history="true"');
    expect(historyHtml).toContain('data-disclosure-section="true"');
    expect(historyHtml).toContain('data-plan-history-row="10"');
    expect(historyHtml).toContain('data-history-diff-btn="R1"');
  });

  it("caps ЗАТРАГИВАЕТ ADR chips to first 4 with an expandable +N ADR toggle while keeping C4 and OpenSpec visible", async () => {
    setLocale("ru", { persist: false, notifyBridge: false });
    const adrs = Array.from({ length: 10 }, (_, idx) => ({
      code: `ADR-${String(idx + 1).padStart(4, "0")}`,
      title: `Decision ${idx + 1}`,
      docQuery: `ADR-${String(idx + 1).padStart(4, "0")}`,
    }));
    const affectedContext = {
      c4: [{ id: "desk", label: "Desk UI" }],
      specs: [{ slug: "desk-ui", title: "Desk UI Spec", docQuery: "openspec/specs/desk-ui/spec.md" }],
      adrs,
    };

    // 4 or fewer ADRs render without toggle button.
    const smallHtml = renderToStaticMarkup(
      <PlanAffectedScope
        affectedContext={{ ...affectedContext, adrs: adrs.slice(0, 4) }}
        openSpecC4={noop}
        openSpecDoc={noop}
      />,
    );
    expect(smallHtml).toContain('data-affected-adr="ADR-0004"');
    expect(smallHtml).not.toContain("data-affected-adr-toggle");

    // 10 ADRs cap to first 4 + expandable +6 ADR chip.
    const dom = createInteractiveDom();
    const root = createRoot(dom.container as unknown as Element);
    try {
      await React.act(async () => {
        root.render(
          <PlanAffectedScope
            affectedContext={affectedContext}
            openSpecC4={noop}
            openSpecDoc={noop}
          />,
        );
      });

      expect(dom.container.querySelector('[data-affected-c4="desk"]')).not.toBeNull();
      expect(dom.container.querySelector('[data-affected-spec="desk-ui"]')).not.toBeNull();
      expect(dom.container.querySelectorAll("[data-affected-adr]").length).toBe(4);
      expect(dom.container.querySelector('[data-affected-adr="ADR-0004"]')).not.toBeNull();
      expect(dom.container.querySelector('[data-affected-adr="ADR-0005"]')).toBeNull();

      const toggle = dom.container.querySelector('[data-affected-adr-toggle="true"]')!;
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      expect(toggle.textContent).toBe("+6 ADR");

      // Expand to all 10 ADRs inline.
      await React.act(async () => {
        clickNode(toggle);
      });
      expect(dom.container.querySelectorAll("[data-affected-adr]").length).toBe(10);
      expect(dom.container.querySelector('[data-affected-adr="ADR-0010"]')).not.toBeNull();
      expect(toggle.getAttribute("aria-expanded")).toBe("true");
      expect(toggle.textContent).toBe("Свернуть ADR");

      // Collapse back to 4 ADRs.
      await React.act(async () => {
        clickNode(toggle);
      });
      expect(dom.container.querySelectorAll("[data-affected-adr]").length).toBe(4);
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      expect(toggle.textContent).toBe("+6 ADR");

      await React.act(async () => { root.unmount(); });
    } finally {
      dom.cleanup();
    }

    // Verify localized strings exist across all 9 locales.
    for (const loc of SUPPORTED_LOCALES) {
      expect(t("sheet.affectedAdrMore", { count: 6 }, loc.code)).toContain("6");
      expect(t("sheet.affectedAdrCollapse", undefined, loc.code).trim().length).toBeGreaterThan(0);
    }
  });
});
