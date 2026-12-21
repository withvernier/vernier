# Spatial Navigation, Sliding Desk, and Dual-Lens Graph

Even the most accurate project map loses its value if the interface forces you to drop context. When you review a tricky change across a dozen flat browser tabs, five minutes later it is hard to remember why you opened tab four or which decision it belonged to. And physics-based force-directed graphs jitter across hundreds of tasks, scrambling node positions every time you open them.

Vernier organizes your workspace around a **Sliding Desk** ([ADR-0015](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)): every related item opens **to the right** of the one you are reading, creating a calm, unbroken trail from left to right.

> [!NOTE]
> For keyboard shortcuts (layout-independent across keyboard layouts), numbered spines, native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`), Stream filter (`/`), and daily workflows, see the [Sliding Desk Guide](../guide/sliding-desk.md).

---

## Start from Any Layer: Architect, Developer, or Reviewer

Different roles enter the project from different angles, yet everyone shares the same left-to-right axis where **moving right always broadens context**:

1. **Architect starting from a component** (clicking a box on the C4 map or opening `?open=c4:desk`):
   - Sheet `#1` (the Anchor) opens the `desk` component with its owned code paths and contracts.
   - The right-hand **Links** rail automatically switches to the **Architecture** lens: code-vs-map conflicts (`!=`), governing ADRs, OpenSpec specs, and only 2-3 active tasks (closed tasks stay folded in one Archive row).
   - Clicking `ADR-0012` places it right beside the component, and pressing `G` pulls the camera up over your path.
2. **Developer starting from a task** in the Stream:
   - The **Links** rail (in the **Work** lens) immediately surfaces the Diff, Plan, owning C4 component, and governing ADR.
   - Opening the Diff and then the ADR puts code and architectural rules side by side without losing your reading position.
3. **Reviewer starting from a flagged external message (`!=`):**
   - The top link highlights the conflicting Diff -- one click slides the code right next to the email quote.
   - Pressing `G` reveals the verification triangle (*message <-> code <-> spec*), and any missing spec slides onto the desk in one click.

Instead of heavy role-specific dashboards or manual toggles, the lens is chosen automatically from the active node (`defaultLensForNode`: tasks, diffs, and signals focus on **Work**, while C4 components, ADRs, and OpenSpec specs focus on **Architecture**), paired with **Kind Lens** filtering, **Working Set** focus, and a collapsed Archive row.

---

## The Desk Metaphor: Numbered Spines, Pinned Anchor, and No Loops

In ordinary multi-column tools, digging four or five hops deep triggers two classic frustrations: **the first sheet silently scrolls off the screen** so you forget what you started investigating, or links bounce you in circles (*Task -> ADR -> Task*).

Sliding Desk prevents both with three simple rules (grounded in spatial hypertext research; see the [sensemaking dossier](../../research/spatial-hypertext-trails-and-sensemaking.md)):

1. **Numbered spines.** Every open sheet carries a numbered spine (`1`, `2`, `3`, ...). Earlier sheets fold cleanly into slim vertical spines along the left edge so you can see your entire trail at a glance and jump back in one click.
2. **A pinned Anchor (Sheet `#1`) that never disappears.** Up to 6 sheets remain active at once so the desk stays fast and readable, but **your starting Anchor is never evicted**. When you open a 7th sheet, the oldest *middle* sheet folds into a compact `... +N` return chip between your Anchor and your active pair.
3. **Trail memory and cycle breaking.** Your open chain is remembered per starting point -- whether you began from a task, a C4 component, a spec, a diff, or an external message. If a link points to something already open in your trail, it shows `<- in trail (#k)` and glides back to that existing sheet instead of opening a duplicate.

---

## Calm Craft: Built for Deep Reading

Every sheet and list follows **Quiet Precision** ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)):

