# Working in Sliding Desk

**Sliding Desk** (`http://127.0.0.1:8791/`) is Vernier's local workspace, designed without permanent sidebars or cluttered browser tabs. Instead of losing your place across windows, tasks, plans, diffs, ADRs, and architecture components unfold from left to right as sliding sheets, while your path stays visible as numbered vertical spines. The interface ships in **9 languages** (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) ([ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)).

For the design philosophy behind spatial navigation, the bidirectional RealityGraph, and calm sheet craft, see [Concepts: Spatial Navigation](../concepts/spatial-navigation.md), [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md), and [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md).

---

## Four Spaces and Native Search

Daily work in Vernier revolves around **four spaces**, native macOS Spotlight, and the instant Stream filter, all preserving your open trail of sheets:

| Space | Purpose | How to Open |
| :--- | :--- | :--- |
| **Desk** *(Sliding Desk)* | Horizontal chain of sliding sheets (Stream, Task, Diff, Plan, ADR, C4) with a pinned Anchor and the **Links** rail | Default view (`H` focuses Stream, `O` opens Exposé) |
| **Coordinator Chat** | Live conversation with the Chief Coordinator, day-grouped session rail with auto-titles and search, and a bottom collapsible live agents dock above the composer (automatic and manual runs, inline logs, 1-click wave launch) ([guide](coordinator.md)) | `M` or `S` |
| **Knowledge** *(OpenSpec, ADR, C4)* | 8 baseline OpenSpec specifications (16 verified `INV-*` invariants), `ADR-0001..ADR-0045` registry, interactive C4 map (24 components, 119 code-to-test traces), and context zones | `B` |
| **Graph** *(RealityGraph)* | Live dual-lens project graph (**Desk Horizon** and **Layer Map** via `V`), ADR coverage indicator, and route registry | `G` |
| **Search** *(macOS Spotlight, Stream & CLI)* | Native macOS Spotlight floating over any window across tasks, docs, code, and commands + in-desk Stream filter and `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (Stream filter) |

> [!TIP]
> On macOS, all four spaces and native Spotlight (`⌃⌥Space` / `⌥⌘K`) ship inside **[`Vernier.app`](macos-app.md)** with a unified titlebar, live Menu Bar queue counter, system notifications, and bundled PostgreSQL 17 ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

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

### Review and One-Click Merge Workflow (A0 -> A2 -> A4)

1. Open a `#review-N` link from `vrn agent submit` or select an item in **Awaiting Decision**.
2. Inside the task sheet, inspect the boundaries/collisions bar and expand the collapsible **Plan**, **Result**, **Checks and artifacts** (automated **A0** evidence from `evaluate`, `test-guard`, and architecture checks), and **Changed files** cards, or jump straight into the clean **Diff** sheet (`D`).
3. Click **Approve** (`A`) to accept the part (**A2**) or **Return** (`R`) with a comment to request rework.
4. When ready, click **Merge to main** (**A4**) in the task footer. Vernier runs a per-task freshness check and live Git validation (eliminating spurious conflicts from background updates to other tasks) and shows a clear progress indicator while merging cleanly.

