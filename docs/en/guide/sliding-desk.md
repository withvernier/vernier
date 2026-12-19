# Sliding Desk and Four Spaces

**Sliding Desk** (`http://127.0.0.1:8791/`) is Vernier's local decision cockpit — designed without permanent sidebars or sprawling browser tabs. Instead of losing context across tabs, tasks, diffs, plans, ADRs, and C4 components unfold horizontally from left to right as sliding sheets, with your trail preserved as numbered vertical spines.

For the architectural background behind spatial navigation, the bidirectional RealityGraph, and the Collision Radar, see [Concepts Overview](../concepts/overview.md), [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), and [ADR-0016](../../adr/ADR-0016-temporal-reality-drift-and-collision-radar.md).

## The four spaces of Vernier

Vernier organizes your daily engineering loop into **four spaces** that you switch between without losing your open trail of sheets:

| Space | Purpose | How to open |
| :--- | :--- | :--- |
| **Desk** *(Sliding Desk)* | Horizontal chain of sliding sheets (Stream, Task, Diff, Plan, ADR, C4) with a pinned Anchor and the **Links** rail | Default canvas (`H` focuses Stream, `O` opens Exposé, `S` opens Today) |
| **HQ** *(Coordinator)* | Multi-agent wave orchestration (MWIS), `suggest` / `armed` / `paused` modes, live worker logs, CLI runner profiles, and Action Cards ([guide](coordinator.md)) | Coordinator pill in the top bar (`CoordinatorHeaderPill`) |
| **Knowledge** *(OpenSpec, ADR, C4)* | Versioned OpenSpec catalog, ADR registry, interactive C4 map, hybrid search (OpenViking + BM25), and context zones | `B` |
| **Graph** *(RealityGraph)* | Live dual-lens graph (**Desk Horizon** vs **Layer Map**, toggle with `V`) over all 5 context layers | `G` |

> [!TIP]
> On macOS, all four spaces are also available in the native **[`Vernier.app`](macos-app.md)** with a unified titlebar, live Menu Bar queue counter, system notifications, and bundled PostgreSQL 17 ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

## Stream — the first sheet on the desk

The leftmost **Stream** sheet (`H`) splits project activity into three honest lanes so archived noise never crowds out active decisions:

1. **Awaiting Decision** — only tasks and requests at approval gates **A1–A4** that require your explicit response (clarifications, plan approval, independent part acceptance, critical A3 changes, or local A4 merges).
2. **External Signals** — incoming `.eml` mail, Jira/messenger messages, and external AI notes held in quarantine ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)), plus out-of-band direct commits to the target branch (**`Git · main`**, OOB Git Watcher from [ADR-0017](../../adr/ADR-0017-real-dogfooding-pair-fast-track-and-oob-git.md)). They stay isolated from agent context until you explicitly triage them.
3. **Recently in main** — changes whose commits have been cryptographically verified in the target Git branch (`git_proof`).

Press `/` anywhere on the desk to slide Stream into view and focus its filter input. Press `Space` on a selected row for Quick Look.

### A0–A4 review and merge workflow

1. Open a `#review-N` link from `vrn agent submit` or pick an item from **Awaiting Decision**.
2. Compare the approved criterion in **Plan** (`P`) with the submitted **Diff** (`D`).
3. Inspect **Diff -> Files** for the exact submitted commit and **Diff -> Scenarios** for automated A0 evidence (`evaluate`, `test-guard`, `arch check`).
4. Click **Approve** (`A`) to accept the part (**A2**) or **Return** (`R`) with a comment to request rework. Accepting a part never auto-merges into `main`.
5. When all parts are ready, confirm the local fast-forward or contactless 3-way `git merge-tree` merge (**A4**) directly from the task sheet.

## Trails, pinned Anchor, and sheet spines

- **Saved trails per entry root:** Every open sheet chain is persisted per root (`VRN-N`, `c4:desk`, `adr:ADR-0014`, `signal:msg-42`). Switching to an urgent A3 escalation and returning later restores the exact sheets you left open.
- **Pinned Anchor:** Sheet `#1` (**Anchor**) is never evicted when a trail grows past 6 sheets — instead, the oldest intermediate sheet folds into a compact `⋯ +N` return chip.
- **Spines and drag-and-reorder:** Click any vertical spine (or press `1`–`6`) to focus or collapse a sheet. Drag a spine's handle or its pill in the top glass bar to reorder sheets; `DeskFlowLines` Bezier curves automatically recompute to preserve source-to-target traceability.

## Frameless blurred overlays

