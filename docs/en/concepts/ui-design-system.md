# Vernier UI Concepts and Design System



> Document version: `v0.5.2+`

> Core aesthetic: **Quiet Precision** (Engineer's Drafting Table, [ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md))



---



## 1. Interface Philosophy



Vernier is neither a task tracker nor a chat wrapper -- it is an **engineering decision cockpit** for supervising multiple parallel AI coding agents. The primary hazard for the operator in such a tool is **decision fatigue and loss of spatial context**. Every UI decision obeys four strict rules:



1. **Calm surfaces, meaningful accents.** All chrome, utility borders, lists, and cards stay deliberately neutral. Color appears only where a decision is needed (`A1-A4`), an architectural boundary matters (`C4`), or an explicit risk/status signal demands attention.

2. **Context stays adjacent.** You never jump to another page and lose your queue or diff. Related items slide in as neighboring paper sheets along a horizontal strip and stay visually tethered to their origin.

3. **Keyboard equals mouse.** Every recurring action has a single-key shortcut (`A`, `R`, `E`, `D`, `P`, `S`, `B`, `G`, `M`, `O`, `[`, `]`, `W`) displayed directly on the active control rather than hidden deep in menus.

4. **Honest system state.** The Merge button never pretends to be instant, path conflicts and blockers are never tucked into tiny tooltips, and background operations report live progress on their own card without freezing neighboring sheets.



---



## 2. Spatial Model: Sliding Desk



```mermaid

flowchart LR

  Canvas["Canvas (--canvas, dot grid)"] --> Stream["Sheet 1: Stream"]

  Stream -. "DeskFlowLines (Bezier curve)" .-> Task["Sheet 2: Task Sheet"]

  Task -. "Linked sheet" .-> Diff["Sheet 3: Diff / Spec / Document"]

  Diff --> Rail["Right Links Rail (Graph / ADR / Conflicts)"]

  Canvas -. "Over blurred desk" .-> Overlays["5 overlays: Chat (M) | Today (S) | Knowledge (B) | Graph (G) | Expose (O)"]

  macOS["Native macOS Spotlight (Ctrl+Opt+Space / Opt+Cmd+K)"] -. "window.__vernierSpotlight" .-> Task

```



### Sheet and Spine Principles



- **Sticky Spines:** Once 3 or more sheets are open, earlier sheets fold into slim vertical spines at the viewport edges; clicking any spine expands it immediately without reloading data.

- **Spatial Connections (`DeskFlowLines`):** On desktop viewports (`>= 860px`), smooth Bezier curves connect the active Stream row to its open task sheet and child sheets (diff, specification, document).

- **Unified Task Sheet Anatomy:**

  1. Header: task key, status, priority/risk, workspace menu (`AgentWorkspace` with editor selector, Finder, Terminal, Ghostty, Sublime Merge, and copy-path), close button.

  2. Brief -- always first, never buried behind tabs.

  3. Five uniform neutral collapsible cards: **Plan**, **Result**, **Checks**, **Changed files**, **History**.

  4. Safety caliper (`VernierCaliperBar`): renders path collisions as a dedicated red card with one-click navigation, while keeping neutral `C4` boundaries on a separate row without visual mixing.

  5. Unified bottom footer with the primary action (or split **Merge** button + worktree cleanup menu) and return-for-rework action.

  6. Threads and comments at the bottom of the sheet with no extra outer wrapper box.



---



## 3. Surface and Depth System (OKLCH)



All 12 themes (5 light: `Alabaster`, `Vellum`, `North`, `Sage`, `Rose`; 7 dark: `Graphite`, `Midnight`, `Forest`, `Espresso`, `Velvet`, `Nord`, `Obsidian`) are authored in perceptually uniform **OKLCH** ([`globals.css`](../../../web/src/styles/globals.css), [`themes.css`](../../../web/src/styles/themes.css), [`themes-extended.css`](../../../web/src/styles/themes-extended.css)).



| Layer | Token | Role in Light Themes | Role in Dark Themes |

| :--- | :--- | :--- | :--- |

| **0. Desk** | `--canvas` | Warm/cool paper (`L ~ 0.95-0.97`) + subtle dot grid | Deep matte backdrop (`L ~ 0.14-0.16`) |

| **1. Sheet** | `--surface` | White/bright sheet (`L ~ 0.99-1.00`) with hairline `--border` | Elevated panel (`L ~ 0.19`) |

| **2. Group** | `--surface-subtle` | Nested neutral cards and inputs (`L ~ 0.93-0.95`) | Recessed inner layer (`L ~ 0.23`) |

| **3. Feedback** | `--surface-hover` | Hover highlight on rows/controls (`L ~ 0.91-0.93`) | Hover highlight (`L ~ 0.27`) |



Borders follow three steps (`--border-subtle`, `--border`, `--border-strong`), and text follows three steps (`--foreground`, `--foreground-secondary`, `--muted-foreground`), always meeting or exceeding WCAG AA+ contrast.



---



## 4. Semantic Color Coding (`A1-A4`, `C4`, Statuses) and Theme Adaptation



### Invariant: Recognizable Semantics + Active Theme Harmony



Color coding must never sit "on top of" a theme as clashing neon pills -- it adapts to the temperature, chroma (`C`), and lightness (`L`) of every one of the 12 themes while keeping each gate instantaneously recognizable:



| Level / Layer | Tokens | Base Hue Family (OKLCH) | Meaning in UI |

| :--- | :--- | :--- | :--- |

| **A1 -- Clarification** | `--l1-{bg,border,fg,bar}` | Sky / Glacial (`192-246`) | Agent questions with options, scoping, and proposal intake |

| **A2 -- Plan & Acceptance** | `--l2-{bg,border,fg,bar}` | Violet / Plum (`286-310`) | Plan approval (CP1) and part acceptance with diffs and evidence (CP2) |

| **A3 -- Critical Gate** | `--l3-{bg,border,fg,bar}` | Amber / Honey (`62-80`) | Irreversible actions, escalations, test-guard waivers, high risk |

| **A4 -- Integration** | `--l4-{bg,border,fg,bar}` | Emerald / Sage (`145-162`) | Verified merge into `main` (fast-forward / 3-way) |

| **C4 -- Architecture** | `--c4-{bg,border,fg,bar}` | Drafting Slate-Teal (`168-220`) | C4 component boundaries, traces, and architecture badges |



### Adaptation Rules Across Four Theme Families



1. **Light neutral and cool** (`Alabaster`, `North`, `Sage`): crisp mineral tints with low background chroma (`C ~ 0.016-0.028`) and legible foregrounds (`L ~ 0.37-0.44`).

2. **Light warm** (`Vellum`, `Rose`): hue shifted gently warmer with softened chroma so badges rest naturally on cream and blush paper without visual harshness.

3. **Dark soft and atmospheric** (`Graphite`, `Forest`, `Espresso`, `Velvet`, `Nord`): translucent fills (`14-17%` alpha) with muted chroma tuned to each theme palette (arctic tones in `Nord`, warm caramel/olive in `Espresso`, soft plum in `Velvet`).

4. **Dark high-contrast** (`Midnight`, `Obsidian`): brighter foreground text (`L ~ 0.83-0.87`) and firmer borders (`32-36%` alpha) against deep backgrounds.



### Strict Implementation Rule (Zero Hardcoded Colors)



No UI component (`TodayShiftChart`, `TodayShiftOverlay`, `DeskCommands`, `GraphOverlay`, `MermaidBlock`, [`DesignSystemView`](../../../web/src/features/design-system/design-system-view.tsx)) may use raw `#hex` colors or fixed Tailwind color utilities (`emerald-*`, `amber-*`, `sky-*`, `violet-*`). Every badge, chart series, gradient, icon, and diagram reads strictly from active theme CSS variables (`--l1..l4-*`, `--c4-*`, `--success/warning/danger/info-*`, `--primary*`).



General statuses (`--success-*`, `--warning-*`, `--danger-*`, `--info-*`) and diff tints (`--diff-add-*`, `--diff-del-*`) remain separate from the `A1-A4` gate scale and follow the exact same theme-adaptation rules.



---



## 5. Adopted `--primary` Standard: Warm Graphite



In the default light themes, Vernier moved away from flat near-black primary fills (`L ~ 0.19`) that made Approve, Merge, and active chips look like heavy black blocks on paper. The adopted standard is **Warm Graphite**:



- **Alabaster (default light theme):**

  - `--primary: oklch(0.36 0.010 260)`

  - `--primary-hover: oklch(0.43 0.012 260)`

  - `--primary-foreground: oklch(0.985 0.002 85)`

- **Vellum (warm paper theme):**

  - `--primary: oklch(0.36 0.028 58)`

  - `--primary-hover: oklch(0.43 0.030 58)`

- **Other light themes (`North`, `Sage`, `Rose`):** maintain matching lightness (`L ~ 0.35-0.38`) within their own hue family so switching presets preserves consistent visual weight on primary actions.



**Why Warm Graphite:** a restrained charcoal graphite (`~#3b3d42`) keeps text contrast around ~10:1 (WCAG AAA), unmistakably signals primary calls to action, avoids eye fatigue during long review sessions, and never competes with `A1-A4` or `C4` semantic colors.



---



## 6. Tactility, Typography, and Motion



- **Keycap Buttons (`Button`):** consistent height scale (`xs`, `sm`, `default`), crisp 1px edge, subtle `active:scale-[0.98]`, and directional split-button dividers (`border-r-0` left + `border-l-*` right so divider color never bleeds onto the outer border).

- **Primitives:** `@base-ui/react` (`Tabs`, `Menu`, `Dialog`, `Tooltip`) without legacy Radix wrappers; Stream and Spotlight lists enforce steady, uniform row heights.

- **Typography:** system sans-serif for prose and headings; monospace strictly for task keys (`VRN-NNN`), branches, SHAs, file paths, counters, and chart axes (`tabular-nums`).

- **Motion:** single easing curve `--ease-silk: cubic-bezier(0.22, 1, 0.36, 1)` (120-260ms) with full `prefers-reduced-motion` support.



---



## 7. Five Overlays and the Native macOS Shell



1. **Coordinator Chat (`M`):** left session rail with uniform rows, main message stream with Action Cards, and an upward-expanding bottom live agents dock. Settings live in the top-bar `GlobalSettingsDialog`, not inside chat.

2. **Today (`S`, `TodayShiftOverlay`):** live shift summary -- 4 KPI cards, responsive 1:1 SVG chart of concurrent agents and commit pace (+-5 min window) with mouse/slider scrubbing, hourly delivery table, and friction card.

3. **Knowledge (`B`, `KnowledgeSheet`):** unified catalog of OpenSpec specs, ADRs, C4 components, notes, and local hybrid search (PostgreSQL 17 BM25 + vector index).

4. **Reality Graph (`G`, `GraphOverlay`):** 4 modes (`Horizon`, `Waves`, `C4 Layers`, `HTTP`), Archify tools (`Upstream / Downstream / Both` BFS, `Route Probe A -> B`, `Kind Lens`, pinned code snippets).

5. **Exposé (`O`):** overview grid of all open sheets for instant switching.

6. **Native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`):** dark non-activating panel above any window with WindowServer vibrancy blur, cleanly clipped 9-slice `maskImage` (`18pt` corner radius), filter tabs, and right-hand preview pane; the duplicate browser `Cmd+K` overlay has been removed.



---



## Related Reading



- [Spatial Navigation and Sliding Desk](spatial-navigation.md)

- [Working in Sliding Desk](../guide/sliding-desk.md)

- [Sliding Desk Web UI Engineering Guide](../../dev/web-ui.md)

- [ADR-0025: Calm Craft Philosophy](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)

- [ADR-0028: Localization and Multilingual Docs](../../adr/ADR-0028-i18n-and-multilingual-docs.md)

- [ADR-0029: Control Level and A0-A4 Gates](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)
