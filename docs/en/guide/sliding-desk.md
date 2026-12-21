# Working in Sliding Desk

**Sliding Desk** (`http://127.0.0.1:8791/`) is Vernier's local workspace, designed without permanent sidebars or cluttered browser tabs. Instead of losing your place across windows, tasks, plans, diffs, ADRs, and architecture components unfold from left to right as sliding sheets, while your path stays visible as numbered vertical spines. The interface ships in **9 languages** (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) ([ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)) and **12 adaptive OKLCH themes** (5 light + 7 dark, WCAG AA+).

For the design philosophy behind spatial navigation, the bidirectional RealityGraph, and calm sheet craft, see [Concepts: Spatial Navigation](../concepts/spatial-navigation.md), [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), and [ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md).

---

## Four Spaces, Today Shift, and Native Search

Daily work in Vernier revolves around **four spaces**, the **Today -- Shift (`S`)** oversight overlay, native macOS Spotlight, and the instant Stream filter, all preserving your open trail of sheets:

| Space / Overlay | Purpose | How to Open |
| :--- | :--- | :--- |
| **Desk** *(Sliding Desk)* | Horizontal chain of sliding sheets (Stream, Task, Diff, Plan, ADR, C4) with a pinned Anchor and the **Links** rail | Default view (`H` focuses Stream, `O` opens Exposé) |
| **Coordinator Chat** *(`AgentChatOverlay`)* | Live conversation with the Chief Coordinator, day-grouped session rail with auto-titles and search, and a bottom collapsible live agents dock (`ChatLiveAgentsDock`) with `Wave Plan Preview`, inline logs, and 1-click wave launch ([guide](coordinator.md)) | `M` |
| **Today -- Shift** *(`TodayShiftOverlay`)* | Shift concurrency and commit timeline, `Review Fatigue` card (`TodayShiftOversight`), `Hedwig` trust calibration, and **Top Shift Friction Sources** (`TodayShiftFriction`) with 1-click task creation | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | 8 baseline OpenSpec specifications, live cards for **16 system invariants `INV-001..INV-016`** ([ADR-0044](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)), `ADR-0001..ADR-0045` registry, interactive C4 map (24 components, 119 code-to-test traces), and context zones | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | Live dual-lens graph with `Working-Set Dual Projection` ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md)), right-hand `Node Inspector` (`340 px`) with `Code Pin`, floating HUD, `Kind Lens`, ADR coverage indicator, and route registry | `G` |
| **Search** *(macOS Spotlight, Stream & CLI)* | Native macOS Spotlight floating over any window across tasks, docs, code, and commands + in-desk Stream filter and `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (Stream filter) |

> [!TIP]
> On macOS, all spaces, **Today -- Shift (`S`)**, and native Spotlight (`⌃⌥Space` / `⌥⌘K`) ship inside **[`Vernier.app`](macos-app.md)** with a unified titlebar, live Menu Bar queue counter, system notifications, and bundled PostgreSQL 17 ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

---

## Search: Native macOS Spotlight, Stream Filter, and CLI

The duplicate browser `Cmd+K` overlay has been removed -- search lives in three clean entry points backed by built-in PostgreSQL 17 local search ([ADR-0026](../../adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)):

- **Native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`):** dark non-activating floating panel in `Vernier.app` with fast parallel `HEAD`/rev-cached search, filter tabs (**`All / Tasks / Docs / Code / Commands`**), quick prefixes (`#` tasks, `@` docs, `/` code, `>` commands), and a right-hand live preview pane.
- **Authority-aware ranking without noise:** exact IDs, active accepted ADRs, OpenSpec specs, active tasks, and live source code rank ahead of closed history and deprecated records. Generated files, lockfiles, locale bundles, and `.worktrees` are excluded automatically.
- **Stream filter (`/`) and Knowledge search (`B`):** in the browser, pressing `/` focuses the Stream filter immediately, and hybrid document/zone search is built into the **Knowledge (`B`)** overlay.
- **CLI (`vrn agent search`):** the same PostgreSQL 17 hybrid index + Okapi BM25 fallback is available to agents and terminal workflows.

---

## Stream -- the First Sheet on the Desk

The leftmost **Stream** sheet (`H`) organizes activity into three clear lanes so archived work never crowds out active decisions:

1. **Awaiting Decision** -- only tasks and requests at gates **A1-A4** waiting for your response (clarifications, plan approval, independent part acceptance, critical **A3** decisions, or local **A4** merges).
2. **External Signals** -- incoming `.eml` email, Jira/chat messages, and external AI notes in quarantine ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)), plus direct commits made outside Vernier (**`Git · main`**, [ADR-0017](../../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)). Everything here stays out of agent context until you decide what to do with it.
3. **Recently in main** -- changes whose commits have already been verified in your target Git branch.

