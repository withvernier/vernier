# Vernier

**English** | [Russian](README.ru.md) | [Docs Portal](https://withvernier.github.io/vernier/) | [Releases](https://github.com/withvernier/vernier/releases)

[![CI](https://github.com/withvernier/vernier/actions/workflows/ci.yml/badge.svg)](https://github.com/withvernier/vernier/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/withvernier/vernier)](https://github.com/withvernier/vernier/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Docs](https://github.com/withvernier/vernier/actions/workflows/pages.yml/badge.svg)](https://withvernier.github.io/vernier/)

**Vernier** is a local-first Spec-Driven Development (SDD) harness and **Sliding Desk Decision Cockpit** for agentic software engineering. It links every task, approved plan, isolated Git worktree diff, architectural graph, and cryptographic check proof in one local workspace backed by PostgreSQL 17.

- **Local-first and loopback-only:** runs on `127.0.0.1` with local PostgreSQL 17 over a Unix socket and embedded PostgreSQL 17 hybrid RAG + local Okapi BM25 fallback ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)); no external SaaS or search daemon required.
- **Sliding Desk Decision Cockpit (9 locales):** inspect proposals, part-level diffs, evidence, and linked decisions in a browser, CLI, or the native macOS `Vernier.app`, with 9 UI locales (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) enforced by an automated parity gate ([ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md)), sheet scroll preservation across live updates, and wider default sheets ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).
- **Control Level A0-A4 and Chief Coordinator:** unified `control_level` (`a0 | a1 | a2 | a4`) with visible `gate_decision` cards, non-delegable human-only `A3` invariant, and 1-click override / veto / undo ([ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md)); Chief Coordinator streams live turns over operator SSE (`/api/coordinator/chief/stream` with `after_seq` reconnect) and supports real turn cancellation (`POST /api/coordinator/chief/turns/{id}/cancel`).
- **ADR-mediated `RealityGraph` and reflexion ratchet:** maps tasks, OpenSpec requirements, 19 C4 components, code, and verified external claims with a Graph Firewall, ADR mediation checks, and `vrn agent arch check -reflexion -strict` + erosion ratchet.
- **Isolated Git worktrees and contactless merge:** every agent run works in its own worktree guarded by 5-event hooks, server-side `check-write`, read-only `tree_sha` evaluation (`vrn agent evaluate`), and AST test protection (`vrn agent test-guard`); one-click fast-forward or 3-way merge validates per-task `updated_rev` and live Git pins (`merge_rev_check.go`) with an explicit merging state in the task footer.

[Documentation Map](docs/README.md) | [CLI Reference](docs/agent.md) | [Changelog](CHANGELOG.md) | [Release Guide](docs/guide/release.md) | [Presentation (PDF)](output/pdf/vernier-presentation.pdf)

## Quick Start

### 1. Install verified release binaries (macOS / Linux)

Download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), inspect it, and run it. It verifies SHA-256 checksums against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
```

### 2. Try the interactive demo workspace

Launch an isolated sandbox repository with zero manual PostgreSQL setup (uses local PostgreSQL 17 or downloads a SHA-256-verified portable runtime on demand):

```sh
vrn demo --open
```

### 3. Install the native macOS app or build from source

Requires Go 1.26.10+, Bun 1.2+, Git 2.38+, and Make:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# Build CLI and local server (bin/vrn, bin/vrn-agent, bin/vrn-desk)
make build
./bin/vrn setup --install-bin

# Optional (macOS): build self-contained Vernier.app (UI + binaries + PG17) into /Applications
make macos-install
```

To connect a real repository:

```sh
vrn setup
vrn init --git-hooks
vrn doctor
```

See the full walkthrough in [Getting Started](docs/en/guide/getting-started.md) and [macOS Desktop App](docs/en/guide/macos-app.md).

## How It Works

