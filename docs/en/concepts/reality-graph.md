# Unified Reality Graph and Decision Coverage

In an active codebase, dozens of artifacts evolve at once: code modules, Architecture Decision Records (ADRs), specifications, tasks, commit diffs, and external messages. On most teams, those pieces live in separate tools -- the wiki diagram goes stale in a month, new modules appear without a documented reason, and a reviewer inspecting a diff has no easy way to see which architectural decision it might violate.

Vernier's **Reality Graph** ([ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)) builds one **deterministic map of connections** directly from your repository and local database. Every view -- the Links rail, the Graph overlay, and component sheets -- reads from the same graph (recomputed locally in milliseconds without a separate graph database), so different screens never disagree.

---

## Eight Node Types Across Five Layers

Every node has a unique address and belongs to one of five project layers:

| Layer | Nodes | Source of Truth |
| :--- | :--- | :--- |
| **Boundary (`boundary`)** | C4 component (`c4:<id>`) | `openspec/architecture.yaml`: containers, components, owned code folders, declared relations, and test traces. |
| **Intent (`intent`)** | Decision (`adr:ADR-NNNN`), specification (`spec:<name>`) | ADR headers (which components and capabilities they govern) and baseline OpenSpec specs with requirements and scenarios. |
| **Work (`work`)** | Task (`task:VRN-N`), plan (`plan:VRN-N`) | Tasks, parent/superseded links, and versioned plans with parts `R1..Rn` and allowed file paths. |
| **Proof (`proof`)** | Diff (`diff:VRN-N`) | Code changes, test-tampering checks, isolated verification evidence, Git merge proofs, and risk profiles. |
| **Signal (`signal`)** | External signal (`signal:msg-<id>`), claim (`claim:<uuid>`) | Quarantined incoming messages and extracted claims ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)). |

---

## Four Trust Tiers on Every Edge

Vernier never draws unlabeled arrows or guessed AI similarity scores. Every edge has a direction, clear labels in both directions (for example, *"governed by"* <-> *"implemented in"*), and one of four evidence tiers:

| Priority | Tier | Marker | What Belongs Here |
| :---: | :--- | :---: | :--- |
| 1 | **Conflict** | `!=` | **Actionable current problems only:** code importing an undeclared component, failed tests, a disputed external claim, a component or active task missing an ADR, two active tasks touching the same file, or a direct commit bypassing the workflow. Closed historical tasks never create red noise. |
| 2 | **Verified** | `ok` | Confirmed Git merges, passing isolated scenarios pinned to the exact commit, verified code-to-component imports, current claim checks, and accepted operator decisions. |
| 3 | **Declared** | `declared` | Explicit links in validated files and database records: the architecture manifest, ADR and spec headers, task dependencies, and plan drafts. |
| 4 | **Inferred** | `?` | Weak hints such as plain-text task mentions, quarantine suggestions, or unverified/stale claims. Whenever a stronger structural link exists, weak text mentions stay hidden. |

---

## Why Every Code Component Needs a Documented Decision

A C4 diagram tells you *what modules exist*. An OpenSpec specification tells you *how the system must behave*. An **Architecture Decision Record (ADR)** explains *why that boundary exists and what trade-offs it protects*.

Without an ADR connecting components to specifications, diagrams quietly turn into decoration: future contributors forget why two modules were separated and pull shortcuts across boundaries. In Vernier, the bridge between C4 components and OpenSpec capabilities is **explicitly governed by accepted ADRs**:

- **Complete component coverage and live `INV-*` invariants.** Every managed component (all 24 components and 8 baseline specs in Vernier itself) is backed by 45 accepted ADRs with zero orphan modules, linked to **119 verifiable code-to-test traces**, and guarded by **16 declarative invariants `INV-001..INV-016`** ([ADR-0044](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md)).
- **Automated drift prevention and `INV-*` validation.** Both `vrn agent spec validate` and `vrn doctor` verify full `component <-> ADR <-> spec` coverage, global uniqueness of `INV-001..INV-016`, and real file bindings for `- Test:` / `- Property:` references. Built-in checks also prevent adding a brand-new component to `openspec/architecture.yaml` without linking a governing ADR, stopping undocumented modules from creeping in.
- **Live invariant cards in C4 and Knowledge.** Both the component sheet (`C4NodeSheet`) and the **Knowledge (`B`, `KnowledgeInvariantsSection`)** overlay read `INV-001..INV-016` directly from the OpenSpec catalog and link straight to the governing specs and verification tests.
- **Live coverage badge in Graph (`G`).** The Graph header shows an architecture coverage indicator. Clicking it spotlights only real gaps: a component missing an ADR, a component-to-spec link without a shared ADR, or an active unfinished task touching a component without decision coverage (closed history stays quiet).