- **Comfortable reading widths.** Tasks, plans, ADRs, and specs open at `760px`, system component sheets at `700px`, and code diffs at `860px` so prose and code never feel artificially squeezed.
- **Rock-steady scroll position.** While background agents stream progress or diffs finish loading, your scroll offset stays pinned across every open sheet and the Links column -- no blank flashes, no height jumps, and your manual scrolling always wins.
- **Single-border visual grammar (no card-inside-card clutter).** Collapsible sections inside a sheet share one calm outer border with crisp hairline dividers rather than stacked nested boxes.
- **Soft scrollable edges.** Vertically scrollable lists (Stream, reading sheets, menus, and settings) gently fade at their edges so text never clips abruptly.
- **Honest status signals.** Collision warnings appear only when active tasks genuinely overlap on files, and local merges (`A4`) validate live branch state before updating, with clear progress feedback right in the task footer.

---

## Diff Sheet (`DiffSheet`): Reading Order, Plan Drift, and Surviving Mutants

To keep reviewers focused on architectural meaning instead of an alphabetical wall of files, **`DiffSheet`** builds in four cognitive-ergonomics tools ([ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0036](../../adr/ADR-0036-diff-scoped-mutation-gate.md)):

- **`Architectural Flow Order`.** By default, changed files are ordered along architectural layers -- specs and contracts first, then domain core, adapters, UI, and tests -- paired with a toggle to hide generated files (`hideGenerated`).
- **`Intent vs. Diff Drift` banner.** The sheet compares actual touched paths against the approved plan boundaries, surfacing out-of-plan edits (`outOfPlan`) and high-risk unplanned paths (`highRiskOutOfPlan`).
- **Quick filters (`DiffFilterBar`) and `[` / `]` navigation.** Filter pills narrow the diff by risk, plan drift, surviving mutants, or path search, while **`[`** and **`]`** jump cleanly between files from the keyboard.
- **Surviving-mutant summary and inline highlights.** When the isolated `Evaluator` ran with `-mutate` ([ADR-0036](../../adr/ADR-0036-diff-scoped-mutation-gate.md)), the header renders `MutationSummary` (killed/survived/threshold) and highlights each surviving mutant directly on its diff line alongside `l4_mutation_failed` diagnostics.

---

## Interactive Component Sheets and Calm Six-Layer Grammar

Static architecture diagrams go stale because you cannot step from a box into real code and live work. On Vernier's 3-tier system map (`Client -> Core -> Storage`, covering all 24 ADR-governed components), every component is a first-class sheet on your desk:

- Hovering a component highlights its incoming and outgoing contracts plus active task count.
- Clicking it slides open a full component sheet with a live connecting thread, listing owned code paths, clickable neighboring components, governing ADRs, specs, and active tasks.

To keep all six entity types easy to tell apart without rainbow clutter, **90% of every card stays neutral paper**, using restrained accents and subtle shape cues:

| Sheet Type | Visual Cue |
| :--- | :--- |
| **C4 Component** | Calm slate-teal accent, double blueprint border, and monospace header. |
| **ADR** | Violet left edge and compact status pill. |
| **OpenSpec** | Hairline violet border with compact requirement and scenario counters. |
| **Task (`VRN-N`)** | Clean paper sheet with an approval-gate dot (`A1-A4`) and numbered spine. |
| **Diff and Evidence** | Sky accent for diffs, emerald for verified checks, monospace branch and commit. |
| **Signal and Conflict (`!=`)** | The only type with a soft warm/crimson tint and `!=` marker so genuine divergences stand out immediately. |

---

## Reality Graph (`G`, `GraphOverlay`): One Desk, Working-Set, and Node Inspector

Pressing **`G`** does not throw you into a disconnected popup -- it smoothly **pulls the camera back over the same desk**, preserving your left-to-right mental map. Auto-lens selection (`defaultLensForNode`) adapts focus to the active node, while `GraphOverlay` brings together four views (`Horizon`, `Waves`, `C4 Layers`, `HTTP`; switch views with **`V`**, keeping **`Tab`** reserved for standard keyboard focus):

