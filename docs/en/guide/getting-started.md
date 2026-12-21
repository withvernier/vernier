# Getting Started with Vernier

In this guide, you will install Vernier, walk through its calm read-only first run with zero hidden repository edits, complete your first proposal-to-acceptance cycle in an isolated sandbox, and connect a real working repository.

---

## Installation

On macOS and Linux, Vernier requires **Git 2.38+** (for contactless merging). You do **not** need to install PostgreSQL 17 manually: `vrn demo` and `vrn-desk` automatically detect an existing PostgreSQL 17 installation (in `PATH`, Homebrew, Postgres.app, or system directories), and on a clean machine they download a SHA-256-verified portable PostgreSQL 17 runtime into `~/.vernier/runtime/` ([ADR-0019](../../adr/ADR-0019-zero-config-postgres-and-demo.md)). To require your system PostgreSQL 17, pass `--pg-mode system` or set `VRN_PG_MODE=system` (see [Local Development](../../dev/development.md)).

### Native macOS App (`Vernier.app` and `.dmg`)

On macOS, the fastest way to start is downloading **`Vernier-<version>-<arch>.dmg`** from the latest [GitHub Release](https://github.com/withvernier/vernier/releases):

1. Download the `.dmg` for your Mac (Apple Silicon or Intel) along with `checksums.txt`, and verify the SHA-256 digest (`shasum -a 256 -c`).
2. Open the disk image and drag **`Vernier.app`** into **Applications**.
3. Launch the app. It includes the Sliding Desk interface (9 UI languages per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)), the local `vrn-desk` server, the `vrn` and `vrn-agent` CLIs, and portable PostgreSQL 17 ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

On first launch, open any repository via **File -> Open Repository... (`Cmd+O`)** or explore the interactive demo sandbox straight from the welcome view. To make the CLI tools available to terminal agents, click **Vernier -> Install `vrn` CLI to `~/.local/bin`...** in the menu bar.

To build the macOS app from source instead:

```sh
make macos-install   # build and install /Applications/Vernier.app
make macos-dmg       # build standalone dist/Vernier-<version>-<arch>.dmg
make macos-sync      # fast in-place update (~5s, preserving bundled PG17)
```

See the [Native macOS App guide](macos-app.md) for details.

### CLI Installer (macOS / Linux)

Download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases), inspect it, and run it. It verifies SHA-256 checksums against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`:

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Build from Source

Requires **Go 1.26.10+**, **Bun 1.2+**, and **Make**:

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier
make build
./bin/vrn setup --install-bin
```

If your shell cannot find `vrn`, add `~/.local/bin` to your `PATH`.

### Download a Pinned Version via GitHub CLI

