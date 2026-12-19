# Unified Bidirectional RealityGraph and ADR Mediation (ADR-0014)

In an active engineering repository, C4 components, Architecture Decision Records (ADRs), OpenSpec specifications, hundreds of tasks, commit diffs, and external signals coexist simultaneously. Without one unified relation model, the interface fragments into disagreeing lists, mega-hub hairballs, and misleading hints.

This document explains the **Unified Bidirectional RealityGraph (`RealityGraph`)** defined in [ADR-0014](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md): its ontology, four epistemic edge tiers, **ADR mediation** (`19/19` governed C4 components), AST Reflexion integration, Graph Firewall, anti-hub pruning, and the built-in HTTP route registry.

---

## Problems `RealityGraph` Solves

Auditing a live Vernier database revealed four systemic failure modes common to engineering graphs:

1. **Parser Sync Drift:** When the Links rail, Graph overlay, and Document sheet compute neighbors through separate ad-hoc logic, users see three conflicting pictures of the same repository.
2. **Loss of Structural Metadata:** The server already stores `components`, `traces`, AST `reflexion` reports, ADR `affects_c4` / `capabilities`, `part.inputs[]`, and `GET /api/claims`, yet naive regex matching over text (`VRN-N`, `ADR-NNNN`) discards ~85% of structural edges.
3. **Mega-Hub Hairballs:** Core components (`desk`, `c4`) and foundational ADRs (`ADR-0004`) accumulate 100+ closed tasks, while maintenance aggregator tasks collect dozens of outgoing references and crowd out active work.
4. **False Completeness and False Red Noise:** Padding empty states with unrelated documents or lighting up closed historical tasks as red conflicts erodes trust in navigation ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

`RealityGraph` (`web/src/lib/reality-graph.ts`) solves these as the **single deterministic source of truth for relations** across every Desk view (recomputing in `<5 ms` in the browser at `<1000` nodes with no separate graph database).

---

## Ontology: 8 Node Kinds Across 5 Orthogonal Layers

The `GraphNodeId` address space covers exactly 8 node kinds grouped into 5 context layers (`ContextLayer`):

| Layer (`ContextLayer`) | Node Kinds (`NodeKind`) | Address (`GraphNodeId`) | Source of Truth |
| :--- | :--- | :--- | :--- |
| **`boundary`** | `c4_component` | `c4:<component_id>` | `openspec/architecture.yaml` (4 containers, 19 components, `code[]`, `capabilities[]`, `relations`, 44 `traces`) |
| **`intent`** | `adr`, `openspec` | `adr:ADR-NNNN`, `spec:<capability>` | Frontmatter across 29 ADRs (`affects_c4`, `capabilities`) and 6 baseline OpenSpec specs (`REQ-*` and `SCN-*` attach as edge anchors) |
| **`work`** | `task`, `plan` | `task:VRN-N`, `plan:VRN-N` | Tasks, `task.parent`, `task.superseded_by`, versioned plans with parts `R1..Rn` and `paths[]` |
| **`proof`** | `diff` | `diff:VRN-N` | Diffs, `test-guard`, `scenario_evidence`, `git_proof`, server-computed `RiskProfile` |
| **`signal`** | `signal`, `claim` | `signal:msg-<id>`, `claim:<uuid>` | Quarantined `message_provenance` entries and `GET /api/claims` ([ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md)) |

---

## Four Epistemic Edge Tiers (`EpistemicTier`)

Vernier never renders unlabeled edges or synthetic LLM probabilities. Every edge carries a **direction**, **bidirectional labels** (`forwardLabel` for developers / `reverseLabel` for architects, such as *"constrained by"* <-> *"implemented in task"*), a deduplicated **`reasons[]`** array, and one strict **epistemic tier**:

| Priority | Tier (`EpistemicTier`) | Marker | Base Weight | What Belongs Here |
| :---: | :--- | :---: | :---: | :--- |
| 1 | **`conflict`** | `!=` | `1.60` | **Actionable current issues only:** AST `Reflexion.divergences` / `absences`, failed or missing `scenario_evidence`, `claim_evidence(relation='contradicts')`, unmediated `C4 <-> OpenSpec` gaps without ADR, active unfinished tasks bypassing ADR, live `concurrent_touch` collisions, and direct OOB commits. Closed historical tasks **never** generate red noise. |
| 2 | **`verified`** | `ok` | `1.20` | Confirmed `git_proof`, passing `scenario_evidence` pinned to `code_sha`, `Reflexion.convergences`, current observations with a valid `input_digest`, accepted operator decisions. |
| 3 | **`declared`** | `declared` | `1.00` | Declarations in validated artifacts and DB rows: `architecture.yaml`, ADR and `proposal.md` frontmatter, `task.parent`, `superseded_by`, `part.inputs[]`, `unblocks`, `promotes_to_draft`. |
| 4 | **`inferred`** | `?` | `0.35-0.45` | Textual mentions (`mentions`), quarantine hints (`suggested_task_id`), unverified or stale (`stale_input`) claims. Suppressed whenever a stronger structural edge already exists. |

---

## ADR Mediation, `adr_mediation` Ratchet, and Graph Quality Coverage Badge

The link between the structural `boundary` layer (C4) and the behavioral `intent` layer (OpenSpec) is explicitly **mediated by accepted ADRs**:

- **19/19 governed C4 components:** All 19 components in `openspec/architecture.yaml`, all 49 `component <-> capability` pairs, and all 6 baseline OpenSpec specifications are governed by accepted ADRs (`ADR-0001..ADR-0029`, with zero orphan or unmediated components).
- **`adr_mediation` check and ratchet (`adr_mediation_ratchet`):**
  - `vrn agent spec validate` reports `adr_mediation` (`components_governed`, `components_proposed_only`, `components_unmediated`, `pairs_unmediated`, `specs_unmediated`, `changes_unmediated`) and returns `ok: true` only when mediation is clean.
  - `vrn doctor` runs `checks.adr_mediation` as part of workspace health.
  - The new-component ratchet (`checkNewComponentADRRatchetGit`) prevents introducing a new C4 component into `openspec/architecture.yaml` without a governing ADR.
- **Graph quality coverage badge and gap spotlight (`G`):** The **Graph** overlay header displays a live ADR architecture coverage badge. Clicking it spotlights any remaining gaps across three concrete classes:
  - `orphan_c4` -- C4 component with no governing ADR;
  - `c4_unmediated` -- `C4 <-> OpenSpec` link lacking a shared mediating ADR;
  - `work_unmediated` -- active unfinished task touching a component without ADR linkage (closed history stays quiet).

---

## Software Reflexion Models: Code Checked Against C4 Automatically

Following classic **Software Reflexion Models** (Murphy, Notkin & Sullivan, FSE 1995 / IEEE TSE 2001; see [Research Dossier](../../research/reality-graph-reflexion-and-provenance.md)), architectural diagrams become actionable when mechanically reconciled against actual source imports:

- **Code-to-component mapping (`touches_component`)** uses deterministic longest-prefix matching of `paths[] ∩ component.code[]` following `internal/openspec/reflexion.go`, weighted by overlap share `pathShare = |paths ∩ comp.code| / |paths|`.
- **Reflexion reports** compare declared `architecture.yaml` relations against Go/TypeScript AST imports and classify every edge into:
  - `convergences` (code matches C4) -> **`verified`** edge;
  - `divergences` (code calls an undeclared/forbidden component) -> **`conflict` (`!=`)** edge with `file:line`;
  - `absences` (declared C4 relation missing in code) -> **`conflict` (`!=`)** edge.

As a result, opening a diff for `VRN-280` automatically reveals a trusted 2-hop bridge -- `diff -> paths[] -> c4:ui-desk -> affects_c4 -> ADR-0012` -- even if `ADR-0012` was never mentioned in the task prose.

---

