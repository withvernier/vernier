# Vernier

**English** | [Russian](README.ru.md) | [Docs Portal](https://withvernier.github.io/vernier/) | [Releases](https://github.com/withvernier/vernier/releases)

[![CI](https://github.com/withvernier/vernier/actions/workflows/ci.yml/badge.svg)](https://github.com/withvernier/vernier/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/withvernier/vernier)](https://github.com/withvernier/vernier/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Docs](https://github.com/withvernier/vernier/actions/workflows/pages.yml/badge.svg)](https://withvernier.github.io/vernier/)

**Vernier** is a local-first workspace for building software with AI coding agents. It brings your plans, isolated Git worktrees, live diffs, architecture map, and verified test results into one calm cockpit backed by local PostgreSQL 17.

- **Local-first with built-in search:** runs privately on your machine (`127.0.0.1`) with local PostgreSQL 17 and built-in hybrid search -- no cloud account or external search service required.
- **Sliding Desk in 9 languages:** review proposals, clean diffs, verification proof, and linked decisions side by side in your browser, CLI, or the native macOS `Vernier.app` (`en`, `ru`, `zh-CN`, `ja`, `de`, `es`, `fr`, `ko`, `pt-BR`) with steady scroll positions and generous reading widths.
- **Cumulative Control Level A0-A4 and Chief Coordinator:** pick how much Vernier handles automatically across `A0 | A1 | A2 | A3 | A4` (`A0` by default). At `A0-A2`, critical and high-risk changes (`A3`) stay operator-only; you can explicitly opt into `A3` or `A4` while deterministic `A0` machine checks, 1-click override, veto, and undo stay enforced.
- **Live architecture map (`RealityGraph`):** connects tasks, specifications, 24 architecture components (`24/24` ADR-mediated, 119 code-to-test traces), source code, and verified external notes, with built-in drift checks to keep code aligned with your design.
- **Isolated Git branches and one-click merge:** every agent run works in its own Git worktree with strict write-scope enforcement (`check-write`), independent read-only verification (`vrn agent evaluate`), and test-tampering protection (`vrn agent test-guard`). Merge approved work in one click with per-task freshness checks and live Git validation.

[Documentation Map](docs/README.md) | [CLI Reference](docs/agent.md) | [Changelog](CHANGELOG.md) | [Release Guide](docs/en/guide/release.md) | [Presentation (PDF)](output/pdf/vernier-presentation.pdf)

## Quick Start

### 1. Install the macOS app or verified CLI binaries

**macOS desktop app:** download `Vernier-<version>-<arch>.dmg` from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), open it, and drag `Vernier.app` into **Applications**. It bundles the desktop UI, CLI tools, and portable PostgreSQL 17 with zero extra setup.

**CLI installer (macOS / Linux):** download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), inspect it, and run it. It verifies SHA-256 checksums against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
```

### 2. Try the interactive demo workspace

Explore Sliding Desk in a clean sandbox repository with zero manual PostgreSQL setup (Vernier uses a local PostgreSQL 17 if installed, or downloads a SHA-256-verified portable runtime on demand):

```sh
vrn demo --open
```

### 3. Build from source or connect your repository

Building from source requires Go 1.26.10+, Bun 1.2+, Git 2.38+, and Make:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier

# Build CLI and local server (bin/vrn, bin/vrn-agent, bin/vrn-desk)
make build
./bin/vrn setup --install-bin

# Optional (macOS): build self-contained Vernier.app (UI + binaries + PG17) into /Applications
make macos-install
```

To connect an existing repository:

```sh
vrn setup
vrn init --git-hooks
vrn doctor
```

See the full walkthrough in [Getting Started](docs/en/guide/getting-started.md) and [macOS Desktop App](docs/en/guide/macos-app.md).

## How It Works

1. **Plan and scope changes.** Define the task, split work into verifiable parts (`R1..Rk`), declare exact allowed write paths (`-path`), and list required checks (`-check`). The [Chief Coordinator](docs/en/guide/coordinator.md) schedules non-overlapping work in parallel, streams live replies, and surfaces structured decision cards under your chosen cumulative Control Level (`A0 | A1 | A2 | A3 | A4` per [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md), with `A3` operator-only by default at `A0-A2` and deterministic `A0` checks mandatory on every level).
2. **Isolate and protect execution.** Each agent run works in its own Git worktree. Server-enforced write scopes, lifecycle [hooks and access policies](SECURITY.md), and untrusted data protection block out-of-scope edits and secret leaks. Context depth (`--tier l0|l1|l2`) stays strictly separate from approval gates (`A0-A4`). The [C4 architecture map](docs/architecture/c4.md) and `RealityGraph` keep code within declared boundaries, while local search runs inside PostgreSQL 17 ([ADR-0026](docs/adr/ADR-0026-embedded-pg17-rag-replaces-openviking.md)).
3. **Verify independently and merge.** `vrn agent evaluate` runs required checks inside a clean read-only checkout of the exact submitted commit and records cryptographic proof. In [Sliding Desk](docs/en/guide/sliding-desk.md) ([ADR-0025](docs/adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md)), review clean diffs, verification cards, and linked decisions without losing your scroll position, approve parts independently (`A2`), and merge cleanly into your target branch (`A4`) with per-task freshness checks and live Git validation.

Project contracts live in [OpenSpec](openspec/README.md) (8 capability specs, 173 requirements, 330 scenarios, 16 verified `INV-*` invariants), the [C4 architecture manifest](openspec/architecture.yaml) (4 containers, 24 components, 119 code-to-test traces), and the [ADR registry](docs/adr/README.md) (45 accepted architecture decision records -- including [ADR-0028](docs/adr/ADR-0028-i18n-and-multilingual-docs.md) for localization, [ADR-0029](docs/adr/ADR-0029-control-level-and-a0-a4-gates.md) for `A0-A4` approval gates, [ADR-0030](docs/adr/ADR-0030-guided-onboarding-and-project-bootstrap.md) for guided onboarding, [ADR-0031](docs/adr/ADR-0031-desk-package-boundaries.md) for package boundaries, and [ADR-0032](docs/adr/ADR-0032-acp-transport-and-coordinator-client.md) for ACP transport).

## Documentation Map (Diataxis)

| Section | Purpose | Links |
| :--- | :--- | :--- |
| **Navigator** | Single entry point by role and workflow | [Documentation Map (`docs/README.md`)](docs/README.md), [Docs Portal](https://withvernier.github.io/vernier/) |
| **Guides (`docs/en/guide/`, `docs/guide/`)** | Step-by-step quick start, Sliding Desk, Coordinator, macOS app, external signals, Jira, `.eml` import | [Getting Started](docs/en/guide/getting-started.md), [Sliding Desk](docs/en/guide/sliding-desk.md), [Coordinator](docs/en/guide/coordinator.md), [External Signals](docs/en/guide/external-signals.md), [CLI Reference (`vrn` / `vrn agent`)](docs/agent.md), [Agent Skill (`vernier`)](skills/vernier/SKILL.md) |
| **Concepts (`docs/en/concepts/`, `docs/concepts/`)** | A0-A4 approval gates, Control Level, independent acceptance, untrusted data protection, `RealityGraph`, spatial navigation | [Overview (EN)](docs/en/concepts/overview.md), [Concepts (`docs/concepts/`)](docs/concepts/), [C4 Architecture](docs/architecture/c4.md), [Data Model](docs/data-model.md) |
| **Research (`docs/research/`)** | Peer-reviewed foundations, SDD analysis, comparison, and architecture evolution | [Research (`docs/research/`)](docs/research/), [Comparison](docs/comparison.md), [Knowledge Reconciliation](docs/knowledge-reconciliation.md) |
| **Print Guides & PDFs (`output/pdf/`)** | Printable references and 16:9 architecture deck | [Presentation (16:9)](output/pdf/vernier-presentation.pdf), [Work Context & Graph](output/pdf/vernier-work-context.pdf), [Atlas](output/pdf/vernier-atlas.pdf), [Data Model](output/pdf/vernier-data-model.pdf) |
| **Reference & Contributing (`docs/dev/`)** | Codebase map, `Makefile`, API/live streams/MCP, Web UI internals, hooks, and merge checks | [Engineering Portal (`docs/dev/`)](docs/dev/index.md), [Contributing (`CONTRIBUTING`)](CONTRIBUTING.md), [Security (`SECURITY`)](SECURITY.md) |

## Build and Test

```sh
make build           # build bin/vrn, bin/vrn-agent, and bin/vrn-desk (with embedded Web UI)
make sqlc            # generate typed database queries from SQL definitions
make dogfood         # build, install vrn/skills, run vrn init --git-hooks, vrn doctor, and sync Vernier.app (macOS)
make macos-install   # build standalone Vernier.app (UI + vrn* + PG17) and install into /Applications
make macos-sync      # fast in-place update of /Applications/Vernier.app (~5s, skips re-copying PG17)
make macos-dmg       # package dist/Vernier-<version>-<arch>.dmg (bundles PostgreSQL 17 by default)
make test            # run Go vet and race tests, docs generator tests, and Web UI checks
make spec-validate   # validate OpenSpec specs, architecture manifest, and ADRs
make arch-check      # verify C4 component boundaries and architecture drift checks
make pages           # build the documentation portal and verify there are no broken links
```

For contributor guidelines, worktree conventions, API code generation, and visual checks, see [`CONTRIBUTING.md`](CONTRIBUTING.md) and [`docs/dev/development.md`](docs/dev/development.md).

## License

[MIT](LICENSE). Copyright (c) 2026 Vernier Authors.