Sign in with `gh auth login`, then run the block below inside an empty directory. The example targets macOS on Apple Silicon; replace `darwin-arm64` with `darwin-amd64`, `linux-amd64`, or `linux-arm64` for other platforms:

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.7.0 -R withvernier/vernier \
    -p "vrn-$platform" -p "vrn-desk-$platform" -p checksums.txt
  for name in vrn vrn-desk; do
    awk -v file="$name-$platform" '$2 == file { print }' checksums.txt > "$name.sha256"
    test -s "$name.sha256"
    if command -v sha256sum >/dev/null; then
      sha256sum -c "$name.sha256"
    else
      shasum -a 256 -c "$name.sha256"
    fi
  done
  mkdir -p "$HOME/.local/bin"
  for name in vrn vrn-desk; do
    install -m 755 "$name-$platform" "$HOME/.local/bin/$name"
  done
  "$HOME/.local/bin/vrn" setup
)
```

On Windows, verify that both `.exe` binaries for your architecture are included in the release assets before running `install.ps1`.

---

## Guided First-Run and Repository Onboarding

Opening any repository in Vernier is **strictly read-only**: neither `Vernier.app` nor `vrn-desk` creates hidden files, modifies `.gitignore`, or installs hooks without your explicit confirmation ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md), [ADR-0030](../../adr/ADR-0030-guided-onboarding-and-project-bootstrap.md)).

The UI walks you through a **4-tab onboarding wizard** (always reopenable from the top bar or global Settings):

1. **Appearance:** choose the interface language, light/dark theme, and starting cumulative Control Level **`A0 | A1 | A2 | A3 | A4`** (`A0` by default; deterministic `A0` machine checks stay enforced at every level).
2. **Environment:** inspect `vrn` / `vrn-agent` CLI status, sync agent skills in one click, and view detected CLI runners (`codex`, `claude`, `agy`). You can test any runner at any time with **Dry-run** in top-bar **Settings -> Runners** (or from your terminal with `vrn setup` and `vrn doctor`).
3. **Repository:** preview exact file changes with `--dry-run` before writing anything, then choose your initialization mode:
   ```sh
   vrn init --dry-run
   vrn init --local-only --dry-run
   ```
   - **Local-only mode (`vrn init --local-only` or `--shadow`):** Adds ignore rules only to `.git/info/exclude` without touching your team's tracked `.gitignore`. Ideal for trying Vernier locally on a shared repository without opening a tooling PR.
   - **Team mode (`vrn init --git-hooks`):** Creates tracked `openspec/`, `.gitignore` entries, and managed Git hooks for full team adoption.
4. **Quick Start:** launch the zero-risk demo sandbox or create an idempotent 3-part analysis task to prepare your C4 map, starter ADRs, and OpenSpec contracts.

---

## Demo Sandbox and Training Loop

Commands in this section are run by the **operator**. To explore Sliding Desk immediately with seeded tasks, a sample diff, and a live architecture graph -- with zero PostgreSQL setup and zero writes to your projects -- run:

```sh
vrn demo --open
```

This launches an isolated demo Desk on port `8792` (`http://127.0.0.1:8792/#inbox`) stored under `~/.vernier-demo`. Useful flags: `--reset` (fresh demo reset), `--data DIR`, `--port N`, and `--pg-mode auto|system|managed`.

To run a complete end-to-end cycle from proposal to acceptance in a clean temporary Git repository, create a throwaway workspace on port `8792`:

```sh
VRN_TRAINING_DIR=$(mktemp -d)
git init -b main "$VRN_TRAINING_DIR/repo"
git -C "$VRN_TRAINING_DIR/repo" commit --allow-empty -m "Training baseline"
cd "$VRN_TRAINING_DIR/repo"
vrn desk start -port 8792 -data "$VRN_TRAINING_DIR/desk" -project -repo "$PWD"
```

Keep this terminal running and note `VRN_TRAINING_DIR` so you can test persistence after a restart. Open `http://127.0.0.1:8792/` in your browser and point your AI agent at `$VRN_TRAINING_DIR/repo` on port `8792`.

---

## First End-to-End Result

In the snippets below, `REV`, `TASK`, `RUN`, and `REQUEST` are values returned by the CLI. Always substitute the latest `rev` from `brief` or `next`.

### 1. From Proposal to Approved Criterion

The **agent** runs commands from the training repository, fetching the current `rev` and submitting a proposal with an explicit write scope and check scenario:

```sh
vrn agent -port 8792 brief
vrn agent -port 8792 proposal -rev "$REV" -title "Document text file encoding" \
  -body "Add format.txt containing a single UTF-8 line." \
  -row "File format.txt contains exactly the line UTF-8." \
  -path format.txt -check "Encoding recorded on a single line"
```

The **operator** opens the returned URL in Desk, reviews the allowed path and required check, and approves the proposal and plan (**A2**). Share the created task key (for example `VRN-1`) with the agent and confirm in `next` that part `R1` is ready to start.

### 2. Isolated Worktree, Diff, and Evidence

