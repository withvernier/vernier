# Native macOS App (`Vernier.app` and `.dmg`)

**`Vernier.app`** is a standalone native macOS application (Swift 6 + AppKit + `WKWebView`) that packages the **Sliding Desk** cockpit, embedded `vrn-desk` local server, `vrn`/`vrn-agent` CLIs, and a portable **PostgreSQL 17** runtime into a single self-contained bundle ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

It runs on a clean Mac with no Homebrew setup, no separate terminal window, and no manual PostgreSQL configuration ([ADR-0019](../../adr/ADR-0019-zero-config-postgres-and-demo.md)), while preserving every local-first security invariant of `vrn-desk`.

## Inside the `Vernier.app` bundle

```text
Vernier.app/
└── Contents/
    ├── Info.plist
    ├── MacOS/
    │   └── Vernier              # Swift 6 + AppKit + WKWebView + Menu Bar + notifications
    └── Helpers/
        ├── vrn-desk             # Go server with embedded Sliding Desk UI (//go:embed ui)
        ├── vrn                  # Operator CLI
        ├── vrn-agent            # Unprivileged AI agent CLI
        └── postgres/            # Portable PostgreSQL 17 (SHA-256 verified)
```

```mermaid
flowchart TB
    USER["Developer (macOS)"] ---|"Menu Bar + Notifications"| APP["Vernier.app (Swift 6 + AppKit + WKWebView)"]
    APP -->|"Attach-first · VRN_PG_BIN · SameSite=Strict cookie"| DESK["Contents/Helpers/vrn-desk (127.0.0.1:port)"]
    CLI["~/.local/bin/vrn & vrn-agent"] -->|"HTTP X-VRN-Actor: agent"| DESK
    DESK -->|"Unix socket"| PG["Contents/Helpers/postgres (PG17) or system PG17"]
    DESK -->|"go:embed ui"| UI["Sliding Desk (Desk, HQ, Knowledge, Graph)"]
```

## Key architectural guarantees

1. **Direct connection without a local proxy or reading `operator.token`.** `DeskProcessManager` waits for `http://127.0.0.1:<port>/` (`200 OK`) and loads the URL directly inside `WKWebView`. `vrn-desk` itself issues the `HttpOnly; SameSite=Strict` operator session cookie on `GET /`, and WebKit sends `Sec-Fetch-Site: same-origin` on all `/api/*` and SSE requests. The native shell never reads `operator.token` and never relaxes the strict `Content-Security-Policy: default-src 'self'` header.
2. **Attach-first lifecycle.** On startup, `Vernier.app` checks whether `vrn-desk` is already running on the target port (for example, started from a terminal). If so, it attaches cleanly with zero port conflicts; otherwise it spawns `Contents/Helpers/vrn-desk` with `-notify=false` (avoiding duplicate banners alongside `UNUserNotificationCenter`) and `VRN_PG_BIN` pointing to `Contents/Helpers/postgres/bin`. Quitting (`⌘Q`) terminates (`SIGTERM`) only child `vrn-desk` processes launched by the app itself.
3. **Multi-window peer isolation and per-repo database directories.** Each open Git repository receives its own private (`0700`) data directory at `~/.vernier/repos/<slug>-<hash12>` (bounded safely below macOS's 104-byte Unix domain socket path limit) and its own isolated `vrn-desk` peer instance and port. Opening multiple projects side by side keeps databases, cookies, worktrees, and coordinator queues completely isolated. If a legacy `~/.vernier/postgres` database is detected on first open, `LegacyDataMigrator` performs a transactional auto-import with rollback protection and a `.migrated-per-repo` marker.

## Native macOS shell features

- **Unified titlebar (`NSToolbar` + Liquid Glass):** The top glass bar of Sliding Desk automatically aligns with macOS window traffic-light controls via runtime CSS variables (`--vrn-mac-inset-left`, `--vrn-mac-bar-top`) and collapses cleanly in full-screen mode.
- **Live Menu Bar indicator (`NSStatusItem`):** Displays the live count of items awaiting your decision (**A1–A4**), active agent runs, and quick jumps straight to a window or specific task.
- **Native notifications (`UNUserNotificationCenter`):** Delivers banners for new **A1–A4** requests, completed Coordinator dispatches, and `FailFastBreaker` trips — including foreground delivery via `willPresent`. Clicking a notification brings the relevant window and task into focus.
- **Repository switcher and demo mode:** Open any repository via **File -> Open Repository... (`⌘O`)**, jump between recent projects, or launch the zero-config training sandbox directly from the menu.
- **One-click CLI installation:** **Vernier -> Install `vrn` CLI to `~/.local/bin`...** installs `vrn`, `vrn-agent`, and `vrn-desk` from `Contents/Helpers/` so terminal agents (`codex`, `claude`, `agy`) can immediately talk to the running Desk.

## Building and installing `.dmg`

```sh
# 1. Build and install /Applications/Vernier.app (with bundled PG17)
make macos-install

# 2. Build a standalone dist/Vernier-<version>-<arch>.dmg disk image
make macos-dmg

# 3. Lightweight build without bundled PostgreSQL (~20 MB instead of ~125 MB)
BUNDLE_POSTGRES=0 make macos-app
```

`macos/build-dmg.sh` builds a compressed `UDZO` image using standard `/usr/bin/hdiutil` with an `Applications` symlink and writes a SHA-256 checksum. For distributing builds without Gatekeeper warnings, set `DEVELOPER_ID` and `NOTARY_PROFILE` (Apple Developer ID signing and notarization); local builds fall back to ad-hoc signing (`codesign --sign -`).

## Fast inner development loop (`macos-sync` and `⌘⇧B`)

Full `.dmg` rebuilds with PostgreSQL 17 are only needed for releases and clean installs. Daily development uses fast incremental updates:

| Method | Command / Action | Typical Time | When to use |
| :--- | :--- | :---: | :--- |
| **In-place bundle sync** | `make macos-sync` | ~5s | Rebuilds `web-build`, `bin/{vrn,vrn-desk,vrn-agent}`, and the Swift shell and updates `/Applications/Vernier.app` in place **without touching `Contents/Helpers/postgres/`**. |
| **Dogfood auto-sync** | `make dogfood` | ~5s | Automatically invokes `macos/sync-app.sh --skip-build --no-launch` whenever `/Applications/Vernier.app` is installed. |
| **In-app rebuild** | `⌘⇧B` or **Update** on the `binary_stale` banner | ~5s | Runs `macos/sync-app.sh --detached-swap`, cleanly restarts `Vernier.app`, and restores your open project. |
| **Live dev UI** | Settings (`⌘,`) -> `-ui-dir <repo>/internal/desk/ui` | instant | Serves freshly built `web/` assets directly from disk without recompiling `vrn-desk`. |

## Related reading

- [Getting Started with Vernier](getting-started.md)
- [Sliding Desk and Four Spaces](sliding-desk.md)
- [Built-in Coordinator and HQ](coordinator.md)
- [ADR-0019: Zero-config PostgreSQL 17 and `vrn demo`](../../adr/ADR-0019-zero-config-postgres-and-demo.md)
- [ADR-0020: Native macOS App (`Vernier.app`) and `.dmg`](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)
