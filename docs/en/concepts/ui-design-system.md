# Vernier UI Concepts and Design System



> Document version: `v0.6.1`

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



All 12 themes (5 light: `Alabaster` (`alabaster`), `Paper` (`paper`), `Nordic Light` (`nordic-light`), `Sage Light` (`sage-light`), `Rose Light` (`rose-light`); 7 dark: `Graphite` (`graphite`), `Midnight` (`midnight`), `Forest` (`forest`), `Espresso` (`espresso`), `Velvet` (`velvet`), `Nord` (`nord`), `Obsidian` (`obsidian`)) are authored in perceptually uniform **OKLCH** ([`globals.css`](../../../web/src/styles/globals.css), [`themes.css`](../../../web/src/styles/themes.css), [`themes-extended.css`](../../../web/src/styles/themes-extended.css)). The `:root` and `.dark` blocks in [`globals.css`](../../../web/src/styles/globals.css) mirror the `alabaster` and `graphite` reference presets.



| Layer | Token | Role in Light Themes | Role in Dark Themes |

| :--- | :--- | :--- | :--- |

| **0. Desk** | `--canvas` | Warm/cool paper (`L ~ 0.95-0.97`) + subtle dot grid | Deep matte backdrop (`L ~ 0.10-0.23`) |

| **1. Sheet** | `--surface` | White/bright sheet (`L ~ 0.985-1.00`) with hairline `--border` | Elevated panel (`L ~ 0.145-0.27`) |

| **2. Group** | `--surface-subtle` | Nested neutral cards and inputs (`L ~ 0.93-0.95`) | Recessed inner layer (`L ~ 0.19-0.31`) |

| **3. Feedback** | `--surface-hover` | Hover highlight on rows/controls (`L ~ 0.91-0.93`) | Hover highlight (`L ~ 0.23-0.35`) |



Borders follow three steps (`--border-subtle`, `--border`, `--border-strong`), and text follows three steps (`--foreground`, `--foreground-secondary`, `--muted-foreground`), always meeting or exceeding WCAG AA+ contrast.



---



## 4. Semantic Color Coding (`A1-A4`, `C4`, Statuses) and Adaptive OKLCH Harmony



### Invariant: Recognizable Semantics + Surface Harmony Across All 12 Themes



Color coding must never sit "on top of" a theme as clashing neon pills -- it adapts to the temperature, chroma (`C`), and lightness (`L`) of every one of the 12 themes (`5` light + `7` dark) while keeping each gate instantaneously recognizable:



| Level / Layer | Tokens | OKLCH Hue Range (foreground `--*-fg`) | Meaning in UI |

| :--- | :--- | :--- | :--- |

| **A1 -- Clarification** | `--l1-{bg,border,fg,bar}` | Sky / Petrol / Glacial (`194-264`) | Agent questions with options, scoping, and proposal intake |

| **A2 -- Plan & Acceptance** | `--l2-{bg,border,fg,bar}` | Violet / Plum / Orchid (`276-330`) | Plan approval (CP1) and part acceptance with diffs and evidence (CP2) |

| **A3 -- Critical Gate** | `--l3-{bg,border,fg,bar}` | Amber / Ochre / Mustard (`64-91`) | Irreversible actions, escalations, test-guard waivers, high risk |

| **A4 -- Integration** | `--l4-{bg,border,fg,bar}` | Emerald / Olive / Mint (`126-176`) | Verified merge into `main` (fast-forward / 3-way) |

| **C4 -- Architecture** | `--c4-{bg,border,fg,bar}` | Drafting Slate-Teal (`166-222`) | C4 component boundaries, traces, and architecture badges |



### Perceptual Surface Mixing (`color-mix` in OKLCH)