---

## Checking Real Code Against the Architecture Map

An architecture diagram stays trustworthy only when real source imports are reconciled against it automatically (known in software engineering as *Software Reflexion Models*; see the [research dossier](../../research/reality-graph-reflexion-and-provenance.md)).

Vernier performs this check mechanically:

1. **Mapping files to components.** Every changed file path in a plan or diff maps deterministically to its owning component in `openspec/architecture.yaml` via longest-prefix directory matching.
2. **Comparing real imports against declared relations.** The analyzer reads actual Go and TypeScript imports from source code and compares them with allowed component dependencies:
   - **Match** -- real code matches the architecture map -> marked **Verified (`ok`)**.
   - **Unexpected dependency** -- code imports a component not allowed by the map -> flagged as **Conflict (`!=`)** with the exact file and line number.
   - **Stale relation** -- the map declares a dependency that no longer exists in code -> flagged as **Conflict (`!=`)** so outdated arrows get cleaned up.

The practical payoff: when you open a code diff for a task, Vernier automatically reveals a trusted two-step bridge -- *Diff -> UI Component -> ADR-0012* -- even if nobody ever typed `ADR-0012` in the task description.

---

## Graph Firewall: Keeping Untrusted Signals Out of Architecture

Quarantined emails and notes live in the same graph so you can inspect them in context, but a strict firewall separates them from architectural truth ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)):

```mermaid
flowchart LR
    subgraph Trusted["Trusted Zone (2-step bridges allowed)"]
        DIFF["Task Diff (proof)"]
        C4["C4 Component (boundary)"]
        ADR["ADR Decision (intent)"]
        SPEC["OpenSpec Spec (intent)"]
        CHK["Code Import Check"]
    end

    subgraph Quarantine["Quarantine (Graph Firewall)"]
        SIG["External Signal (untrusted)"]
        CLM["Claim (unverified ?)"]
    end

    DIFF -->|"touches folder"| C4
    C4 -->|"governed by"| ADR
    C4 -->|"implements"| SPEC
    CHK -->|"matches (ok) / drifts (!=)"| C4
    DIFF -.->|"Trusted bridge via component"| ADR

    SIG -->|"hint (?)"| DIFF
    SIG -->|"quote"| CLM
    CLM -.->|"Verify / Dispute -> evidence (ok / !=)"| DIFF
```

Three strict rules apply across the graph:

1. **No untrusted shortcuts.** Automatic two-step bridges never cross quarantined messages or weak text mentions. An external bot cannot fabricate an architectural link between two components simply by naming them in one email.
2. **Private stays invisible to agents.** Private messages, claims, and disputes are stripped by the server before any agent sees the graph -- an agent never even learns indirectly that a private conflict (`!=`) exists.
3. **Explicit promotion only.** An external claim becomes verified or disputed only through an explicit **Verify** or **Dispute** action, and enters plans or specs only through a draft and normal review (`A2` / `A4`).

---

## Staying Readable at Scale (No Hairballs)

Once a repository accumulates hundreds of closed tasks, a naive graph becomes unreadable noise. Vernier keeps neighbor lists focused with four simple ranking principles (see the [graph visualization dossier](../../research/ego-centric-and-stratified-graph-viz.md) for the full scoring math):

- **Dampening mega-hubs.** Core components and broad rollup tasks linked to dozens of items are automatically weighted down so they do not crowd out your current work.
- **History fades; architecture stays sharp.** Active tasks and waiting decisions always outrank finished work, and old closed tasks collapse into a single Archive row. Accepted ADRs, OpenSpec specs, and C4 components never decay with age.
- **Every step broadens understanding.** Suggestions favor layers not yet open in your trail -- for instance, when you inspect a diff, Vernier lifts the owning component and governing ADR to the top rather than listing ten similar tasks.
- **Zero fake filler.** When an item has zero real links, Vernier shows an honest empty state; when a document is missing, it displays the exact missing path; probabilistic guesses never replace verifiable primary sources ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

---

## Working-Set Dual Projection: Active-Work Focus Without Mutating the Graph