1. **Horizon view (default) + `Working-Set` Dual Projection ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md)):**
   - Left: your open sheet chain `[1] [2] [3]` highlighted by a continuous lit spine;
   - Center: your active sheet;
   - Right: direct neighbors (matching the Links rail 1-to-1, capped at 7 items for calm working memory) plus 2nd-hop governing ADRs and OpenSpec specs on touched C4 components;
   - Background nodes fold into a hidden-count badge; when no active work or pinned seeds exist, the canvas renders an honest `no_seeds` empty state with a 1-click switch to the full graph.
2. **C4 Layers, Waves, and HTTP views:**
   - Five clean vertical columns from left to right (`C4 Components -> ADRs -> OpenSpec -> Active Tasks -> Diff / !=`), plus causal wave traces and the HTTP route map;
   - Closed tasks collapse into quiet archive counters while your open trail stays illuminated across the full architecture;
   - The header includes the live ADR coverage badge to highlight genuine governance gaps without noise from closed history.
3. **Right-hand `Node Inspector` (`340 px`) with `PinnedCodeExcerpt`, `pan/zoom`, and `floating HUD`:**
   - Selecting any node opens **`GraphNodeInspector`** (`340 px` wide) on the right with entity details, a Working-Set pin toggle, linked contracts, and **`PinnedCodeExcerpt`** (pinned real source code right inside the inspector);
   - The canvas supports smooth **`pan/zoom`** (drag panning, wheel/button zoom, reset to 100%) and a compact **`floating HUD`** showing zoom level and Working-Set controls.

```mermaid
flowchart LR
    subgraph Entry["Three Equal Entry Points"]
        E1["Architect (C4 Component)"]
        E2["Developer (Stream -> Task)"]
        E3["Reviewer (External Signal !=)"]
    end

    subgraph Desk["Sliding Desk (left-to-right axis)"]
        S1["Sheet #1: Anchor (never evicted)"]
        SM["Folded spines (... +N)"]
        SF["Active sheet (760px / 860px, DiffSheet)"]
        SR["Links rail (auto-lens defaultLensForNode)"]
    end

    subgraph Graph["GraphOverlay (key G · pan/zoom + floating HUD)"]
        L1["Working-Set + Horizon (BFS 1-hop + 2-hop ADR/Spec)"]
        L2["C4 Layers / Waves / HTTP"]
        NI["Node Inspector (340 px + PinnedCodeExcerpt)"]
    end

    E1 --> S1
    E2 --> S1
    E3 --> S1
    S1 --> SM --> SF --> SR
    SF -.->|"Camera pull-back (G)"| L1
    L1 <-->|"V (switch view)"| L2
    L1 --- NI
    L1 -.->|"Click (attach right) / Shift+Click"| SF
```

**Consistent click behavior in the Graph:**

- **Click** attaches the node's sheet to the right of your desk (or focuses it if already open) and zooms back in without wiping your open trail.
- **`Shift + Click`** appends the sheet to your trail without closing the map.
- **Hovering an edge** highlights both nodes and shows its plain bidirectional label (*"ADR-0012 governs -> task / <- governed by"*).

---

## Related Reading

- Guide: [Working in Sliding Desk](../guide/sliding-desk.md)
- Concepts: [Unified Reality Graph and Decision Coverage](reality-graph.md), [How Vernier Works](overview.md)
- Architecture decisions: [ADR-0015 (Sliding Desk and Dual-Lens Graph)](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0014 (Reality Graph)](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0012 (Decision Cockpit)](../../adr/ADR-0012-risk-proportional-decision-cockpit.md), [ADR-0025 (Calm Craft Philosophy)](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0034 (Diff Flow and Intent vs. Diff Drift)](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0036 (Diff-Scoped Mutation Gate)](../../adr/ADR-0036-diff-scoped-mutation-gate.md), [ADR-0045 (Working-Set Dual Projection)](../../adr/ADR-0045-working-set-dual-projection-graph.md)
- Research: [Spatial Hypertext and Trails](../../research/spatial-hypertext-trails-and-sensemaking.md), [Graph Visualization](../../research/ego-centric-and-stratified-graph-viz.md)