Across all 12 themes ([`themes.css`](../../../web/src/styles/themes.css), [`themes-extended.css`](../../../web/src/styles/themes-extended.css), and the `:root`/`.dark` defaults in [`globals.css`](../../../web/src/styles/globals.css)), all 22 background and border tokens -- semantic (`--success-{bg,border}`, `--warning-{bg,border}`, `--danger-{bg,border}`, `--info-{bg,border}`), decision levels (`--l1..l4-{bg,border}`), architecture (`--c4-{bg,border}`), and diff highlights (`--diff-add-{bg,gutter}`, `--diff-del-{bg,gutter}`) -- are mixed perceptually with the active sheet surface:



```css

--info-bg: color-mix(in oklch, var(--surface) 12%, oklch(0.948 0.019 233) 88%);

--info-border: color-mix(in oklch, var(--surface) 12%, oklch(0.846 0.044 233) 88%);

--diff-add-bg: color-mix(in oklch, var(--surface) 14%, oklch(0.948 0.028 142) 86%);

```



Infusing `6-18%` of `var(--surface)` binds every badge fill, hairline border, and diff wash to the active theme's paper or dark canvas instead of stacking raw alpha overlays.



### Per-Theme Hue and Chroma Temperature Tuning



No preset clones the reference `Alabaster` or `Graphite` semantic palette; every theme carries distinct hues (`H`) and chroma (`C`) tuned to its canvas temperature:



1. **Light themes (`5` presets):**

   - **`Alabaster` (`alabaster`):** neutral mineral reference (`--info-fg` `252`, `--warning-fg` `76`, `--success-fg` `155`, `--danger-fg` `22`).

   - **`Paper` (`paper`):** warm tracing-paper palette -- warm ochre (`--warning-fg`/`--l3-fg` `64-65`), muted ink-petrol (`--info-fg`/`--l1-fg` `214-215`, `C ~ 0.082-0.086`), warm olive (`--success-fg`/`--l4-fg` `135-136`), terracotta danger (`--danger-fg` `34`), and warm plum (`--l2-fg` `322`).

   - **`Nordic Light` (`nordic-light`):** cool glacial slate -- crisp glacial blue (`245-246`), cool mustard (`91-92`), pine/mint (`170`), and lingonberry danger (`14`).

   - **`Sage Light` (`sage-light`):** botanical mint-grey -- deep teal-blue (`206-208`), honey-olive (`87-88`), conifer green (`148-150`), and clay red (`30`).

   - **`Rose Light` (`rose-light`):** warm rose-quartz paper -- dusty cornflower (`264-265`), warm amber (`67-68`), sage-teal (`176`), carmine (`8`), and berry orchid (`326`).

2. **Dark themes (`7` presets):**

   - **`Graphite` (`graphite`):** balanced neutral dark reference (`L ~ 0.825-0.865`).

   - **`Midnight` (`midnight`):** deep night blue-slate with crisp electric cyan-cobalt (`226`), cool indigo (`276`), and mint-emerald (`170`).

   - **`Forest` (`forest`):** damp woodland palette -- woodland teal (`204`), moss/pine (`144`), and copper-terracotta (`34`).

   - **`Espresso` (`espresso`):** warm coffee-amber without cold blue cast -- warm patina-petrol (`194`), warm olive (`126`), caramel-amber (`71-72`), and warm terracotta (`36`).

   - **`Velvet` (`velvet`):** twilight indigo (`258`), plum-violet (`314`), jade (`168`), and ruby-rose (`6`).

   - **`Nord` (`nord`):** signature muted arctic frost palette with foreground chroma kept strictly below `Graphite` across all semantic tokens.

   - **`Obsidian` (`obsidian`):** high-contrast OLED black (`--canvas` `L=0.102`, `--surface` `L=0.145`) with luminous crystal semantics (`L ~ 0.865-0.905`, at least `+0.035` brighter than `Graphite`).



### Automated Harmony and Contrast Contract Test



All 12 themes are enforced by [`web/test/theme-semantic-harmony.test.ts`](../../../web/test/theme-semantic-harmony.test.ts):



- asserts complete semantic, `L1-L4`, `C4`, and diff token coverage across all 12 presets, `:root`/`.dark` parity with `alabaster`/`graphite`, cascade specificity, and the `<= 600`-line cap per CSS file;