The right-hand cluster in the top bar hosts frameless overlays (`DeskOverlayStage`) that float over a softly blurred desk and dismiss cleanly with `Esc`:

1. **Exposé (`O`)** — thumbnail overview of all open sheets with drag-reorder and quick close.
2. **Today (`S`)** — daily priorities, active runs (including `vrn pair` sessions), OOB `Git · main` commits, recent merges, and context zone counts (`/api/day`).
3. **Coordinator HQ** (`CoordinatorHeaderPill`) — MWIS waves, runner profiles, live worker logs, and Action Cards ([details](coordinator.md)).
4. **Knowledge (`B`)** — OpenSpec specifications, ADR registry, interactive C4 map, hybrid semantic search, and context zones.
5. **RealityGraph (`G`)** — camera pull-back above the desk with **Desk Horizon** and **Layer Map** lenses.
6. **Command & Search Palette (`⌘K` / `Ctrl+K`)** — instant jump to tasks, docs, C4 components, and desk actions, plus handoff to hybrid search.

## Right-hand Links rail and Collision Radar

To the right of your active sheet sits the **Links** rail — the live front edge of `RealityGraph`, bound to the currently focused sheet (`focusedSheet`):

- **Lens toggle (`Work | Architecture`):** Auto-selected from your entry point and switchable in one click.
- **Strict visual budget (`cap = 7`):** Pinned **`≠ Divergences`** at the top (up to 3 slots), followed by artifacts/proofs, architecture (`C4`, `ADR`, `OpenSpec`), active tasks, and a collapsed *Archive* row for closed tasks.
- **Collision Radar (`concurrent_touch`):** Whenever two active tasks or an OOB `Git · main` commit modify overlapping files, the graph raises a `concurrent_touch` edge into `≠ Divergences`. Live conflicts (`contradicted`, `c4_divergence`, `concurrent_touch`) always take priority over cooled `stale_input` notices.
- **Cycle protection:** Nodes already open in your trail show a `← in trail (#k)` indicator that focuses the existing sheet instead of opening duplicates.

## Dual-lens RealityGraph (`G`)

Press `G` to open the live **RealityGraph** overlay; press `G` or `Esc` again to return to your sheets. Toggle between the two deterministic lenses with **`V`** (`Tab` is intentionally never hijacked so standard focus navigation keeps working):

1. **Desk Horizon** (default, `<= 20` nodes, `<= 35` edges): displays your open sheet path `[1] -> [2] -> [3]` illuminated by the **Lit Desk Spine**, centered on the focused sheet with 1-hop neighbors and a dimmed 2-hop horizon on the right.
2. **Layer Map (`V`):** organizes nodes into 5 deterministic vertical columns without chaotic force-directed hairballs: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`.

- **Click** a node to attach its sheet to the right of your desk and return to the canvas.
- **`Shift + Click`** appends the sheet to your trail without leaving the graph.
- **Hover an edge** to read its bidirectional semantic label and epistemic state (`≠`, `✓`, `◇`, `?`).

## Keyboard shortcuts and deep links

Shortcuts use physical key codes (`e.code`), so they work consistently regardless of active keyboard layout:

| Shortcut | Action |
| :---: | :--- |
| `O` / `S` / `B` / `G` | Open Exposé / Today / Knowledge / RealityGraph |
| `V` | Switch **Desk Horizon** and **Layer Map** inside RealityGraph |
| `⌘K` / `Ctrl+K` | Open Command & Search Palette |
| `H` / `/` | Focus Stream / focus Stream filter |
| `1`–`6`, `[` / `]`, `W` | Focus sheet by index / move focus left-right / close active sheet |
| `J` / `K`, `Space` | Next / previous item in Stream, Quick Look |
| `D` / `P` / `E` / `A` / `R` | Open Diff / open Plan / reply in thread / Approve / Return |
| `T` / `?` / `Esc` | Toggle Light/Dark theme / show cheat sheet / dismiss top layer |

**Deep links** work from CLI output (`vrn agent brief`, `next`, `inbox`) and external notes:
- Hash anchors: `#task-N`, `#msg-N`, `#review-N`, `#day`.
- Entry-agnostic graph links: `?open=c4:desk`, `?open=adr:ADR-0014`, `?open=spec:mail`, `?open=diff:VRN-280`, `?open=entity:VRN-259`.

## Related reading

- [Getting Started with Vernier](getting-started.md)
- [Native macOS App (`Vernier.app`)](macos-app.md)
- [Built-in Coordinator and HQ](coordinator.md)
- [External Signals and Quarantine](external-signals.md)
- [Core Concepts Overview](../concepts/overview.md)