## Graph Firewall: Preventing Transitive Contamination

Every `RealityGraph` edge inherits the 2D-IFC labels from [ADR-0013](../../adr/ADR-0013-external-ingress-provenance-and-claims.md): `integrity: "trusted" | "untrusted"` and `confidentiality: "public" | "private"`. Three strict rules hold at the graph layer:

1. **No transitive crossover:** Trusted 2-hop bridges **never** traverse nodes with `integrity = "untrusted"` or `inferred` edges (`mentions`, `suggested_for`). An external AI bot cannot fabricate a structural link between two C4 components or rewrite task constraints by naming them in one email.
2. **Principal-scoped filtering:** Private messages, claims, and disputes are stripped server-side on `/api/state` and `/api/claims`: agent projections never surface even an indirect `conflict !=` edge backed solely by private evidence.
3. **Single promotion elevator:** External `signal` / `claim` nodes enter `verified` / `conflict` only through **Verify / Dispute** (`claim_evidence` with `input_digest`), and enter `declared` only through **Use** (`promotes_to_draft`) followed by normal A2/A4 approval.

```mermaid
flowchart LR
    subgraph Trusted["Trusted Zone (2-hop bridges allowed)"]
        DIFF["diff:VRN-280 (proof)"]
        C4["c4:ui-desk (boundary)"]
        ADR["adr:ADR-0012 (intent)"]
        SPEC["spec:mail (intent)"]
        REF["AST Reflexion"]
    end

    subgraph Quarantine["Quarantine (Graph Firewall)"]
        SIG["signal:msg-42 (untrusted)"]
        CLM["claim:uuid (unverified ?)"]
    end

    DIFF -->|"touches_component (longest-prefix)"| C4
    C4 -->|"affects_c4 (declared)"| ADR
    C4 -->|"capabilities (declared)"| SPEC
    REF -->|"convergence (ok) / divergence (!=)"| C4
    DIFF -.->|"Trusted 2-hop bridge via c4:ui-desk"| ADR

    SIG -->|"suggested_for (inferred ?)"| DIFF
    SIG -->|"origin (inferred ?)"| CLM
    CLM -.->|"Verify / Dispute -> evidence (ok / !=)"| DIFF
```

---

## Anti-Hub Pruning and "Monotonic Forward Completeness"

To keep the graph legible across hundreds of closed tasks and high-degree hubs, neighbor ranking around the focused node `u` and open trail `T` combines Degree-of-Interest (Furnas), Adamic-Adar damping, and MMR diversification ([Graph Visualization Dossier](../../research/ego-centric-and-stratified-graph-viz.md)):

```text
Score(v | u, T) = EpistemicWeight(e)
                * HopFactor
                * EdgeSpecificity(u, e)
                * UrgencyAndFreshness(v)
                * (1 + LayerGain(v, L_covered))
```

How each factor works:

- **Trusted 2-hop bridge allowlist:** Only transparent bridges carrying an explicit `viaLabel` (*"via desk"*) are synthesized: `task/diff -> c4 <- adr`, `task/diff -> c4 -> openspec`, `adr/openspec <-> c4 <- active_task`, `c4 <- diff <- claim(contradicted)`.
- **Mega-hub damping:** 2-hop bridges are divided by `log2(2 + activeDeg(m))` (Adamic-Adar), `touches_component` scales by `pathShare`, and aggregator maintenance tasks (`out-degree > 15`) receive a `x0.15` penalty and a rollup badge.
- **Archive decay without architecture decay:** Active and awaiting-decision tasks (`A3-A4`: `1.50`, `A1-A2`: `1.30`, in-progress: `1.10`) always outrank finished (`0.45 * decay(14d)`) and closed (`0.15 * decay(7d)`) items, while old history collapses into one Archive row. Accepted **ADRs, OpenSpec specs, and C4 components never decay with age**.
- **Completeness boost (`LayerGain = +0.35`):** Nodes from a layer not yet covered in the open trail (`layer(v) not in L_covered`) earn a bonus so every step to the right broadens understanding (for example, Diff -> C4 -> ADR) rather than repeating the same slice.

