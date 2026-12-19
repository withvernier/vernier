# Getting Started with Vernier

In this guide, you will install Vernier, experience its calm read-only first-run onboarding with zero hidden writes, complete your first proposal-to-acceptance cycle in an isolated sandbox, and connect a real working repository in either `local_only` or `tracked` mode.

---

## Installation

On macOS and Linux, Vernier requires **Git 2.38+** (for contactless 3-way `git merge-tree`). You do **not** need to install PostgreSQL 17 manually into `PATH` to try Vernier: `vrn demo` and `vrn-desk` automatically detect a local PostgreSQL 17 installation (in `PATH`, Homebrew, Postgres.app, or `/usr/lib/postgresql/17/bin`), and on a clean machine they download a SHA-256-verified portable PostgreSQL 17 runtime into `~/.vernier/runtime/` ([ADR-0019](../../adr/ADR-0019-zero-config-postgres-and-demo.md)). To enforce a system PostgreSQL 17 installation, pass `--pg-mode system` or set `VRN_PG_MODE=system` (see [System PostgreSQL 17 setup](../../dev/development.md)).

### Native macOS App (`Vernier.app` and `.dmg`)

On macOS, the quickest way to start is downloading **`Vernier-<version>-<arch>.dmg`** from the latest [GitHub Release](https://github.com/withvernier/vernier/releases) (verifying its SHA-256 against `checksums.txt`) or building it from source ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)). The self-contained **`Vernier.app`** bundle includes the Swift 6 native shell, embedded `vrn-desk` with Sliding Desk UI (9 locales per [ADR-0028](../../adr/ADR-0028-i18n-and-multilingual-docs.md)), `vrn`/`vrn-agent` CLIs, and portable PostgreSQL 17:

```sh
make macos-install   # build and install /Applications/Vernier.app
make macos-dmg       # build standalone dist/Vernier-<version>-<arch>.dmg
make macos-sync      # fast in-place update (~5s, preserving bundled PG17)
```

If `vrn-desk` is already running on `127.0.0.1:8791`, `Vernier.app` attaches cleanly; otherwise it starts its bundled `vrn-desk` for any chosen repository (`File -> Open Repository...` / `Cmd+O`) or launches the demo sandbox. Install the bundled CLIs into `~/.local/bin` straight from **Vernier -> Install `vrn` CLI to `~/.local/bin`...**. See the [Native macOS App guide](macos-app.md) for details.

### CLI Installer from a Public Release (macOS / Linux)

Download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases) and inspect it before running. It verifies SHA-256 checksums against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`:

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

Sign in with `gh auth login`. The snippet below targets macOS on Apple Silicon; replace `darwin-arm64` with `darwin-amd64`, `linux-amd64`, or `linux-arm64` for other platforms. Run it inside an empty directory:

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.4.0 -R withvernier/vernier \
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

Opening any repository in Vernier is **strictly read-only**: neither `Vernier.app` nor `vrn-desk` creates hidden files, edits `.gitignore`, or installs hooks without your explicit confirmation ([ADR-0025](../../adr/ADR-0025-craft-philosophy-no-illusions-and-honest-form.md)).

Onboarding a workspace follows three transparent steps:

1. **Environment, runner, CLI, and skill detection:** `vrn setup` and `vrn doctor` detect installed `vrn`/`vrn-agent`/`vrn-desk` binaries, CLI agent runners (`codex`, `claude`, `agy`), the `vernier` agent skill (`skills/vernier`), Git, PostgreSQL 17, and `adr_mediation` coverage. Inside the UI, runners can also be verified on demand via **Dry-run** inside `ChatSettingsDrawer`.
2. **Dry-run preview before writing:** Preview the exact file list before touching the repository:
   ```sh
   vrn init --dry-run
   vrn init --local-only --dry-run
   ```
3. **Explicit choice of `local_only` vs `tracked` mode:**
   - **`local_only` mode (`vrn init --local-only` or `--shadow`):** Writes ignore entries strictly into `.git/info/exclude` without touching the repository's tracked `.gitignore`. Ideal for trying Vernier locally on a shared team repo without a tooling PR.
   - **`tracked` mode (`vrn init --git-hooks`):** Creates tracked `openspec/`, `.gitignore` entries, harness configuration, and managed Git hooks for full team adoption.

---

## Demo Sandbox and Training Loop

Commands in this section are run by the **operator**. To explore Sliding Desk immediately with seeded tasks, a sample diff, RealityGraph, and an embedded Git example with zero PostgreSQL setup and zero writes to your repositories, run:

```sh
vrn demo --open
```

This launches an isolated demo Desk on port `8792` (`http://127.0.0.1:8792/#inbox`) backed by `~/.vernier-demo`. Useful flags: `--reset` (clean demo reset), `--data DIR`, `--port N`, and `--pg-mode auto|system|managed`.

