# Working in Sliding Desk

**Sliding Desk** (`http://127.0.0.1:8791/`) is Vernier's local decision cockpit -- built without permanent sidebars or sprawling browser tabs. Instead of losing context across tabs, tasks, diffs, plans, ADRs, and C4 components unfold horizontally from left to right as sliding sheets, while your trail stays visible as numbered vertical spines. The UI ships in **9 locales** (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) verified by an automated 100% key parity gate ([ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)).

For the architectural rationale behind spatial navigation, the bidirectional RealityGraph, calm sheet craft, and the Collision Radar, see [Concepts: Spatial Navigation](../concepts/spatial-navigation.md), [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md), and [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md).

---

## Four Spaces and One Universal Search (`Cmd+K`)

In Vernier v0.4.0, daily work is organized around **four spaces** plus **One Universal Search**, all preserving your open trail of sheets:

| Space | Purpose | How to Open |
| :--- | :--- | :--- |
| **Desk** *(Sliding Desk)* | Horizontal chain of sliding sheets (Stream, Task, Diff, Plan, ADR, C4) with a pinned Anchor, the **Links** rail, and scroll preservation | Default canvas (`H` focuses Stream, `O` opens Exposé) |
| **Coordinator Chat** *(Chat-First)* | Live SSE turn streaming with Stop, embedded collapsible `ChatLiveAgentsDock` (MWIS + `manual_runs` + inline logs + 1-click wave launch), and `ChatSettingsDrawer` ([guide](coordinator.md)) | `M` or `S` |
| **Knowledge** *(OpenSpec, ADR, C4)* | 6 baseline OpenSpec specs, `ADR-0001..ADR-0029` registry, interactive C4 map (`19/19` ADR-mediated components), and context zones | `B` |
| **Graph** *(RealityGraph)* | Live dual-lens graph (**Desk Horizon** <-> **Layer Map** via `V`), ADR coverage quality badge, and HTTP route registry | `G` |
| **Universal Search** *(Spotlight)* | Unified 2-layer search across tasks, docs, code, and commands with 4-factor authority ranking, `# / @ / / / >` prefixes, and 2-column Live Preview | `Cmd+K` / `Ctrl+K` |

> [!TIP]
> On macOS, all spaces are also available in the native **[`Vernier.app`](macos-app.md)** with a unified titlebar, live Menu Bar queue counter, system notifications, and bundled PostgreSQL 17 ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

---

## One Universal Search (`Cmd+K`)

Vernier v0.4.0 eliminates the split between "RAG", "Knowledge Search", and a command palette -- the duplicate **Search** tab has been removed from **Knowledge (`B`)**, and every source lives behind one **`Cmd+K` / `Ctrl+K`**:

- **2-layer engine:** Instant `0 ms` client-side matching across loaded tasks, docs, and commands seamlessly merges with debounced server search (**`POST /api/search/universal`**) powered transparently by embedded PostgreSQL 17 hybrid RAG + local Okapi BM25 fallback ([ADR-0026](../../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)).
- **4-factor authority and adequacy ranking:**
  1. title/code and body relevance;
  2. query-token coverage;
  3. source authority and staleness (exact code/ID > active `accepted` ADRs and `openspec/specs/` > C4 and active tasks > live source code and guides > closed history >> `superseded`/`deprecated` ADRs and archives marked stale);
  4. exact-ID bonus and temporal recency, plus top-10 diversity capping, exclusion of generated/lock/`openapi.json`/locale/`.worktrees` noise, and at most one best snippet per entity.
- **Filters and quick prefixes:** Switch **`All / Tasks / Docs / Code / Commands`** tabs or start typing with a prefix:
  - `#` -- **Tasks** only;
  - `@` -- **Docs** only (ADRs, OpenSpec, C4, guides);
  - `/` -- **Code** only;
  - `>` -- **Commands** only.
- **2-column Live Preview:** On wide screens, a live right-hand preview pane renders the highlighted hit before you open a sheet.
- **Bottom "Ask Chief Coordinator" fallback:** When no static hit answers your question, select **"Ask Chief Coordinator"** to hand the query straight into the Chat-First overlay.

---

## Stream -- the First Sheet on the Desk

The leftmost **Stream** sheet (`H`) splits project activity into three honest lanes so archived noise never crowds out active decisions:

1. **Awaiting Decision** -- only tasks and requests at approval gates **A1-A4** requiring your explicit response (clarifications, plan approval, independent part acceptance, critical **A3** changes, or local **A4** merges).
2. **External Signals** -- incoming `.eml` mail, Jira/messenger messages, and external AI notes in quarantine ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)), plus out-of-band direct commits to the target branch (**`Git · main`**, OOB Git Watcher per [ADR-0017](../../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)). They stay isolated from agent context until triaged.
3. **Recently in main** -- changes whose commits have been cryptographically verified in the target Git branch (`git_proof`).