Collision indicators in Stream flag **only genuine overlapping file paths** between active tasks and direct commits -- never noisy false alarms from email threads.

Press `/` anywhere on the desk to open Stream and focus the filter box. Press `Space` on a selected item for Quick Look.

### Review, `DiffSheet`, and One-Click Merge Workflow (A0 -> A2 -> A4)

1. Open a `#review-N` link from `vrn agent submit` or select an item in **Awaiting Decision**.
2. Inside the task sheet, inspect the boundaries/collisions bar and expand the collapsible **Plan**, **Result**, **Checks and artifacts** (automated **A0** evidence from `evaluate`, `test-guard`, and architecture checks), and **Changed files** cards, or jump straight into the **Diff** sheet (`D`).
3. Click **Approve** (`A`) to accept the part (**A2**) or **Return** (`R`) with a comment to request rework.
4. When ready, click **Merge to main** (**A4**) in the task footer or use safe batch merging (`BatchMergeDialog`, [details](coordinator.md)). Vernier runs a per-task freshness check and live Git validation, and confirmation dialogs (`DeskApproveDialog` and `BatchMergeDialog`) place **initial keyboard focus on the confirm button** (`Enter` confirms, `Esc` cancels).

See the [sandbox walkthrough in Getting Started](getting-started.md#first-end-to-end-result).

### Triaging External Signals and Direct Commits (`Git · main`)

Opening an item from **External Signals** (including a direct commit made to `main` outside Vernier) shows the **"Incoming Message Quarantine"** banner with source metadata and safety scan results. Three actions sit right in the banner:

- **Link to a task** via the Task Picker (Vernier suggests the most likely task based on mentions and touched files);
- **Create Task** from the message or direct commit;
- **Leave in Quarantine / Dismiss** -- keeps the signal out of agent context.

For direct commits (**`Git · main`**), click **Check Drift** to run an architecture drift check, see affected C4 components, OpenSpec specs, and ADRs, flag outdated claims, and detect overlaps with active tasks. Highlighting any quote opens the selection menu with **Verify**, **To Plan**, and **Dispute**.

---

## Calm Card Craft, `DiffSheet`, Live Connectors, and Sheet Spines

Sheet layout follows Vernier's calm craft guidelines ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md)):

- **Structured task sheet:** starts with the header and **Task description**, followed by the boundaries/collisions bar (`VernierCaliperBar`), up to 5 neutral collapsible cards -- **Plan**, **Result**, **Checks and artifacts**, **Changed files** (with a direct jump to Diff), and **History** -- and the conversation thread at the bottom.
- **Structured Diff sheet (`DiffSheet`):**
  - **Architectural Flow Order:** files sort into reading order (`contracts -> domain -> adapters -> tests -> other`) while generated noise (lockfiles, build artifacts, generated bundles) hides automatically.
  - **`Intent vs. Diff Drift` banner:** compares the approved plan's target paths against the live diff right in the header, surfacing out-of-plan edits and untouched planned files immediately.
  - **Instant quick-filter chips:** filter the file list in one click by **`All`**, **`Out of plan`**, **`High risk`**, **`Code only`**, or **`Surviving mutants`**.
  - **Keyboard file navigation:** press **`[`** and **`]`** inside `DiffSheet` to jump between visible files without reaching for the mouse.
  - **Surviving-mutant summary and inline line highlights ([ADR-0036](../../adr/ADR-0036-diff-scoped-mutation-gate.md)):** when the diff-scoped mutation gate fires (`l4_mutation_failed`), `DiffSheet` displays a mutation score/survivor summary and highlights exact surviving mutant lines inside the diff hunks.
- **Comfortable default widths:** Reading sheets (tasks, plans, ADRs, OpenSpec) open at **760 px**, C4 component cards open at **700 px**, and diff sheets open at **860 px**.
- **Steady scroll position:** Scroll positions across all open sheets and the Links rail stay anchored during live updates and fold/unfold transitions (including in the native macOS app), never jumping back to the top.
- **Live flow connectors:** Lines connect the active Stream row to the open sheet header strictly through open gaps -- with no arcs crossing folded spines and zero drift while scrolling.
- **Saved trails and a pinned Anchor:** Open sheet chains are remembered per starting point (a task, C4 component, ADR, or signal). Sheet `#1` (**Anchor**) is never evicted when a trail grows past 6 sheets -- the oldest middle sheet folds into a compact `... +N` chip.
- **Spines and drag-and-reorder:** Click any vertical spine or press `1`-`6` to focus or fold a sheet; drag a spine handle or its top-bar pill to reorder sheets while the flow connectors adjust smoothly.
- **Keyboard-first confirm dialogs:** `DeskApproveDialog` and `BatchMergeDialog` open with initial focus on the confirm button so `Enter` confirms and `Esc` cancels cleanly.

---

## Today -- Shift Overlay (`S`)

Press **`S`** anywhere in Sliding Desk to open **`TodayShiftOverlay`** -- a dedicated operational view of your active shift, separated from Coordinator Chat (`M`):

- **Concurrency and commit timeline:** plots hourly parallel worker activity alongside verified commits landing in `main`.
- **`Review Fatigue` card (`TodayShiftOversight`):** tracks cumulative reviewer load (reviewed LOC volume, approval pacing, and decision density) and flags when review quality is at risk ([ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)).
- **`Hedwig` trust calibration:** the 12-hour `A0-A4` calibration summary and Anti-Rubber-Stamp Guard status live inside `TodayShiftOverlay` rather than cluttering the top bar ([ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)).
- **Top Shift Friction Sources (`TodayShiftFriction`):** groups recurring rollbacks, `A0` check failures, and path collisions by category and C4 component, with a 1-click **Create Task** button to turn any friction hotspot into tracked follow-up work.

---

## Overlays, Control Level, Themes, and Global Settings

The top glass bar holds the operator-only **`A0 | A1 | A2 | A3 | A4`** cumulative Control Level switcher (clearly separating machine/Coordinator duties from operator authority per level; `A3` stays operator-only by default at `A0-A2`, and `A0` machine checks remain mandatory at every level per [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)), the global **Settings** button (dialog with **Coordinator / Runners / Journal** tabs), the **12 adaptive OKLCH theme** picker (5 light + 7 dark, WCAG AA+), the 9-language menu, **+ Task**, and frameless overlays that dismiss with `Esc` without losing your trail:

1. **Exposé (`O`)** -- thumbnail overview of all open sheets with drag-to-reorder and quick close.
2. **Coordinator Chat (`M`, `AgentChatOverlay`)** -- live streaming conversation, day-grouped session rail with auto-titles and search, and a bottom collapsible live agents dock (`ChatLiveAgentsDock`) with `Wave Plan Preview` above the composer ([details](coordinator.md)).
3. **Today -- Shift (`S`, `TodayShiftOverlay`)** -- shift concurrency/commit timeline, `Review Fatigue`, `Hedwig` calibration, and Top Shift Friction Sources with 1-click task creation.
4. **Knowledge (`B`, `KnowledgeOverlay`)** -- 8 OpenSpec specifications, live cards for **16 system invariants `INV-001..INV-016`**, `ADR-0001..ADR-0045` registry, interactive C4 map (24 components), and context zones.
5. **RealityGraph (`G`, `GraphOverlay`)** -- live project graph with `Working-Set Dual Projection`, right-hand `Node Inspector` (`340 px`) with `Code Pin`, floating HUD, `Kind Lens`, ADR coverage indicator, and route registry.
6. **Native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`)** -- floating global search panel in `Vernier.app` with filter tabs and live preview (paired with the in-desk Stream filter `/` and `vrn agent search`).

---

## Right-Hand Links Rail and Collision Radar

To the right of your open chain sits the **Links** rail -- the live edge of `RealityGraph` focused on your active sheet:

1. **Automatic lens selection (`defaultLensForNode`), `Kind Lens`, and `Working-Set`:** The lens is chosen automatically from the active node (`Stream / Task / Diff / Signal -> Work`, `C4 / ADR / OpenSpec -> Architecture`) without the removed manual Work/Architecture switch; in `GraphOverlay` (`G`), you can further narrow the view with **`Kind Lens`** type filters and **`Working-Set Dual Projection`**.
2. **Focused list without clutter:** **`!= Divergences`** stays pinned at the top (only current actionable conflicts, never closed-history noise), followed by verification artifacts, architecture (`C4`, `ADR`, `OpenSpec`), active tasks, and a collapsed Archive row.
3. **Collision Radar ([ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)):** Whenever two active tasks or a direct commit to `main` touch overlapping files, the graph raises a clear warning into `!= Divergences`.
4. **No duplicate sheets:** Items already open in your trail show `<- in trail (#k)` and focus the existing sheet instead of opening a duplicate.

---

## Decision Passport, `KnowledgeOverlay` (`B`), `C4NodeSheet`, and `GraphOverlay` (`G`)

- **Decision Passport and inline claims:** Every ADR and OpenSpec sheet displays a structured passport header (status, last updated, active tasks, linked C4 components, and specs), while task sheets show an inline claims strip (`!=`, `ok`, outdated, `?`) with **Verify** and **Dispute** actions.
- **Live cards for 16 system invariants (`INV-001..INV-016`, [ADR-0044](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)):** Both `KnowledgeOverlay` (`B`) and `C4NodeSheet` render live invariant cards with verification status and clickable jumps straight to the enforcing test file and its OpenSpec specification.
- **Interactive C4 map:** `openspec/architecture.yaml` models 4 containers, 24 components (`24/24` ADR-mediated), 119 code-to-test traces, and every component-to-capability contract backed by accepted ADRs. Clicking a component opens `C4NodeSheet` with directional contracts (`<->`, `<-`, `->`), live `INV-*` invariant cards, and architecture check badges.
- **Live RealityGraph (`G`, `GraphOverlay`):**
  - **`Working-Set Dual Projection` ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md)):** defaults to active work (the open sheet and active tasks plus immediate `C4`/`ADR`/`OpenSpec` constraints), displays a clickable hidden-node counter, and presents an honest empty state with a 1-click switch to the full graph when no active seeds exist.
  - **Right-hand `Node Inspector` (`340 px`) with `Code Pin` (`PinnedCodeExcerpt`):** clicking a node opens the `340 px` inspector showing its BFS neighborhood, Working-Set pinning, and an embedded `Code Pin` (`PinnedCodeExcerpt`) to inspect source lines in place.
  - **Canvas navigation and floating HUD:** supports `drag-to-pan`, `Cmd/Ctrl+wheel` zoom, and a floating HUD (`Zoom / Fit / Legend`), while **`V`** toggles **Desk Horizon** and **Layer Map** (`Tab` stays reserved for standard keyboard focus).
  - **Automatic `defaultLensForNode` + `Kind Lens`:** replaces the removed manual Work/Architecture toggle with node-driven lens selection and a `Kind Lens` type-filter popover.
  - **ADR coverage and trail actions:** clicking the ADR coverage indicator spotlights components or tasks missing a decision; open a sheet from the inspector or **`Shift + Click`** a node to append it to your trail without leaving the Graph.