- verifies that every `-bg`, `-border`, and `--diff-*` token uses `color-mix(in oklch, var(--surface) ..., oklch(...) ...)`;

- enforces pairwise hue differentiation (`>= 45°` combined spread across five primary `--*-fg` tokens), per-theme temperature bounds, muted `nord` chroma, and elevated `obsidian` luminance;

- resolves every `color-mix` background against `--surface` and verifies WCAG AA+ contrast (`>= 4.5:1` contract threshold; actual measured minimums `>= 6.8:1` for light themes and `>= 7.7:1` for dark themes).



### Strict Implementation Rule (Zero Hardcoded Colors)



No UI component (`TodayShiftChart`, `TodayShiftOverlay`, `DeskCommands`, `GraphOverlay`, `MermaidBlock`, [`DesignSystemView`](../../../web/src/features/design-system/design-system-view.tsx)) may use raw `#hex` colors or fixed Tailwind color utilities (`emerald-*`, `amber-*`, `sky-*`, `violet-*`). Every badge, chart series, gradient, icon, and diagram reads strictly from active theme CSS variables (`--l1..l4-*`, `--c4-*`, `--success/warning/danger/info-*`, `--primary*`).



General statuses (`--success-*`, `--warning-*`, `--danger-*`, `--info-*`) and diff tints (`--diff-add-*`, `--diff-del-*`) remain separate from the `A1-A4` gate scale and follow the exact same `color-mix` and theme-adaptation rules.



---



## 5. Adopted `--primary` Standard: Warm Graphite



In the default light themes, Vernier moved away from flat near-black primary fills (`L ~ 0.19`) that made Approve, Merge, and active chips look like heavy black blocks on paper. The adopted standard is **Warm Graphite**:



- **Alabaster (default light theme):**

  - `--primary: oklch(0.36 0.010 260)`

  - `--primary-hover: oklch(0.43 0.012 260)`

  - `--primary-foreground: oklch(0.985 0.002 85)`

- **Paper (`paper`, warm paper theme):**

  - `--primary: oklch(0.36 0.028 58)`

  - `--primary-hover: oklch(0.43 0.030 58)`

- **Other light themes (`Nordic Light`, `Sage Light`, `Rose Light`):** maintain matching lightness (`L ~ 0.35-0.38`) within their own hue family so switching presets preserves consistent visual weight on primary actions.



**Why Warm Graphite:** a restrained charcoal graphite (`~#3b3d42`) keeps text contrast around ~10:1 (WCAG AAA), unmistakably signals primary calls to action, avoids eye fatigue during long review sessions, and never competes with `A1-A4` or `C4` semantic colors.



---



## 6. Tactility, Typography, and Motion



- **Keycap Buttons (`Button`):** consistent height scale (`xs`, `sm`, `default`), crisp 1px edge, subtle `active:scale-[0.98]`, and directional split-button dividers (`border-r-0` left + `border-l-*` right so divider color never bleeds onto the outer border).

- **Primitives:** `@base-ui/react` (`Tabs`, `Menu`, `Dialog`, `Tooltip`) without legacy Radix wrappers; Stream and Spotlight lists enforce steady, uniform row heights.

- **Typography:** system sans-serif for prose and headings; monospace strictly for task keys (`VRN-NNN`), branches, SHAs, file paths, counters, and chart axes (`tabular-nums`).

- **Motion:** single easing curve `--ease-silk: cubic-bezier(0.22, 1, 0.36, 1)` (120-260ms) with full `prefers-reduced-motion` support.



---



## 7. Five Overlays, Dialogs, and the Native macOS Shell



1. **Coordinator Chat (`M`):** left session rail with uniform rows, main message stream with Action Cards, and an upward-expanding bottom live agents dock with **`WavePlanPreview`** (`POST /api/waves/plan`). Settings live in the top-bar `GlobalSettingsDialog`, and **`ControlLevelSwitcher`** (`A0 | A1 | A2 | A3 | A4`) stays uncluttered with no top-bar Hedwig badge.