Stream collision indicators (`vernier-insights/collisions.ts`) report **genuine overlapping file paths** across active tasks and OOB commits -- with zero false `MAIL-*` alarms and no ping-dot clipping at row edges.

Press `/` anywhere on the desk to slide Stream into view and focus its filter input. Press `Space` on a selected row for Quick Look.

### A0-A4 Review and One-Click Merge Workflow

1. Open a `#review-N` link from `vrn agent submit` or pick an item from **Awaiting Decision**.
2. Compare the approved criterion in **Plan** (`P`) with the submitted **Diff** (`D`, `860px` default width). Inspect **Diff -> Files** for the exact commit diff and **Diff -> Scenarios** for automated **A0** evidence (`evaluate`, `test-guard`, `arch check`).
3. Click **Approve** (`A`) to accept the part (**A2**) or **Return** (`R`) with a comment to request rework.
4. When ready, click **Merge to main** (**A4**) in the task footer: the server validates per-task **`updated_rev` and live Git pins** (`merge_rev_check.go`, eliminating spurious global desk `409` conflicts), and the footer displays an explicit merging spinner while the contactless fast-forward or 3-way `git merge-tree` completes.

See the [sandbox walkthrough in Getting Started](getting-started.md#first-end-to-end-result).

### Live External Signals, OOB `Git · main`, and Quarantine Triage

Opening a message from **External Signals** (including a direct `Git · main` commit observed outside `vrn merge`) shows the **"Incoming Message Quarantine"** banner with channel metadata and security audit results. Three triage actions appear directly in the banner:

- **Link to `VRN-N`** via the built-in **Task Picker** (with `suggested_task_id` pre-suggested from mentions and touched files);
- **Create Task** from the email or out-of-band commit;
- **Leave in Quarantine / Dismiss** -- keeps the signal out of agent context.

For **`Git · main`** signals, click **Check Drift** (`POST /api/oob/{id}/check-drift`) to run AST `Reflexion`, check affected C4/OpenSpec/ADR nodes, flag `stale_claims`, and detect overlaps with active tasks. Highlighting any quote opens `SelectionToolbar` with **Verify**, **To Plan**, and **Dispute**.

---

## Calm Card Craft, Trails, and Sheet Spines

Sheet layout follows [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md):

- **Wider default sheets:** Reading sheets (tasks, plans, ADRs, OpenSpec) default to **`760px`** (`max-w-[760px]` reading column), `C4NodeSheet` opens at **`700px`**, and diff sheets open at **`860px`**.
- **Systemic scroll preservation:** Scroll positions across all open sheets and the Links rail stay anchored during live SSE updates, across fold/unfold transitions, and in macOS `WKWebView` (`usePreserveSheetScroll`), never jumping unexpectedly back to the top.
- **Unified single-border groups (No Card-in-Card) and `ScrollFade`:** Nested sections render inside clean single-border `DisclosureSection` groups without noisy card-in-card stacking, and every scrollable list applies theme-agnostic `ScrollFade` masking.
- **Saved trails (`trailsByRoot`) and pinned Anchor:** Open sheet chains persist per entry root (`VRN-N`, `c4:desk`, `adr:ADR-0014`, `signal:msg-42`). Sheet `#1` (**Anchor**) is never evicted when a trail exceeds 6 sheets -- the oldest intermediate sheet (`idx = 1`) folds into a compact `... +N` return chip.
- **Spines and drag-and-reorder:** Click any vertical spine or press `1`-`6` to focus or fold a sheet; drag a spine's `GripVertical` handle or its top-bar pill to reorder sheets while `DeskFlowLines` Bezier curves recompute automatically.

---

## Frameless Overlays and the Control Level Switcher

The top glass bar hosts the operator-only **`A0 | A1 | A2 | A4`** Control Level switcher (`A3` permanently locked to human Operators, [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)), the 9-locale menu, **+ Task**, and frameless blurred overlays (`DeskOverlayStage`) that dismiss cleanly with `Esc`:

1. **Exposé (`O`)** -- thumbnail overview of all open sheets with drag-reorder and quick close.
2. **Coordinator Chat (`M` or `S`)** -- Chat-First interface with live SSE streaming, `ChatLiveAgentsDock`, and `ChatSettingsDrawer` ([details](coordinator.md)).
3. **Knowledge (`B`)** -- 6 OpenSpec specifications, `ADR-0001..ADR-0029` registry, interactive C4 map, and context zones (with the redundant search tab removed).
4. **RealityGraph (`G`)** -- optical camera pull-back above the desk with **Desk Horizon** / **Layer Map** lenses, ADR coverage quality badge, and HTTP route registry.
5. **One Universal Search (`Cmd+K` / `Ctrl+K`)** -- instant Spotlight across tasks, docs, code, and commands with Live Preview.

---

## Right-Hand Links Rail and Collision Radar

To the right of your open chain sits the **Links** rail -- the live front edge of `RealityGraph`, bound to the focused sheet (`focusedSheet`):

1. **Lens toggle (`Work | Architecture`):** Auto-selected from your entry point (`Stream / task / Diff -> Work`, `C4 / ADR / Knowledge -> Architecture`) and switchable in one click.
2. **Strict visual budget (`cap = 7`) + collapsed Archive:** Pinned **`!= Divergences`** at the top (up to 3 slots for actionable current conflicts only, zero closed-history noise), followed by artifacts/proofs, architecture (`C4`, `ADR`, `OpenSpec`), active tasks, and a single collapsed Archive row.
3. **Collision Radar (`concurrent_touch`, [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)):** Whenever two active tasks or an OOB `Git · main` commit modify overlapping files, the graph raises a `concurrent_touch` edge into `!= Divergences`. Live conflicts always outrank cooled `stale_input` notices.
4. **Cycle protection and no false completeness:** Nodes already open in your trail display `<- in trail (#k)` and focus the existing sheet. Unrelated documents are never padded into empty states.

---

## Decision Passport, Interactive C4, and Dual-Lens Graph (`G`)

- **Decision Passport and inline `claims` strip:** Every `DocSheet` (ADR/OpenSpec) displays a structured passport header (status, last updated, active tasks, linked C4 components and specs), while `EntitySheet` renders an inline claims strip (`!=`, `ok`, `stale_input`, `?`) with **Verify** and **Dispute** actions.
- **Interactive C4 map (`19/19` ADR-mediated components):** `openspec/architecture.yaml` models **4 containers, 19 components, 44 code-to-test traces**, and all 49 `component <-> capability` pairs mediated by accepted ADRs. Clicking a component opens `C4NodeSheet` (`700px`) with directional contract cards (`<->`, `<-`, `->`) and `Reflexion` verification chips.
- **Dual-lens RealityGraph (`G`) and ADR quality coverage badge:**
  - Switch between **Desk Horizon** and **Layer Map** with **`V`** (`Tab` stays reserved for standard keyboard focus);
  - Click the **ADR coverage quality badge** in the Graph header to spotlight real gaps (`orphan_c4`, `c4_unmediated`, `work_unmediated`);
  - **Click** a node to attach its sheet to the right and return to the desk; **`Shift + Click`** appends it to your trail without leaving the Graph.

---

## Keyboard Shortcuts and Deep Links

All shortcuts map to physical key codes (`e.code`) in [`web/src/lib/keyboard.ts`](../../../web/src/lib/keyboard.ts), so they work consistently regardless of active keyboard layout.

### Overlays and Global Navigation

| Shortcut | Action |
| :---: | :--- |
| `Cmd+K` / `Ctrl+K` | Open **One Universal Search** (Tasks / Docs / Code / Commands + Live Preview) |
| `M` / `S` | Open **Coordinator Chat** (Chat-First, `ChatLiveAgentsDock`, `ChatSettingsDrawer`) |
| `O` | Open **Exposé** |
| `B` | Open **Knowledge** (OpenSpec, ADR, C4, Zones) |
| `G` | Open **RealityGraph** (Desk Horizon / Layer Map / HTTP / ADR badge) |
| `V` | Toggle **Desk Horizon** and **Layer Map** inside RealityGraph (`Tab` untouched) |
| `C` | New task |
| `H` / `/` | Focus **Stream** / focus Stream filter |
| `1`-`6`, `[` / `]`, `W` | Focus sheet by spine number / move left-right / close active sheet |
| `T` / `?` / `Esc` | Toggle Light/Dark theme / show cheat sheet / dismiss top layer |

### Stream and Active Task Actions

| Shortcut | Action |
| :---: | :--- |
| `J` / `K`, `Space` | Next / previous task in Stream, Quick Look |
| `D` / `P` | Slide out **Diff** (`860px`) / **Plan** right of task |
| `E` | Expand sheet and focus thread reply composer |
| `A` / `R` | Approve pending A2 request / open Return dialog with comment |

**Deep links** work directly from CLI output (`vrn agent brief`, `next`, `inbox`) and notes:

- Hash anchors: `#task-N`, `#msg-N`, `#review-N`.
- Entry-agnostic graph links: `?open=c4:desk`, `?open=adr:ADR-0014`, `?open=spec:mail`, `?open=diff:VRN-280`, `?open=entity:VRN-259`.

## Related Reading

- [Getting Started with Vernier](getting-started.md)
- [Native macOS App (`Vernier.app` and `.dmg`)](macos-app.md)
- [Chat-First Coordinator and Agent Management](coordinator.md)
- [External Signals and Quarantine](external-signals.md)
- [Concepts: Spatial Navigation](../concepts/spatial-navigation.md)
- [Concepts: RealityGraph and ADR Mediation](../concepts/reality-graph.md)
- [Concepts: Three-Loop Coordinator Agent](../concepts/coordinator-agent.md)
- [Web UI Engineering Guide (`web/`)](../../dev/web-ui.md)