See the [sandbox walkthrough in Getting Started](getting-started.md#first-end-to-end-result).

### Triaging External Signals and Direct Commits (`Git · main`)

Opening an item from **External Signals** (including a direct commit made to `main` outside Vernier) shows the **"Incoming Message Quarantine"** banner with source metadata and safety scan results. Three actions sit right in the banner:

- **Link to a task** via the Task Picker (Vernier suggests the most likely task based on mentions and touched files);
- **Create Task** from the message or direct commit;
- **Leave in Quarantine / Dismiss** -- keeps the signal out of agent context.

For direct commits (**`Git · main`**), click **Check Drift** to run an architecture drift check, see affected C4 components, OpenSpec specs, and ADRs, flag outdated claims, and detect overlaps with active tasks. Highlighting any quote opens the selection menu with **Verify**, **To Plan**, and **Dispute**.

---

## Calm Card Craft, Clean Diff, Live Connectors, and Sheet Spines

Sheet layout follows Vernier's calm craft guidelines ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)):

- **Structured task sheet:** starts with the header and **Task description**, followed by the boundaries/collisions bar (`VernierCaliperBar`), up to 5 neutral collapsible cards -- **Plan**, **Result**, **Checks and artifacts**, **Changed files** (with a direct jump to Diff), and **History** -- and the conversation thread at the bottom.
- **Clean Diff sheet:** a concise header displays the task key, file count, `+add/-del`, risk tier, and code notes, while file details load lazily without duplicate requests.
- **Comfortable default widths:** Reading sheets (tasks, plans, ADRs, OpenSpec) open at **760 px**, C4 component cards open at **700 px**, and diff sheets open at **860 px**.
- **Steady scroll position:** Scroll positions across all open sheets and the Links rail stay anchored during live updates and fold/unfold transitions (including in the native macOS app), never jumping back to the top.
- **Live flow connectors:** Lines connect the active Stream row to the open sheet header strictly through open gaps -- with no arcs crossing folded spines and zero drift while scrolling.
- **Saved trails and a pinned Anchor:** Open sheet chains are remembered per starting point (a task, C4 component, ADR, or signal). Sheet `#1` (**Anchor**) is never evicted when a trail grows past 6 sheets -- the oldest middle sheet folds into a compact `... +N` chip.
- **Spines and drag-and-reorder:** Click any vertical spine or press `1`-`6` to focus or fold a sheet; drag a spine handle or its top-bar pill to reorder sheets while the flow connectors adjust smoothly.

---

## Overlays, Control Level, and Global Settings

The top glass bar holds the operator-only **`A0 | A1 | A2 | A3 | A4`** cumulative Control Level switcher (clearly separating machine/Coordinator duties from operator authority per level; `A3` stays operator-only by default at `A0-A2`, and `A0` machine checks remain mandatory at every level per [ADR-0029](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)), the global **Settings** button (dialog with **Coordinator / Runners / Journal** tabs instead of a chat-only drawer), the 9-language menu, **+ Task**, and frameless overlays that dismiss with `Esc` without losing your trail:

1. **Exposé (`O`)** -- thumbnail overview of all open sheets with drag-to-reorder and quick close.
2. **Coordinator Chat (`M` or `S`)** -- live streaming conversation, day-grouped session rail with auto-titles and search, and a bottom collapsible live agents dock above the composer ([details](coordinator.md)).
3. **Knowledge (`B`)** -- 8 OpenSpec specifications, `ADR-0001..ADR-0045` registry, interactive C4 map (24 components), and context zones.
4. **RealityGraph (`G`)** -- live project graph with **Desk Horizon** and **Layer Map** views, ADR coverage indicator, and route registry.
5. **Native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`)** -- floating global search panel in `Vernier.app` with filter tabs and live preview (paired with the in-desk Stream filter `/` and `vrn agent search`).

---

## Right-Hand Links Rail and Collision Radar

To the right of your open chain sits the **Links** rail -- the live edge of `RealityGraph` focused on your active sheet:

1. **Automatic lens selection (`defaultLensForNode`), Kind Lens, and Working Set:** The lens is chosen automatically from the active node (`Stream / Task / Diff / Signal -> Work`, `C4 / ADR / OpenSpec -> Architecture`) with no manual toggle; in Graph (`G`), you can further narrow the view with **Kind Lens** type filters and **Working Set** focus.
2. **Focused list without clutter:** **`!= Divergences`** stays pinned at the top (only current actionable conflicts, never closed-history noise), followed by verification artifacts, architecture (`C4`, `ADR`, `OpenSpec`), active tasks, and a collapsed Archive row.
3. **Collision Radar ([ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md)):** Whenever two active tasks or a direct commit to `main` touch overlapping files, the graph raises a clear warning into `!= Divergences`.
4. **No duplicate sheets:** Items already open in your trail show `<- in trail (#k)` and focus the existing sheet instead of opening a duplicate.

---

## Decision Passport, Interactive C4, and Dual-Lens Graph (`G`)

- **Decision Passport and inline claims:** Every ADR and OpenSpec sheet displays a structured passport header (status, last updated, active tasks, linked C4 components, and specs), while task sheets show an inline claims strip (`!=`, `ok`, outdated, `?`) with **Verify** and **Dispute** actions.
- **Interactive C4 map:** `openspec/architecture.yaml` models 4 containers, 24 components (`24/24` ADR-mediated), 119 code-to-test traces, and every component-to-capability contract backed by accepted ADRs. Clicking a component opens its C4 component card with directional contracts (`<->`, `<-`, `->`), verified `INV-*` invariants, and architecture check badges.
- **Dual-lens RealityGraph (`G`):**
  - Switch between **Desk Horizon** and **Layer Map** with **`V`** (`Tab` stays reserved for standard keyboard focus);
  - Click the **ADR coverage indicator** in the Graph header to spotlight components or tasks missing an architecture decision;
  - **Click** a node to attach its sheet to the right and return to the desk; **`Shift + Click`** adds it to your trail without leaving the Graph.

---

## Keyboard Shortcuts and Deep Links

All shortcuts follow physical key positions, so they work identically across keyboard layouts.

### Overlays and Global Navigation

| Shortcut | Action |
| :---: | :--- |
| `⌃⌥Space` / `⌥⌘K` | Open **Native macOS Spotlight** in `Vernier.app` (Tasks / Docs / Code / Commands + Live Preview) |
| `M` / `S` | Open **Coordinator Chat** (conversation, session rail, live agents dock) |
| `O` | Open **Exposé** |
| `B` | Open **Knowledge** (OpenSpec, ADR, C4, Zones) |
| `G` | Open **RealityGraph** (Desk Horizon / Layer Map / routes / ADR coverage) |
| `V` | Toggle **Desk Horizon** and **Layer Map** inside RealityGraph (`Tab` untouched) |
| `C` | New task |
| `H` / `/` | Focus **Stream** / focus Stream filter |
| `1`-`6`, `[` / `]`, `W` | Focus sheet by spine number / move left-right / close active sheet |
| `T` / `?` / `Esc` | Toggle Light/Dark theme / show shortcut cheat sheet / dismiss top layer |

### Stream and Active Task Actions

| Shortcut | Action |
| :---: | :--- |
| `J` / `K`, `Space` | Next / previous task in Stream, Quick Look |
| `D` / `P` | Slide out **Diff** / **Plan** right of task |
| `E` | Expand sheet and focus thread reply box |
| `A` / `R` | Approve pending A2 request / open Return dialog with comment |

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
- [Web UI Engineering Guide (`docs/dev/web-ui.md`)](../../dev/web-ui.md)
