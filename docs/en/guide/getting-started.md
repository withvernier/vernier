# Getting Started with Vernier

In this walkthrough, you will accept a proposal, approve an acceptance criterion, verify a diff with isolated test evidence, and inspect the approved decision after restarting the local Desk server. The first run uses an isolated demo and training database with a temporary Git repository. Connecting a real working project is covered at the end.

## Installation

On macOS and Linux, Vernier requires **Git 2.38+** (for contactless 3-way `git merge-tree`). You do **not** need to install PostgreSQL 17 manually into `PATH` to try Vernier: `vrn demo` and `vrn-desk` automatically detect an existing PostgreSQL 17 installation (in `PATH`, Homebrew, Postgres.app, or `/usr/lib/postgresql/17/bin`), and on a clean machine in demo/managed mode they download a SHA-256-verified portable PostgreSQL 17 runtime into `~/.vernier/runtime/` ([ADR-0019](../../adr/ADR-0019-zero-config-postgres-and-demo.md)). To enforce a system PostgreSQL 17 installation, pass `--pg-mode system` or set `VRN_PG_MODE=system` (see [System PostgreSQL 17 setup](../../dev/development.md)).

### Installer from a public release

Download the installer from the latest [GitHub Release](https://github.com/withvernier/vernier/releases) and inspect the script before running it. It verifies the SHA-256 checksum of every binary against `checksums.txt` and installs `vrn` and `vrn-desk` into `~/.local/bin`.

```sh
curl -fsSLO https://github.com/withvernier/vernier/releases/latest/download/install.sh
less ./install.sh
sh ./install.sh
export PATH="$HOME/.local/bin:$PATH"
vrn setup
```

### Build from source

Requires **Go 1.26.10+**, **Bun**, and **Make**.

```sh
git clone https://github.com/withvernier/vernier.git
cd vernier
make build
./bin/vrn setup --install-bin
```

If your shell cannot find `vrn`, add `~/.local/bin` to your `PATH`.

### Download a pinned version via GitHub CLI

Sign in with `gh auth login`. The snippet below targets macOS on Apple Silicon; replace `darwin-arm64` with `darwin-amd64`, `linux-amd64`, or `linux-arm64` for other platforms. Run it inside an empty directory.

```sh
(
  set -eu
  platform=darwin-arm64
  gh release download v0.3.0 -R withvernier/vernier \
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

### Native macOS app (`Vernier.app` and `.dmg`)

On macOS, you can run Vernier without a separate terminal or browser via the standalone **`Vernier.app`** bundle ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)), which packages the native Swift 6 shell, embedded `vrn-desk` with Sliding Desk UI, `vrn`/`vrn-agent` CLIs, and portable PostgreSQL 17:

```sh
make macos-install   # build and install /Applications/Vernier.app
make macos-dmg       # build standalone dist/Vernier-<version>-<arch>.dmg
make macos-sync      # fast in-place update (~5s, preserving bundled PG17)
```

See the [Native macOS App guide](macos-app.md) for multi-window peer isolation, Menu Bar status, notifications, and `⌘⇧B` self-rebuild.

## Demo database & training sandbox

Commands in this section are run by the **operator**. To explore Sliding Desk immediately with seeded messages, a sample diff, and an embedded Git example without configuring PostgreSQL 17, run:

```sh
vrn demo --open
```

This starts an isolated demo Desk on port `8792` (`http://127.0.0.1:8792/#inbox`) backed by `~/.vernier-demo`. Useful flags: `--reset` (clean demo reset), `--data DIR`, `--port N`, and `--pg-mode auto|system|managed`.

To run a complete end-to-end cycle from proposal to acceptance in an isolated temporary Git repository, create a throwaway repo and data directory on port `8792`:

```sh
VRN_TRAINING_DIR=$(mktemp -d)
git init -b main "$VRN_TRAINING_DIR/repo"
git -C "$VRN_TRAINING_DIR/repo" commit --allow-empty -m "Training baseline"
cd "$VRN_TRAINING_DIR/repo"
vrn desk start -port 8792 -data "$VRN_TRAINING_DIR/desk" -project -repo "$PWD"
```

Keep this terminal running and note the path in `VRN_TRAINING_DIR` for restart verification. Open `http://127.0.0.1:8792/` in your browser and point your AI agent at `$VRN_TRAINING_DIR/repo` with `-port 8792`.

## First end-to-end result

In the snippets below, `REV`, `TASK`, `RUN`, and `REQUEST` are values returned by the CLI. Always substitute the latest `rev` returned by `brief` or `next`.

### 1. From proposal to approved criterion

The **agent** runs commands from the training repository, fetching the current `rev` and submitting a proposal with an explicit write scope and verification scenario:

```sh
vrn agent -port 8792 brief
vrn agent -port 8792 proposal -rev "$REV" -title "Document text file encoding" \
  -body "Add format.txt containing a single UTF-8 line." \
  -row "File format.txt contains exactly the line UTF-8." \
  -path format.txt -check "Encoding recorded on a single line"
```

The **operator** opens the returned URL in Desk, checks the allowed path and required check scenario, and approves the proposal and plan (**A2**). Pass the created task key (for example `VRN-1`) to the agent and verify in `next` that part `R1` is ready to start.

### 2. Isolated worktree, diff, and evidence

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

The **operator** opens the review link. **Diff -> Files** displays the added `UTF-8` line, and **Diff -> Scenarios** shows the recorded verification evidence. Confirm it matches the criterion and click **Approve**. Merging into `main` (**A4**) is always a separate, explicit operator action.

### 3. Inspecting the decision after restart

Save `request` and the review URL. Stop `vrn-desk` with `Ctrl+C`, then start it again with the same port, `-data` directory, and repository path. Opening the saved link shows the persisted approval, and the agent can query its state cleanly:

```sh
vrn agent -port 8792 next "$TASK"
vrn agent -port 8792 review "$REQUEST"
vrn agent -port 8792 wait -request "$REQUEST" -timeout 2m
```

## Connecting a real workspace

Once you have completed the sandbox exercise, run the following **operator** commands from the root of your working Git repository to initialize OpenSpec, install Git/agent hooks, and start your primary Desk on port `8791`:

```sh
vrn init --git-hooks
vrn desk start -project -repo "$PWD" -branch main -port 8791
```

In a second terminal inside the same repository, run `vrn doctor` to verify PostgreSQL 17, Git, hooks, and `vrn-desk`, then open the cockpit with `vrn open inbox`.

## Measuring early results

To measure first-pass acceptance rate and rework over a time window, export `GET /api/metrics/optimization?window=7d` from an authenticated Desk session and summarize it with Python 3:

```sh
python3 scripts/review_yield.py < report.json
```

To measure repeated verification runs for a single plan part, save each `vrn agent evaluate -scenario ...` JSON output (including failed attempts) and pass them to the same helper:

```sh
python3 scripts/review_yield.py attempt-1.json attempt-2.json
```

## Next steps

- [Native macOS App (`Vernier.app`)](macos-app.md)
- [Sliding Desk and Four Spaces](sliding-desk.md)
- [Built-in Coordinator and HQ](coordinator.md)
- [External Signals and Quarantine](external-signals.md)
- [Core Concepts Overview](../concepts/overview.md)
- [CLI Reference (`vrn` and `vrn agent`)](../../agent.md)