When a repository contains dozens of components, ADRs, and tasks, reviewers rarely need the entire graph at once -- they need the exact slice around active work. Rather than relying on a manual lens toggle or destructive graph filtering, Vernier projects a virtual **Working-Set Dual Projection** on top of the immutable `RealityGraph` ([ADR-0045](../../adr/ADR-0045-working-set-dual-projection-graph.md)):

- **1-hop BFS + 2-hop ADR/OpenSpec expansion.** Starting from the seed nodes, the projection traverses 1 hop and automatically adds 2nd-hop governing ADRs and OpenSpec specs for every touched C4 component (while strictly honoring the `Graph Firewall` -- never bridging across quarantined signals or weak `?` mentions).
- **Auto-seeding from active work.** When no manual pins are set, Working-Set automatically seeds from the open sheet, active unfinished tasks, and their diffs. Operators can also pin or unpin any node directly from the Node Inspector.
- **Hidden-node counter.** Background nodes are never deleted from the underlying model; they fold into a compact hidden-count badge that switches back to the full graph in one click.
- **Honest `no_seeds` empty state.** When there is no active work and nothing is pinned, Working-Set never fills the canvas with arbitrary components -- it displays an honest `no_seeds` empty state with a 1-click button to reveal the full graph (localized across all 9 UI locales).
- **Automatic lens selection.** Both the Links rail and Graph Horizon derive focus automatically from the active node (`defaultLensForNode`: tasks, diffs, and signals focus on work; C4 components, ADRs, and OpenSpec specs focus on architecture).

---

## Built-in HTTP Interface Map

Open **Graph (`G`)** and switch to the **HTTP** tab to search endpoints by method, path fragment, or both (for example `GET /items`), and expand any row to inspect handlers, statically observed callers, tests, and owning C4 components. Click **Refresh** to re-scan the current workspace; the backing endpoint is strictly operator-only.

The same analyzer runs locally from the terminal. Passing `-base` compares working-tree files against a commit, including uncommitted local edits:

```sh
vrn agent code http -dir .
vrn agent code http -dir . -snapshot fixtures/routes.json -base HEAD
```

By default, both modes look for an optional `.vernier/http-routes.json` snapshot (or the relative path passed to `-snapshot`) -- a JSON array of route entries up to 8 MB with no query parameters or user data:

```json
[
  {"method":"GET","path":"/items/:id"},
  {"method":"HEAD","path":"/items/:id","autoHead":true},
  {"method":"HEAD","path":"/health"}
]
```

- Set `autoHead` only for confirmed automatic `HEAD` registrations; when no standalone `HEAD` handler exists, it merges with `GET`. Statuses `code_only` and `snapshot_only` highlight divergences between source code and the snapshot.
- Static analysis recognizes explicit Go HTTP route registrations (`ServeMux` and typed Go routers) and Fastify (`Fastify()`, `FastifyInstance`, `fastify`), alongside JS/TS `fetch`, `axios`, and Fastify `inject` calls. `:id` and `{id}` templates match whole path segments, with concrete paths taking priority over parameterized ones. Snapshots cover dynamic wrappers and plugin prefixes.
- Results separate handlers, client callers (`consumer: observed` means a statically discovered call without inspecting live network traffic), tests, C4 traces, and OpenSpec scenarios (a linked test reference does not assert that the test passed).
- Unresolved dynamic call sites appear under `dynamic`; check coverage and warnings before assuming an endpoint has no clients. Diff `changes` report added, removed, and modified routes (capped at 32,768 files and 128 MB of source input).

---

## Related Reading

- Architecture decisions: [ADR-0014 (Unified Reality Graph)](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md), [ADR-0015 (Spatial Navigation)](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md), [ADR-0009 (Requirement Traceability)](../../adr/ADR-0009-spec-traceability-ambiguity-and-decay.md), [ADR-0025 (Calm Craft Philosophy)](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0044 (`INV-*` Invariants and Holdout)](../../adr/ADR-0044-openspec-invariants-and-holdout-checks.md), [ADR-0045 (Working-Set Dual Projection)](../../adr/ADR-0045-working-set-dual-projection-graph.md)
- Research: [Reality Graph and Architecture Checks](../../research/reality-graph-reflexion-and-provenance.md), [Graph Visualization](../../research/ego-centric-and-stratified-graph-viz.md)
- Next: [Spatial Navigation and Sliding Desk](spatial-navigation.md)
