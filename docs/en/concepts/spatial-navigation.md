# Spatial Navigation, Sliding Desk, and Dual-Lens Graph (ADR-0015)

Even a perfect data graph loses its value if the interface forces users to drop context: dozens of flat browser tabs erase reasoning paths, force-directed hairballs jitter across hundreds of tasks, and hard-wiring the workspace to a task backlog prevents architects from entering via C4 or an ADR.

This document explains the visual and interaction model of [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) and the calm sheet craft rules of [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md) -- the interaction counterpart to [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md).

> [!NOTE]
> For daily shortcuts (layout-independent via `e.code`), sheet spines, One Universal Search (`Cmd+K`), and workflow recipes, see the [Sliding Desk Guide](../guide/sliding-desk.md).

---

## Entry-Agnostic Navigation from Any Graph Vertex

Different team roles enter the system from different layers, yet everyone benefits from one consistent left-to-right spatial axis where **moving right always broadens the picture**:

1. **Architect** opens a deep link `?open=c4:desk` or clicks a component on the C4 map:
   - Sheet `#1` (Anchor) is **`C4 · desk`** showing incoming/outgoing contracts and `code[]` paths;
   - The right-hand **Links** rail auto-selects the **`Architecture`** lens: Reflexion `!=` divergences, governing `ADR-0006/0012/0013`, `work-review`/`mail` specs, and only 2-3 active tasks (closed tasks fold into a single Archive row);
   - Clicking `ADR-0012` opens it beside `desk`, and pressing `G` pulls the camera above the `desk -> ADR-0012` path.
2. **Developer** opens task `VRN-280` from Stream:
   - The **Links** rail (lens **`Work`**) immediately surfaces `Diff`, `Plan`, the `paths[]`-derived `C4 · ui-desk` component, and governing `ADR-0012` with a quiet 1-line 2-hop tail (`desk · +2 tasks`);
   - Sliding out `Diff` and then `ADR-0012` lets the engineer verify code against architectural rules side by side without losing scroll position during live SSE updates.
3. **Reviewer** opens an external signal marked with **`!=`**:
   - The top slot in **Links** highlights `!= Contradicts code` -> one click slides `Diff` right next to the email quote;
   - Pressing `G` reveals the verification triangle (`signal <-> code <-> OpenSpec/C4`), and any missing spec slides onto the desk in one click.

The entire experience avoids heavy "5 role modes": a lightweight **`Work | Architecture`** toggle (auto-selected from the entry root) and a collapsed Archive row cover every persona cleanly.

---

## Pinned Anchor (`Anchor Pin`) and Cycle Breaking

Classic sliding-pane workspaces break down during deep investigation in two ways: **entry-point amnesia** (the first sheet silently drops out of a `slice(length - 6)` window) and **loops** (`Task -> ADR -> Task -> ADR`).

[ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md) locks down this geometry with three rules grounded in spatial hypertext and sensemaking research (see [Spatial Hypertext Dossier](../../research/spatial-hypertext-trails-and-sensemaking.md)):

1. **Entry-agnostic trails (`trailsByRoot`):** Open sheet chains persist per root for *any* starting vertex (`entity:VRN-N`, `c4:<id>`, `doc:<id>`, `diff:VRN-N`, `signal:<id>`), not only tasks.
2. **Pinned Anchor (`sheets[0]`):** The simultaneous visible sheet cap stays `<= 6` for readability and speed, but **Sheet `#1` (Anchor) is never evicted**. When a 7th sheet opens, the oldest *intermediate* sheet (`idx = 1`) folds into a compact `... +N` return chip between the Anchor and the active pair.
3. **Cycle breaking (`<- in trail (#k)`):** If a node in Links or Graph is already open in the current trail, its card displays `<- in trail (#k)` and focuses the existing sheet instead of spawning a duplicate.

---

## Calm Card and Sheet Craft (ADR-0025)

In v0.4.0, sheet ergonomics follow **Quiet Precision** ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)):

- **Wider default sheets:** Reading sheets (tasks, plans, ADR/OpenSpec docs) default to **`760px`** with a comfortable `max-w-[760px]` reading column, `C4NodeSheet` defaults to **`700px`**, and diff sheets open at **`860px`** without artificially cramping code or prose.
- **Systemic scroll preservation (`usePreserveSheetScroll`):** Scroll offsets across open Sliding Desk sheets and the Links rail stay anchored during live SSE/background updates (stale-while-revalidate without blank flashes or height collapse when diffs load), across fold/unfold transitions, and inside macOS `WKWebView` without relying on `overflow-anchor`. Explicit user scrolling always wins.
- **Unified single-border groups (No Card-in-Card):** Nested sheet sections render as calm single-border `DisclosureSection` groups with crisp hairline dividers rather than cluttered nested cards.
- **Soft scrollable edges (`ScrollFade`):** Every vertically scrollable list (Stream, reading sheets, menus, `ChatSettingsDrawer`, dialogs) applies theme-agnostic CSS `mask-image` fading on the real scroll container so items never clip harshly at edges.
- **Honest status and one-click merge:** Stream collisions report genuine overlapping file paths (zero false `MAIL-*` alarms and no ping-dot clipping), and one-click local merge (**A4**) validates per-task `updated_rev` plus live Git pins with an explicit merging spinner in the task footer.

---

## Interactive C4 (`C4NodeSheet`) and Unified 6-Layer Grammar

Static C4 diagrams quickly go stale when engineers cannot step directly from a component into its code, governing ADRs, or active tasks. Under [ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), each C4 component is a **first-class desk sheet (`C4NodeSheet`, `700px`, `kind: "c4"`)**:

- On the 3-tier diagram (`Client -> Core -> Storage`, covering `19/19` ADR-mediated components), hovering any component highlights its incoming/outgoing SVG Bezier contracts (`rel.label`) and active task count;
- Clicking slides `C4NodeSheet` onto the desk with a live `DeskFlowLines` Bezier thread (`tone: "c4"`), listing `code[]` paths, clickable C4 neighbors, governing ADRs/OpenSpec specs, and active tasks in scope.

So all 6 visual layers stay immediately distinguishable without rainbow clutter in Quiet Precision OKLCH, **90% of every card remains achromatic paper (`--surface`)**, differentiated by consistent tokens and subtle micro-geometry:

| Layer | Shared OKLCH Token | Micro-Geometry |
| :--- | :--- | :--- |
| **C4 Component** | Calm slate-teal `--c4-bg/border/fg/bar` (`215deg`, chroma `<= 0.072`) | Blueprint double border `rounded-xl`, monospace stack |
| **ADR** | `--l2-bar` / `--l2-fg` (Violet `292deg`) | `rounded-2xl`, `2.5px` left edge, status pill |
| **OpenSpec** | `--l2-fg` + hairline `--l2-border` | `rounded-2xl`, compact requirement/scenario counters |
| **Task (`VRN-N`)** | Clean paper `--surface` + `A1-A4` gate dot | Canonical sheet with numbered spine `1..N` |
| **Diff / Evidence** | `--l1-bar` (Sky `245deg`) for Diff; `--success-fg` (Emerald `156deg`) for `verified` | `rounded-xl`, monospace branch and SHA |
| **Signal / Conflict (`!=`)** | `--danger-fg` (Crimson `22deg`) / `--warning-fg` (`68deg`) | Sole layer with soft tint `bg-danger-bg/45` and `!=` marker |

---

## Dual-Lens Graph (`G`): One Desk, Two Zoom Levels

Force-directed physics layouts were deliberately rejected: at hundreds of tasks they produce unstable hairballs, shift coordinates on every load, and destroy the left-to-right spatial memory of Sliding Desk ([Graph Visualization Dossier](../../research/ego-centric-and-stratified-graph-viz.md)).

Instead of a disconnected modal, pressing **`G`** performs an **optical camera pull-back** over the same `.bg-dot-grid` desk with two deterministic left-to-right lenses toggled via **`V`** (`Tab` is intentionally left untouched for standard keyboard focus navigation):

1. **Lens 1 -- Desk Horizon (`Ego-Centric Corridor`, default, `<= 20` nodes, `<= 35` edges):**
   - Left: your open sheet chain `[1] [2] [3]` illuminated by the **Lit Desk Spine**;
   - Center: the active `focusedSheet`;
   - Right: 1-hop neighbors (**1-to-1 with the Links rail**, capped at `7` per Cowan's working-memory budget) plus a dimmed 2-hop horizon.
2. **Lens 2 -- Layer Map (`Stratified Architectural Columns`, Sugiyama):**
   - Five clean vertical columns from left to right: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=`;
   - Closed tasks fold into compact archive counters instead of cluttering column 4, while your active trail `[1] -> [2] -> [3]` stays lit across the architectural skeleton;
   - The Graph header includes the live **ADR coverage quality badge**, spotlighting real mediation gaps (`orphan_c4`, `c4_unmediated`, `work_unmediated`) without false red noise from closed history.

```mermaid
flowchart LR
    subgraph Entry["Three Equal Entry Points"]
        E1["Architect (?open=c4:desk)"]
        E2["Developer (Stream -> VRN-280)"]
        E3["Reviewer (External Signal !=)"]
    end

    subgraph Desk["Sliding Desk (left-to-right axis)"]
        S1["Sheet #1: Anchor (never evicted)"]
        SM["Intermediate sheets (... +N)"]
        SF["Active focus (760px / 860px, scroll preserved)"]
        SR["Links rail (cap=7, Work | Architecture)"]
    end

    subgraph Graph["Dual-Lens Graph (key G)"]
        L1["Lens 1: Desk Horizon (Lit Desk Spine + 1-hop + 2-hop)"]
        L2["Lens 2: Layer Map (C4 -> ADR -> OpenSpec -> Tasks -> Diff)"]
    end

    E1 --> S1
    E2 --> S1
    E3 --> S1
    S1 --> SM --> SF --> SR
    SF -.->|"Camera pull-back (G)"| L1
    L1 <-->|"V (position morph)"| L2
    L1 -.->|"Click (attach right) / Shift+Click"| SF
```

**Unified click behavior across all Graph node types:**

- **Click** attaches the node's sheet to the right of the current desk (or focuses it if already open) and returns to the desk without discarding open work.
- **`Shift + Click`** appends the sheet to your trail directly from the Graph without closing the map.
- **Hovering an edge** highlights both endpoints and displays its bidirectional semantic capsule (`ADR-0012 governs -> VRN-280 / <- governed by`).

---

## Related ADRs and Reading

- [ADR-0015: Entry-Agnostic Sliding Desk, Interactive C4, and Dual-Lens Graph](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)
- [ADR-0014: Unified Bidirectional RealityGraph](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)
- [ADR-0012: Risk-Proportional Decision Cockpit](../../adr/ADR-0012-risk-proportional-decision-cockpit.md)
- [ADR-0025: Vernier Craft Philosophy -- No Illusions and Honest Form](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)
- [Dossier: Spatial Hypertext, Trails, and Sensemaking](../../research/spatial-hypertext-trails-and-sensemaking.md)
- [Dossier: Ego-Centric and Stratified Graph Visualization](../../research/ego-centric-and-stratified-graph-viz.md)
- Practical guide: [Working in Sliding Desk](../guide/sliding-desk.md)