1. **Plan and scope changes.** Define the task, split work into verifiable parts (`R1..Rk`), declare exact allowed write paths (`-path`), and specify required check scenarios (`-check`). The [Chief Coordinator](docs/en/guide/coordinator.md) schedules non-overlapping work in parallel, streams live turns over SSE, and can emit visible `gate_decision` cards under the active Control Level (`A0-A4`, with `A3` always human-only).
2. **Isolate and guard execution.** Each run executes in an isolated Git worktree. Server-enforced `check-write`, 5-event lifecycle [hooks and access policies](SECURITY.md), and 2D IFC taint tracking block unauthorized writes and secret leaks. Context loading tiers (`--tier l0|l1|l2`) stay strictly separate from approval gates (`A0-A4`). The [C4 architecture map](docs/architecture/c4.md), ADR mediation, and `RealityGraph` keep code aligned with declared boundaries.
3. **Verify independently and merge.** `vrn agent evaluate` runs checks inside a detached read-only worktree pinned to exact `tree_sha` and records `evidence_sha256`. In [Sliding Desk](docs/en/guide/sliding-desk.md), the operator reviews diffs, proofs, and linked decisions with preserved scroll position, accepts parts independently (`A2`), and runs contactless fast-forward or 3-way merge into the target branch (`A4`), validated by per-task `updated_rev` and live Git pins with an explicit merging spinner state.

Project contracts live in [OpenSpec](openspec/README.md), the [C4 architecture manifest](openspec/architecture.yaml), and the [ADR registry](docs/adr/README.md) (29 ADRs, including [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md) for localization and [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md) for `A0-A4` approval gates).

## Documentation Map (Diataxis)

| Section | Purpose | Links |
| :--- | :--- | :--- |
| **Navigator** | Single entry point by role and workflow | [Documentation Map (`docs/README.md`)](docs/README.md), [Docs Portal](https://withvernier.github.io/vernier/) |
| **Guides (`docs/en/guide/`, `docs/guide/`)** | Step-by-step quick start, Sliding Desk, Coordinator, macOS app, external signals, Jira, `.eml` import | [Getting Started](docs/en/guide/getting-started.md), [Sliding Desk](docs/en/guide/sliding-desk.md), [Coordinator](docs/en/guide/coordinator.md), [External Signals](docs/en/guide/external-signals.md), [CLI Reference (`vrn` / `vrn agent`)](docs/agent.md), [Agent Skill (`vernier`)](skills/vernier/SKILL.md) |
| **Concepts (`docs/en/concepts/`, `docs/concepts/`)** | A0-A4 approval gates, Control Level, independent acceptance, 2D IFC, `RealityGraph`, spatial navigation | [Overview (EN)](docs/en/concepts/overview.md), [Concepts (`docs/concepts/`)](docs/concepts/), [C4 Architecture](docs/architecture/c4.md), [Data Model](docs/data-model.md) |
| **Research (`docs/research/`)** | Peer-reviewed foundations, SDD analysis, comparison, and architecture evolution | [Research (`docs/research/`)](docs/research/), [Comparison](docs/comparison.md), [Knowledge Reconciliation](docs/knowledge-reconciliation.md) |
| **Print Guides & PDFs (`output/pdf/`)** | Printable references and 16:9 architecture deck | [Presentation (16:9)](output/pdf/vernier-presentation.pdf), [Work Context & Graph](output/pdf/vernier-work-context.pdf), [Atlas](output/pdf/vernier-atlas.pdf), [Data Model](output/pdf/vernier-data-model.pdf) |
| **Reference & Contributing (`docs/dev/`)** | Codebase map, `Makefile`, OpenAPI/Orval, API/SSE/MCP, Web UI, hooks, and merge checks | [Engineering Portal (`docs/dev/`)](docs/dev/index.md), [Contributing (`CONTRIBUTING`)](CONTRIBUTING.md), [Security (`SECURITY`)](SECURITY.md) |

## Build and Test

```sh
make build           # build bin/vrn, bin/vrn-agent, and bin/vrn-desk (with embedded Web UI)
make sqlc            # generate typed internal/desk/dbgen/ layer from internal/desk/sql/queries/*.sql
make dogfood         # build, install vrn/skills, run vrn init --git-hooks, vrn doctor, and sync Vernier.app (macOS)
make macos-install   # build standalone Vernier.app (UI + vrn* + PG17) and install into /Applications
make macos-sync      # fast in-place update of /Applications/Vernier.app (~5s, skips re-copying PG17)
make macos-dmg       # package dist/Vernier-<version>-<arch>.dmg (BUNDLE_POSTGRES=1 by default)
make test            # go vet + go test -race, pagesgen -race, web tsc + bun test + vite build
make spec-validate   # validate OpenSpec specs, architecture manifest, ADR mediation, and ADRs
make arch-check      # verify C4 component boundaries and dependency reflexion
make pages           # build the VitePress docs portal with ignoreDeadLinks: false
```

For isolated worktree rules, strict trailing-slash write scopes, OpenAPI/Orval regeneration, and headless Chrome CDP visual checks, see [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`docs/dev/development.md`](docs/dev/development.md).

## License

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