### Normative Prohibitions of ADR-0014

1. **Never** pad *"Related to..."* lists with unrelated documents -- show an honest empty state when zero relations exist.
2. **Never** silently fall back to `docs[0]` when a document is missing -- display an explicit missing-document state with the requested path.
3. **Never** maintain more than one relation parser in the frontend.
4. **Never** inject probabilistic LLM embedding edges into the core Links rail without a verifiable primary source.

---

## HTTP Interface Registry

Open **Graph** (`G`) and select the **HTTP** tab. Filter by method, path fragment, or both (for example `GET /items`), and expand any row to inspect handlers, callers, and traces. Click **Refresh** to re-analyze the current workspace. The backing endpoint `GET /api/graph/http` is strictly operator-only.

From the terminal, the same registry runs locally. Passing `-base` compares working-tree files against a commit tree, including uncommitted local edits:

```sh
vrn agent code http -dir .
vrn agent code http -dir . -snapshot fixtures/routes.json -base HEAD
```

Both modes look for `.vernier/http-routes.json` by default (optional). Paths passed to `-snapshot` are resolved relative to the project root. Provide a JSON array of route registrations up to 8 MB, without query parameters or user data:

```json
[
  {"method":"GET","path":"/items/:id"},
  {"method":"HEAD","path":"/items/:id","autoHead":true},
  {"method":"HEAD","path":"/health"}
]
```

Set `autoHead` only for confirmed automatic `HEAD` registrations; the registry merges such `HEAD` entries with `GET` when no standalone `HEAD` handler exists. Snapshot entry indices start at 1. `code_only` and `snapshot_only` highlight divergences; without a snapshot, code-discovered routes report status `code`.

The static analyzer reads explicit Fastify, Go `ServeMux`, and Huma route registrations alongside JS/TS `fetch`, `axios`, and Fastify `inject` calls. For Fastify it recognizes `Fastify()` factory calls, `FastifyInstance` parameters, and the `fastify` identifier. `:id` and `{id}` templates match whole path segments, with concrete paths taking priority over parameterized ones. External wrappers, plugin prefixes, computed URLs, and implicit types may stay unresolved -- snapshots fill those gaps.

- `routes` lists handlers, explicit types, client calls, and owning C4 components. `consumer: observed` indicates a statically discovered call (live network traffic is not inspected).
- Test calls and C4 `traces` references are reported separately. OpenSpec scenarios attach by test file path and test name; presence of a reference does not assert that the test passed.
- `dynamic` captures unresolved call sites. Inspect `coverage` and `warnings` before assuming an endpoint has no clients.
- `changes` lists added, removed, and modified method/path pairs along with relation changes. Line breaks and snapshot renumbering do not count as changes. Comparison is capped at 32,768 files and 128 MB of source input.

---

## Related ADRs and Reading

- [ADR-0014: Unified Bidirectional RealityGraph](../../adr/ADR-0014-bidirectional-reality-graph-and-epistemic-edges.md)
- [ADR-0015: Entry-Agnostic Sliding Desk and Dual-Lens Graph](../../adr/ADR-0015-entry-agnostic-sliding-desk-and-dual-lens-graph.md)
- [ADR-0009: `REQ-*`/`SCN-*` Traceability, Ambiguity Linter, and Anti-Decay](../../adr/ADR-0009-spec-traceability-ambiguity-and-decay.md)
- [ADR-0025: Vernier Craft Philosophy -- No Illusions and Zero False Red Noise](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)
- [Dossier: RealityGraph, Reflexion, and Provenance](../../research/reality-graph-reflexion-and-provenance.md)
- [Dossier: Ego-Centric and Stratified Graph Visualization](../../research/ego-centric-and-stratified-graph-viz.md)
- Continue reading: [Spatial Navigation and Dual-Lens Graph](spatial-navigation.md)
