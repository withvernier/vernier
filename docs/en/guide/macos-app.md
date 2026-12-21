# Native macOS App (`Vernier.app` and `.dmg`)

**`Vernier.app`** is a self-contained macOS desktop application that packages the **Sliding Desk** workspace (9 UI languages per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)), the local `vrn-desk` server, the `vrn` and `vrn-agent` CLIs, and a portable **PostgreSQL 17** runtime into one bundle ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

It runs on a clean Mac with no Homebrew setup, no separate terminal window, and no manual database configuration ([ADR-0019](../../adr/ADR-0019-zero-config-postgres-and-demo.md)). Opening any repository is **strictly read-only**, and every local-first security guarantee of `vrn-desk` stays intact.

---

## Downloading, Installing `.dmg`, and First Run

1. On a Mac with Apple Silicon, download the `Vernier-v...-arm64.dmg` image and its matching `.dmg.sha256` file from the same [GitHub release](https://github.com/withvernier/vernier/releases). Save both files in an empty folder.
2. In Terminal, open that folder and run `shasum -a 256 -c Vernier-v*-arm64.dmg.sha256`. Continue only if the image name is followed by `OK`.
3. Mount the `.dmg` disk image and drag **`Vernier.app`** into **Applications**.
4. Open **Vernier** from **Applications** or Spotlight.

### Calm, Guided First Run and 4-Tab Onboarding

Vernier never modifies your repositories silently when you open them ([ADR-0030](../../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md)):

- Choose **File -> Open Repository... (`Cmd+O`)** to inspect any local Git repository in read-only mode, or start the built-in demo sandbox from the welcome screen.
- The built-in **4-tab onboarding wizard** walks through **Appearance** (theme and `A0..A4` Control Level), **Environment** (CLI, skills, runners), **Repository** (`--dry-run` preview, local-only or tracked mode), and **Quick Start** (demo sandbox or project preparation).
- Each repository you open gets its own isolated data folder under `~/.vernier/repos/` and its own local server instance, keeping projects cleanly separated.
- To let terminal agents (`codex`, `claude`, `agy`) talk to the same desk, click **Vernier -> Install `vrn` CLI to `~/.local/bin`...** from the menu bar or install directly from the **Environment** onboarding tab.
- Whenever you are ready to initialize a repository, preview the changes with `vrn init --dry-run` and choose either local-only mode (`vrn init --local-only`) or team mode (`vrn init --git-hooks`).

---

## Inside the `Vernier.app` Bundle

```text
Vernier.app/
└── Contents/
    ├── Info.plist
    ├── MacOS/
    │   └── Vernier              # Native macOS shell (Swift 6 + AppKit)
    └── Helpers/
        ├── vrn-desk             # Local server with embedded Sliding Desk UI
        ├── vrn                  # Operator CLI
        ├── vrn-agent            # Restricted CLI for AI agents
        └── postgres/            # Portable PostgreSQL 17 (SHA-256 verified)
```

```mermaid
flowchart TB
    USER["Developer (macOS)"] ---|"Menu Bar & Notifications"| APP["Vernier.app (Native macOS App)"]
    APP -->|"Direct local connection"| DESK["Local vrn-desk Server (127.0.0.1)"]
    CLI["~/.local/bin/vrn & vrn-agent"] -->|"Agent CLI commands"| DESK
    DESK -->|"Unix socket"| PG["Bundled or System PostgreSQL 17"]
    DESK --> UI["Sliding Desk (Desk, Coordinator Chat, Today, Knowledge, Graph)"]
```

---

## Desktop Features

- **Unified titlebar:** Sliding Desk's top glass bar -- including the cumulative **`A0 | A1 | A2 | A3 | A4`** Control Level switcher, global **Settings** button (Coordinator / Runners / Journal), Coordinator Chat (`M`), and native macOS Spotlight (`⌃⌥Space` / `⌥⌘K`) -- aligns naturally with macOS window controls and adapts cleanly in full-screen mode.
- **macOS automation and extensions:** See [macOS Search, Deep Links & Shortcuts](../../macos-automation.md) for global `Option+Space` search and Shortcuts actions, and [macOS Widget & Share Extension](../../macos-extensions.md) for the desktop widget and Share menu drafts.
- **Live Menu Bar indicator:** Shows the current count of items waiting for your decision (**A1-A4**), active agent runs (including runs started manually in a terminal), and one-click jumps to any open window or task.
- **Native macOS notifications:** Alerts you when a new approval request arrives, an agent finishes work, or the safety pause triggers after repeated failures; clicking a notification takes you straight to the task.
- **Attach-first startup:** If `vrn-desk` is already running on the expected port (for instance, from your terminal), `Vernier.app` attaches cleanly without port conflicts. Quitting (`Cmd+Q`) stops only servers started by the app itself.
- **Steady scroll position:** Scroll offsets across open sheets and the Links rail stay put during live updates and fold/unfold transitions ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

For lower-level details on session security, per-repo database isolation, and legacy data migration, see [ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md) and the [Engineering Portal](../../dev/index.md).

---

## Building from Source and Fast Updates

If you prefer building `Vernier.app` from source:

```sh
# 1. Build and install /Applications/Vernier.app (with bundled PG17)
make macos-install

# 2. Build a standalone dist/Vernier-<version>-<arch>.dmg disk image
make macos-dmg

# 3. Lightweight build without bundled PostgreSQL (~20 MB instead of ~125 MB)
BUNDLE_POSTGRES=0 make macos-app
```

Full `.dmg` builds are only needed for releases and clean installs. For day-to-day updates, use the fast incremental options:

| Method | Command / Action | Typical Time | When to Use |
| :--- | :--- | :---: | :--- |
| **In-place sync** | `make macos-sync` | ~5s | Rebuilds the UI, CLIs, and macOS shell and updates `/Applications/Vernier.app` without re-copying PostgreSQL 17. |
| **Dogfood auto-sync** | `make dogfood` | ~5s | Refreshes your local binaries and automatically syncs `/Applications/Vernier.app` when installed. |
| **In-app rebuild** | `Cmd+Shift+B` or **Update** on the outdated-build banner | ~5s | Rebuilds in the background, restarts `Vernier.app` cleanly, and restores your open project. |
| **Live dev UI** | Settings (`Cmd+,`) -> point to a local UI build folder | instant | Serves fresh UI assets directly from disk without recompiling `vrn-desk`. |

---

## Related Reading

- [Getting Started with Vernier](getting-started.md)
- [Working in Sliding Desk](sliding-desk.md)
- [Chat-First Coordinator and Agent Management](coordinator.md)
- [macOS Search, Deep Links & Shortcuts](../../macos-automation.md)
- [macOS Widget & Share Extension](../../macos-extensions.md)
- [Releasing Vernier, `.dmg`, and GitHub Pages](release.md)
- [ADR-0019: Zero-config PostgreSQL 17 and `vrn demo`](../../adr/ADR-0019-zero-config-postgres-and-demo.md)
- [ADR-0020: Native macOS App (`Vernier.app`) and `.dmg`](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0030: Guided Onboarding and Project Bootstrap](../../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md)