2. **Today (`S`, `TodayShiftOverlay`):** live shift summary -- 4 KPI cards, responsive 1:1 SVG chart of concurrent agents and commit pace (+-5 min window) with mouse/slider scrubbing, hourly delivery table, cognitive oversight (`TodayShiftOversight`: **`Review Fatigue`** telemetry and **`Hedwig`** calibration per [ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md) and [ADR-0043](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)), and **`TodayShiftFriction`** hotspot cards grouped by C4 component with 1-click improvement task creation.

3. **Knowledge (`B`, `KnowledgeOverlay` / `KnowledgeSheet`) and `C4NodeSheet`:** unified catalog of OpenSpec specs, ADRs, C4 components, notes, local hybrid search (PostgreSQL 17 BM25 + vector index), and live cards for all **16 invariants `INV-001..INV-016`** (`KnowledgeInvariantsSection`, [ADR-0044](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)) linking directly to specs and verification tests.

4. **Reality Graph (`G`, `GraphOverlay`):** 4 modes (`Horizon`, `Waves`, `C4 Layers`, `HTTP`), **`Working-Set`** Dual Projection ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md), hidden-node counter and honest `no_seeds` empty state), right-hand **`Node Inspector` (`340 px`, `GraphNodeInspector`)** with **`Code Pin` (`PinnedCodeExcerpt`)**, smooth **`zoom/pan`** with a floating HUD, and Archify tools (`Upstream / Downstream / Both` BFS, `Route Probe A -> B`, `Kind Lens`).

5. **Diff Sheet (`DiffSheet`) and Exposé (`O`):** `DiffSheet` structures review with `Architectural Flow Order`, the `Intent vs. Diff Drift` banner, **`DiffFilterBar`** quick filters, `[` / `]` keyboard stepping, and a surviving-mutant summary with inline line highlights ([ADR-0034](../../adr/ADR-0034-human-oversight-and-diff-flow.md), [ADR-0036](../../adr/ADR-0036-diff-scoped-mutation-gate.md)); Exposé (`O`) provides an overview grid of all open sheets for instant switching.

6. **Dialog keyboard discipline (`DialogContent initialFocus`):** confirmation dialogs **`DeskApproveDialog`** and **`BatchMergeDialog`** pass an explicit `initialFocus` ref to the primary confirm button so **`Enter` confirms and `Esc` cancels** cleanly without touching the mouse.

7. **Native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`):** dark non-activating panel above any window with a dark **`.hudWindow`** backdrop (`NSVisualEffectView`, `material = .hudWindow`, `blendingMode = .behindWindow`, `state = .active`), cleanly clipped 9-slice `maskImage` (`18pt` corner radius), filter tabs, and right-hand preview pane; the duplicate browser `Cmd+K` overlay has been removed.



---



## Related Reading



- [Spatial Navigation and Sliding Desk](spatial-navigation.md)

- [Working in Sliding Desk](../guide/sliding-desk.md)

- [Sliding Desk Web UI Engineering Guide](../../dev/web-ui.md)

- [ADR-0025: Calm Craft Philosophy](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)

- [ADR-0028: Localization and Multilingual Docs](../../adr/ADR-0028-i18n-and-multilingual-docs.md)

- [ADR-0029: Control Level and A0-A4 Gates](../../adr/ADR-0029-control-level-and-a0-a4-gates.md)

- [ADR-0034: Review Fatigue and Diff Flow](../../adr/ADR-0034-human-oversight-and-diff-flow.md)

- [ADR-0036: Diff-Scoped Mutation Gate](../../adr/ADR-0036-diff-scoped-mutation-gate.md)

- [ADR-0043: Hedwig Calibration and Anti-Rubber-Stamp Guard](../../adr/ADR-0043-hedwig-calibration-and-anti-rubber-stamp.md)

- [ADR-0044: `INV-*` Invariants and Holdout Checks](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)

- [ADR-0045: Working-Set Dual Projection](../../adr/ADR-0045-working-set-dual-projection-graph.md)