---

## Keyboard Shortcuts and Deep Links

All shortcuts follow physical key positions, so they work identically across keyboard layouts.

### Overlays and Global Navigation

| Shortcut | Action |
| :---: | :--- |
| `⌃⌥Space` / `⌥⌘K` | Open **Native macOS Spotlight** in `Vernier.app` (Tasks / Docs / Code / Commands + Live Preview) |
| `M` | Open **Coordinator Chat** (`AgentChatOverlay`: conversation, session rail, live agents dock) |
| `S` | Open **Today -- Shift** (`TodayShiftOverlay`: concurrency, `Review Fatigue`, `Hedwig`, friction sources) |
| `O` | Open **Exposé** |
| `B` | Open **Knowledge** (`KnowledgeOverlay`: OpenSpec, 16 `INV-*` invariants, ADR, C4, Zones) |
| `G` | Open **RealityGraph** (`GraphOverlay`: `Working-Set`, `Node Inspector`, `Kind Lens`, ADR coverage) |
| `V` | Toggle **Desk Horizon** and **Layer Map** inside RealityGraph (`Tab` untouched) |
| `C` | New task |
| `H` / `/` | Focus **Stream** / focus Stream filter |
| `1`-`6`, `[` / `]`, `W` | Focus sheet by spine number / move left-right (inside `DiffSheet`: previous / next visible file) / close active sheet |
| `T` / `?` / `Esc` | Toggle Light/Dark OKLCH theme (12 themes in top bar) / show shortcut cheat sheet / dismiss top layer |