To run a complete end-to-end cycle from proposal to acceptance in an isolated temporary Git repository, create a throwaway repo and data directory on port `8792`:

```sh
VRN_TRAINING_DIR=$(mktemp -d)
git init -b main "$VRN_TRAINING_DIR/repo"
git -C "$VRN_TRAINING_DIR/repo" commit --allow-empty -m "Training baseline"
cd "$VRN_TRAINING_DIR/repo"
vrn desk start -port 8792 -data "$VRN_TRAINING_DIR/desk" -project -repo "$PWD"
```

Keep this terminal running and note `VRN_TRAINING_DIR` for restart verification. Open `http://127.0.0.1:8792/` in your browser and point your AI agent at `$VRN_TRAINING_DIR/repo` with `-port 8792`.

---

## First End-to-End Result

In the snippets below, `REV`, `TASK`, `RUN`, and `REQUEST` are values returned by the CLI. Always substitute the latest `rev` returned by `brief` or `next`.

### 1. From Proposal to Approved Criterion

The **agent** runs commands from the training repository, fetching the current `rev` and submitting a proposal with an explicit write scope and verification scenario:

```sh
vrn agent -port 8792 brief
vrn agent -port 8792 proposal -rev "$REV" -title "Document text file encoding" \
  -body "Add format.txt containing a single UTF-8 line." \
  -row "File format.txt contains exactly the line UTF-8." \
  -path format.txt -check "Encoding recorded on a single line"
```

The **operator** opens the returned URL in Desk, checks the allowed path and required check scenario, and approves the proposal and plan (**A2**). Pass the created task key (for example `VRN-1`) to the agent and verify in `next` that part `R1` is ready to start.

### 2. Isolated Worktree, Diff, and Evidence

The **agent** creates a dedicated Git worktree from `main`, starts the run, and verifies write permissions via `check-write` before editing any file:

```sh
git worktree add -b feat/first-format ../first-format main
cd ../first-format
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 start "$TASK" -rev "$REV" -part R1
vrn agent -port 8792 check-write "$TASK" -run "$RUN" -part R1 -path format.txt
```

Once `check-write` returns `allowed: true`, the agent writes the file, creates a single commit, and runs the independent read-only evaluator against the exact `HEAD` commit:

```sh
printf 'UTF-8\n' > format.txt
git add format.txt
git commit -m "Specify UTF-8 encoding"
vrn agent -port 8792 evaluate -ref HEAD -cmd "printf 'UTF-8\n' | cmp -s format.txt -"
```

Verify `passed: true` and `dirty_after_eval: false`, fetch the latest `rev`, and submit the result with scenario evidence matching the plan:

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

The **operator** opens the review link. **Diff -> Files** displays the added `UTF-8` line, and **Diff -> Scenarios** shows the recorded **A0** evidence. Confirm it matches the criterion and click **Approve** (**A2**). Merging into `main` (**A4**) is a separate action in the task footer, validated against per-task `updated_rev` and live Git pins.

### 3. Inspecting the Decision After Restart

Save `request` and the review URL. Stop `vrn-desk` with `Ctrl+C`, then restart it with the same port, `-data` directory, and repository path. Opening the saved link shows the persisted approval, and the agent can query its state cleanly:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 review "$REQUEST"
vrn agent -port 8792 wait -request "$REQUEST" -timeout 2m
```

---

## Connecting a Real Workspace

Once you finish the sandbox exercise, run the following **operator** commands from the root of your working Git repository. Preview with `--dry-run`, then choose either `local_only` or `tracked` mode:

```sh
# 1. Dry-run preview with zero writes
vrn init --local-only --dry-run

# 2a. Local-only onboarding (writes ignore rules only to .git/info/exclude)
vrn init --local-only

# 2b. Or tracked team onboarding with OpenSpec and managed Git hooks
vrn init --git-hooks

# 3. Start your primary Desk
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

In a second terminal inside the same repository, run `vrn doctor` to verify PostgreSQL 17, Git, hooks, `adr_mediation`, and `vrn-desk`, then open the cockpit with `vrn open inbox` (or launch workers directly from Coordinator Chat via `M`).

---

## Measuring Early Results

To measure first-pass acceptance rate and rework over a time window, export `GET /api/metrics/optimization?window=7d` from an authenticated Desk session and summarize it with Python 3:

```sh
python3 scripts/review_yield.py < report.json
```

To measure repeated verification runs for a single plan part, save each `vrn agent evaluate -scenario ...` JSON output (including failed attempts) and pass them to the same script:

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