The **agent** creates a dedicated Git worktree from `main`, starts the run, and verifies write permission with `check-write` before touching any file:

```sh
git worktree add -b feat/first-format ../first-format main
cd ../first-format
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 start "$TASK" -rev "$REV" -part R1
vrn agent -port 8792 check-write "$TASK" -run "$RUN" -part R1 -path format.txt
```

Once `check-write` returns `allowed: true`, the agent writes the file, creates one commit, and runs the independent read-only check on the exact `HEAD` commit:

```sh
printf 'UTF-8\n' > format.txt
git add format.txt
git commit -m "Specify UTF-8 encoding"
vrn agent -port 8792 evaluate -ref HEAD -cmd "printf 'UTF-8\n' | cmp -s format.txt -"
```

Confirm the check passed with a clean working tree, fetch the latest `rev`, and submit the result with matching scenario evidence:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 submit "$TASK" -rev "$REV" -run "$RUN" -part R1 \
  -sha "$(git rev-parse HEAD)" -body "Added format.txt and verified exact content." -evidence - <<'JSON'
[
  {
    "scenario": "Encoding recorded on a single line",
    "required": true,
    "status": "passed",
    "test": "printf 'UTF-8\\n' | cmp -s format.txt -",
    "report": "Isolated evaluate passed on the submitted HEAD."
  }
]
JSON
```

The **operator** opens the review link. The task sheet surfaces the collapsible **Checks** card (recorded **A0** evidence) and **Changed files** list, and clicking through (or pressing `D`) opens the clean **Diff** sheet showing the added `UTF-8` line. Confirm it matches the plan and click **Approve** (**A2**). Merging into `main` (**A4**) is a separate action in the task footer, protected by a per-task freshness check and live Git validation.

### 3. Inspecting the Decision After Restart

Save `request` and the review URL. Stop `vrn-desk` with `Ctrl+C`, then start it again with the same port, `-data` folder, and repository path. Opening the saved link shows the persisted approval, and the agent can query the status cleanly:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 review "$REQUEST"
vrn agent -port 8792 wait -request "$REQUEST" -timeout 2m
```

---

## Connecting a Real Workspace

Once you finish the sandbox walkthrough, run these **operator** commands from the root of your working Git repository. Preview first with `--dry-run`, then choose local-only or team mode:

```sh
# 1. Dry-run preview with zero writes
vrn init --local-only --dry-run

# 2a. Local-only onboarding (writes ignore rules only to .git/info/exclude)
vrn init --local-only

# 2b. Or team onboarding with OpenSpec and managed Git hooks
vrn init --git-hooks

# 3. Start your primary Desk
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

In a second terminal inside the same repository, run `vrn doctor` to check PostgreSQL 17, Git, hooks, architecture coverage, and `vrn-desk`, then open the cockpit with `vrn open inbox` (or launch workers directly from Coordinator Chat with `M`).

---

## Measuring Early Results

To measure first-pass acceptance rate and rework over a 7-day window, export the optimization metrics JSON from an authenticated Desk session (see the [HTTP API Reference](../../dev/api-and-mcp.md)) and summarize it with Python 3:

```sh
python3 scripts/review_yield.py < report.json
```

To count repeated verification attempts for a single plan part, save each `vrn agent evaluate -scenario ...` JSON output (including failed runs) and pass them to the same script:

```sh
python3 scripts/review_yield.py attempt-1.json attempt-2.json
```

---

## Next Steps

- [Native macOS App (`Vernier.app` and `.dmg`)](macos-app.md)
- [Working in Sliding Desk](sliding-desk.md)
- [Chat-First Coordinator and Agent Management](coordinator.md)
- [External Signals and Quarantine](external-signals.md)
- [Releasing Vernier, `.dmg`, and GitHub Pages](release.md)
- [Core Concepts Overview](../concepts/overview.md)
- [CLI Reference (`vrn` and `vrn agent`)](../../agent.md)