### Stream, Task, and Dialog Actions

| Shortcut | Action |
| :---: | :--- |
| `J` / `K`, `Space` | Next / previous task in Stream, Quick Look |
| `D` / `P` | Slide out **Diff** (`DiffSheet`) / **Plan** right of task |
| `E` | Expand sheet and focus thread reply box |
| `A` / `R` | Approve pending A2 request (`DeskApproveDialog` / `BatchMergeDialog` focus the confirm button: `Enter` confirms, `Esc` cancels) / open Return dialog with comment |

> [!TIP]
> While typing in a text field, single-key shortcuts pause automatically -- `Esc` exits focus (and on macOS, global Spotlight `⌃⌥Space` / `⌥⌘K` remains available over any window). While an overlay is open, background desk shortcuts are disabled.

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
- [ADR-0034: Human Oversight and Diff Flow](../../adr/ADR-0034-human-oversight-and-diff-flow.md)
- [ADR-0036: Diff-Scoped Mutation Gate](../../adr/ADR-0036-diff-scoped-mutation-gate.md)
- [ADR-0043: Hedwig Calibration and Anti-Rubber-Stamp Guard](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)
- [ADR-0044: OpenSpec Invariants (`INV-001..INV-016`)](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)
- [ADR-0045: Working-Set Dual Projection Graph](../../adr/ADR-0045-working-set-dual-projection-graph.md)
- [Web UI Engineering Guide (`docs/dev/web-ui.md`)](../../dev/web-ui.md)
