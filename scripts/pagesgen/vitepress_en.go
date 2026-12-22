//go:build pagesgen

package pagesgen

import (
	"fmt"
	"strings"
)

func enPlural(n int, singular, plural string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, singular)
	}
	return fmt.Sprintf("%d %s", n, plural)
}

func enGuidePageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/en/guide/getting-started.md",
			OutRel:        "guide/getting-started.md",
			SidebarText:   "Getting Started",
			Link:          "/guide/getting-started",
			FallbackTitle: "Getting Started with Vernier",
			Description:   "Install Vernier, launch zero-config vrn demo, initialize OpenSpec, and run your first verified work cycle.",
		},
		{
			SrcRel:        "docs/en/guide/macos-app.md",
			OutRel:        "guide/macos-app.md",
			SidebarText:   "macOS App (Vernier.app)",
			Link:          "/guide/macos-app",
			FallbackTitle: "Native macOS App (Vernier.app and .dmg)",
			Description:   "Standalone Vernier.app (Swift 6 + WKWebView) with embedded vrn-desk, PostgreSQL 17, multi-window peer isolation, and fast macos-sync (ADR-0020).",
		},
		{
			SrcRel:        "docs/en/guide/sliding-desk.md",
			OutRel:        "guide/sliding-desk.md",
			SidebarText:   "Sliding Desk & Four Spaces",
			Link:          "/guide/sliding-desk",
			FallbackTitle: "Sliding Desk and Four Spaces",
			Description:   "The four spaces of Vernier (Desk, Coordinator Chat, Knowledge, Graph), pinned Anchor, Links rail, interactive C4, and dual-lens RealityGraph.",
		},
		{
			SrcRel:        "docs/en/guide/coordinator.md",
			OutRel:        "guide/coordinator.md",
			SidebarText:   "Coordinator Chat",
			Link:          "/guide/coordinator",
			FallbackTitle: "Built-in Coordinator and Coordinator Chat",
			Description:   "MWIS wave scheduler, suggest / armed / paused modes, isolated CLI workers (codex, claude, agy), Quarantined Intake Spoke, and Action Cards.",
		},
		{
			SrcRel:        "docs/en/guide/external-signals.md",
			OutRel:        "guide/external-signals.md",
			SidebarText:   "External Signals & Quarantine",
			Link:          "/guide/external-signals",
			FallbackTitle: "External Signals, Quarantine, and Claims",
			Description:   "Ingesting .eml, Jira, and MCP notes into quarantine under 2D IFC and Graph Firewall, triaging quotes, and tracking divergence markers.",
		},
		{
			SrcRel:        "docs/en/guide/remote-deployment.md",
			OutRel:        "guide/remote-deployment.md",
			SidebarText:   "Remote Server Deployment",
			Link:          "/guide/remote-deployment",
			FallbackTitle: "Deploying Headless Vernier Server (Remote Mode)",
			Description:   "Deploying vrn-desk in remote mode with external PostgreSQL 17, Caddy TLS, Git OAuth2/OIDC, RBAC, and thin clients (ADR-0050..0053).",
		},
	}
}

func enConceptPageSpecs() []devPageSpec {
	return []devPageSpec{
		{
			SrcRel:        "docs/en/concepts/overview.md",
			OutRel:        "concepts/overview.md",
			SidebarText:   "Concepts Overview",
			Link:          "/concepts/overview",
			FallbackTitle: "Vernier Concepts Overview",
			Description:   "End-to-end mental model: Control Level A0-A4 checkpoints (with mandatory A0), independent part acceptance, RealityGraph, and 2D IFC.",
		},
		{
			SrcRel:        "docs/en/concepts/trust-and-claims.md",
			OutRel:        "concepts/trust-and-claims.md",
			SidebarText:   "Trust, Quarantine & Claims",
			Link:          "/concepts/trust-and-claims",
			FallbackTitle: "Trust Boundary, Quarantine, and Claims",
			Description:   "2D IFC (integrity x confidentiality), message provenance, claims, and evidence (ADR-0011, ADR-0013).",
		},
		{
			SrcRel:        "docs/en/concepts/reality-graph.md",
			OutRel:        "concepts/reality-graph.md",
			SidebarText:   "RealityGraph",
			Link:          "/concepts/reality-graph",
			FallbackTitle: "Bidirectional RealityGraph",
			Description:   "Five context layers, four epistemic edge levels, Graph Firewall, and anti-hub pruning (ADR-0014).",
		},
		{
			SrcRel:        "docs/en/concepts/spatial-navigation.md",
			OutRel:        "concepts/spatial-navigation.md",
			SidebarText:   "Spatial Navigation",
			Link:          "/concepts/spatial-navigation",
			FallbackTitle: "Spatial Navigation, Sliding Desk & Dual-Lens Graph",
			Description:   "Entry-agnostic navigation, pinned Anchor, Links rail, and dual-lens RealityGraph (ADR-0015).",
		},
		{
			SrcRel:        "docs/en/concepts/coordinator-agent.md",
			OutRel:        "concepts/coordinator-agent.md",
			SidebarText:   "Coordinator Agent (Chief of Staff)",
			Link:          "/concepts/coordinator-agent",
			FallbackTitle: "Three-Loop Coordinator Agent (Chief of Staff)",
			Description:   "Quarantined Intake Spoke (0 tools), Event Coalescer, Per-Turn CLI Resume, Action Cards, and MWIS (ADR-0021).",
		},
	}
}

func buildVitePressHomeENMD(arch archManifest, stats Stats, lctx LinkContext) string {
	repoURL := "https://github.com/" + lctx.GitHubRepo
	releasesURL := repoURL + "/releases"
	dossierCount := len(researchPageSpecs()) - 1

	var b strings.Builder
	writeVitePressHomeENFrontmatter(&b, arch, stats, dossierCount, releasesURL)

	b.WriteString("## The Four Spaces of Vernier\n\n")
	b.WriteString("Decide on the **Desk**, orchestrate parallel agents in **Coordinator Chat**, explore living contracts in **Knowledge**, and trace cross-layer dependencies in **Graph**.\n\n")
	b.WriteString("<div class=\"vrn-concept-grid vrn-spaces-grid\">\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-stream\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">01 · Desk (Sliding Desk)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Decision Stream, Anchor &amp; <span class=\"vrn-pill vrn-pill-danger\">≠</span> Signal</div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\"><strong>Awaiting Decision</strong> (A1–A4), quarantined <strong>External Signals</strong> (<code>ADR-0013</code>), and <strong>Recently in main</strong>. Sliding sheets with a pinned Anchor (<code>ADR-0015</code>) and <strong>Verify / To Plan / Dispute</strong> actions.</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-hq\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">02 · Coordinator Chat</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">MWIS Waves &amp; 3-Loop Chief of Staff</div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\"><code>suggest / armed / paused</code> modes, isolated CLI workers (<code>codex</code>, <code>claude</code>, <code>agy</code>), <strong>Quarantined Intake Spoke</strong> (<code>0 tools</code>), and editable <strong>Action Cards</strong> (<code>ADR-0021</code>).</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-panes\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">03 · Knowledge (OpenSpec · ADR · C4)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Living Contracts Instead of Stale Wikis</div>\n")
	b.WriteString(fmt.Sprintf("    <p class=\"vrn-concept-body\">Versioned OpenSpec contracts (%s), <code>ADR-0001..ADR-%04d</code> registry, interactive C4 map (%s), hybrid search, and 2D IFC context zones.</p>\n",
		enPlural(stats.SpecCount, "specification", "specifications"),
		stats.ADRCount,
		enPlural(stats.ComponentCount, "component", "components")))
	b.WriteString("  </div>\n")
	b.WriteString("  <div class=\"vrn-concept-card tone-truth\">\n")
	b.WriteString("    <span class=\"vrn-concept-eyebrow\">04 · Graph (RealityGraph)</span>\n")
	b.WriteString("    <div class=\"vrn-concept-title\">Five Layers &amp; Two Lenses via <code>G</code> / <code>V</code></div>\n")
	b.WriteString("    <p class=\"vrn-concept-body\">Bidirectional graph (<code>ADR-0014</code>) with 4 epistemic levels (<code>≠</code>, <code>✓</code>, <code>◇</code>, <code>?</code>), <code>concurrent_touch</code> Collision Radar (<code>ADR-0016</code>), and Desk Horizon / Layer Map switching.</p>\n")
	b.WriteString("  </div>\n")
	b.WriteString("</div>\n\n")

	b.WriteString("## First Run\n\n")
	b.WriteString("Install the [CLI and local Desk server](/guide/downloads) or build [`Vernier.app` for macOS](/guide/macos-app). To try tasks, diffs, and Control Level A0–A4 acceptance in an isolated sandbox repository, run:\n\n")
	b.WriteString("```sh\nvrn demo --open\n```\n\n")
	b.WriteString("Follow the [Getting Started guide](/guide/getting-started) to walk from your first proposal to verified acceptance.\n\n")

	writeVitePressHomeENTables(&b, stats, dossierCount, lctx)
	return b.String()
}

func writeVitePressHomeENTables(b *strings.Builder, stats Stats, dossierCount int, lctx LinkContext) {
	b.WriteString("## Control Level & Participation Checkpoints A0–A4\n\n")
	b.WriteString("Mandatory A0 checks always run automatically, while Control Level A0–A4 governs which decisions surface in the local `vrn-desk` cockpit ([ADR-0012](/adr/ADR-0012)).\n\n")
	b.WriteString("| Level | Action | Responsibility Boundary |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString("| **A0** | Mandatory Automated Git & Code Checks | Deterministic `tree_sha`, write-scope, secret scanning, OpenSpec, `Reflexion`, and AST `test-guard` checks with zero human friction. |\n")
	b.WriteString("| **A1** | Context Clarification | Short multiple-choice prompt in a thread or confirmation of an ambiguous external signal link. |\n")
	b.WriteString("| **A2** | Plan & Independent Part Acceptance | Approving an OpenSpec plan and write scopes, plus accepting individual work parts backed by scenario evidence. |\n")
	b.WriteString("| **A3** | Critical Change | Dedicated escalation for contract/criterion changes or temporary waivers with a required contrastive alternative (`foil`). |\n")
	b.WriteString("| **A4** | Local Branch Merge | Explicit developer confirmation for fast-forward or contactless 3-way `git merge-tree` into the target branch. |\n\n")

	adrHighlight := fmt.Sprintf("`ADR-0001..ADR-%04d`", stats.ADRCount)
	if hasADRInContext(lctx, "ADR-0020") && hasADRInContext(lctx, "ADR-0021") {
		adrHighlight += ", including [ADR-0020](/adr/ADR-0020) and [ADR-0021](/adr/ADR-0021)"
	}

	b.WriteString("See [RealityGraph (ADR-0014)](/adr/ADR-0014) and [Sliding Desk navigation (ADR-0015)](/adr/ADR-0015).\n\n## Live Repository Snapshot\n\n")
	b.WriteString("Portal pages are generated directly from `openspec/` and `docs/` on every build.\n\n")
	b.WriteString("| Section | Current Snapshot | Open |\n")
	b.WriteString("| :--- | :--- | :--- |\n")
	b.WriteString("| **Guide** | Getting started, `Vernier.app` (.dmg), Sliding Desk four spaces, Coordinator Chat, External Signals, CLI, and Releases | [Open Guide](/guide/getting-started) |\n")
	b.WriteString("| **Concepts** | Mental model, 2D IFC trust/claims, RealityGraph, spatial navigation, and 3-loop Chief of Staff | [Open Concepts](/concepts/overview) |\n")
	b.WriteString(fmt.Sprintf("| **Research** | %s (CaMeL, FIDES, Progent, Magentic-UI, Proactive Agent, Reflexion, IFC, HCI) | [Open Research](/research/) |\n",
		enPlural(dossierCount, "research dossier", "research dossiers")))
	b.WriteString(fmt.Sprintf("| **C4 Architecture** | %s · %s · %s · %s code -> test | [Open C4 Map](/architecture/) |\n",
		enPlural(stats.ContainerCount, "container", "containers"),
		enPlural(stats.ComponentCount, "component", "components"),
		enPlural(stats.RelationCount, "relation", "relations"),
		enPlural(stats.TraceCount, "trace", "traces")))
	b.WriteString(fmt.Sprintf("| **OpenSpec** | %s · %s · %s | [OpenSpec Catalog](/specs/) |\n",
		enPlural(stats.SpecCount, "specification", "specifications"),
		enPlural(stats.RequirementCount, "requirement", "requirements"),
		enPlural(stats.ScenarioCount, "scenario", "scenarios")))
	b.WriteString(fmt.Sprintf("| **ADR Registry** | %s (%d accepted · %d proposed): %s | [All ADRs](/adr/) |\n",
		enPlural(stats.ADRCount, "decision", "decisions"),
		stats.AcceptedADRCount, stats.ProposedADRCount, adrHighlight))
	b.WriteString("| **CLI Reference** | Operator `vrn`, unprivileged `vrn agent`, and native `vrn hook` commands | [CLI Reference](/guide/cli) |\n")
	b.WriteString("| **For Developers** | Code map, HTTP/SSE/Coordinator/MCP API, hooks, A4 merge checks, Web UI, data model (`sqlc`) | [Developer Guide](/dev/) |\n")
}

func writeVitePressHomeENFrontmatter(b *strings.Builder, arch archManifest, stats Stats, dossierCount int, releasesURL string) {
	b.WriteString("---\n")
	b.WriteString("layout: home\n")
	b.WriteString("title: Vernier\n")
	b.WriteString("titleTemplate: Four Spaces · Coordinator Chat · Vernier.app · SDD Harness\n")
	b.WriteString("hero:\n")
	b.WriteString("  name: Vernier\n")
	b.WriteString("  text: Local Decision Cockpit for AI Coding Agents\n")
	b.WriteString("  tagline: Freeze plans before code, isolate agents in Git worktrees, and inspect diffs with independent test evidence before merging.\n")
	b.WriteString("  actions:\n")
	b.WriteString("    - theme: brand\n")
	b.WriteString("      text: Getting Started\n")
	b.WriteString("      link: /guide/getting-started\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: Downloads\n")
	b.WriteString("      link: /guide/downloads\n")
	b.WriteString("    - theme: alt\n")
	b.WriteString("      text: GitHub Releases\n")
	b.WriteString("      link: " + yamlQuote(releasesURL) + "\n")
	b.WriteString("features:\n")
	features := []struct{ Title, Details, Link string }{
		{"Sliding Desk & Tasks", "Compare plans with diffs and inspect isolated verification evidence directly from each task sheet.", "/guide/sliding-desk"},
		{"Native macOS App", "Run Vernier.app with embedded vrn-desk and PostgreSQL 17, multi-window isolation, and Menu Bar status.", "/guide/macos-app"},
		{"Coordinator Chat", "Orchestrate non-conflicting MWIS agent waves, inspect live worker logs, and review Action Cards.", "/guide/coordinator"},
		{"RealityGraph", "Trace every task to C4 components, ADRs, and OpenSpec while catching file collisions early.", "/concepts/reality-graph"},
		{"Research Foundations", fmt.Sprintf("Explore the engineering foundations across %d curated research dossiers.", dossierCount), "/research/"},
		{fmt.Sprintf("Architecture & %d ADRs", stats.ADRCount), fmt.Sprintf("Inspect how %s is structured and why every trust boundary is split the way it is.", arch.System.Name), "/adr/"},
	}
	for _, f := range features {
		b.WriteString("  - title: " + yamlQuote(f.Title) + "\n")
		b.WriteString("    details: " + yamlQuote(f.Details) + "\n")
		b.WriteString("    link: " + yamlQuote(f.Link) + "\n")
	}
	b.WriteString("---\n\n")
}

func buildVitePressGettingStartedENMD(stats Stats, _ LinkContext) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Getting Started\n")
	b.WriteString("description: Install Vernier, initialize OpenSpec, verify your environment, and run your first work cycle.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Getting Started\n\n")
	b.WriteString("**Vernier** is a local-first Spec-Driven Development (SDD) harness for AI coding agents, combining a split CLI (`vrn` / `vrn agent`), a local server with PostgreSQL 17 (`vrn-desk`), and the Sliding Desk UI.\n\n")
	b.WriteString("## Prerequisites\n\n")
	b.WriteString("- **Git 2.38+** for contactless 3-way `git merge-tree`.\n")
	b.WriteString("- **PostgreSQL 17** (detected automatically or downloaded in zero-config demo mode per [ADR-0019](/adr/ADR-0019)).\n")
	b.WriteString("- **Go 1.26+** only if building from source.\n\n")
	b.WriteString("## 1. Install Binaries\n\n")
	b.WriteString("See [Downloads & Installation](/guide/downloads) for verified release scripts, GitHub CLI downloads, and source builds.\n\n")
	b.WriteString("## 2. Initialize Your Environment\n\n")
	b.WriteString("```sh\nvrn setup\ncd /path/to/your-repo\nvrn init --git-hooks\nvrn doctor\n```\n\n")
	b.WriteString("## 3. Launch Sliding Desk\n\n")
	b.WriteString("```sh\nvrn demo --open\n# or for your workspace:\nvrn desk start\nvrn open inbox\n```\n\n")
	b.WriteString("## Next Steps\n\n")
	b.WriteString(fmt.Sprintf("- [C4 Architecture](/architecture/) — %s, %s, and %s.\n",
		enPlural(stats.ContainerCount, "container", "containers"),
		enPlural(stats.ComponentCount, "component", "components"),
		enPlural(stats.TraceCount, "verified trace", "verified traces")))
	b.WriteString(fmt.Sprintf("- [OpenSpec Catalog](/specs/) — %s with requirements and scenarios.\n",
		enPlural(stats.SpecCount, "baseline specification", "baseline specifications")))
	b.WriteString(fmt.Sprintf("- [ADR Registry](/adr/) — all %s (%d accepted, %d proposed).\n",
		enPlural(stats.ADRCount, "architecture decision", "architecture decisions"),
		stats.AcceptedADRCount, stats.ProposedADRCount))
	b.WriteString("- [CLI Reference](/guide/cli) — operator `vrn` and unprivileged `vrn agent` commands.\n")
	return b.String()
}

func buildVitePressCLIENMD(agentMD string, lctx LinkContext) string {
	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: CLI Reference (vrn & vrn agent)\n")
	b.WriteString("description: Operator vrn commands and the unprivileged non-interactive JSON interface vrn agent.\n")
	b.WriteString("---\n\n")
	b.WriteString("# CLI Reference: `vrn` and `vrn agent`\n\n")
	b.WriteString("Operator commands (top-level `vrn`) are strictly separated from the unprivileged non-interactive JSON agent interface (`vrn agent`) per [ADR-0006](/adr/ADR-0006).\n\n")
	b.WriteString("## Operator Commands (`vrn`)\n\n")
	b.WriteString("| Command | Purpose |\n")
	b.WriteString("| :--- | :--- |\n")
	opCmds := [][2]string{
		{"vrn setup", "Install agent skills, vrn.rules, and local binaries into ~/.local/bin"},
		{"vrn init", "Initialize OpenSpec and 5-event security hooks in the current repository"},
		{"vrn doctor", "Verify PostgreSQL 17, Git, hooks, rules, and vrn-desk health (`-brownfield` / `-garden`)"},
		{"vrn status", "Show compact summary of inbox items, pending A1–A4 decisions, and merges"},
		{"vrn open [section]", "Open Sliding Desk in browser (`inbox`, `day`, `tasks`, `proposals`, `knowledge`, `threads`)"},
		{"vrn desk start|status", "Manage the local `vrn-desk` server"},
		{"vrn close VRN-N ...", "Operator-only task closure (`-status cancelled|superseded`, `-by`, `-reason`)"},
		{"vrn backup create|verify|restore|prune", "Checksum-verified PostgreSQL backups and restores"},
		{"vrn worktree audit|prune", "Audit and safely prune Git worktrees under `flock`"},
		{"vrn agent <cmd>", "Unprivileged JSON agent CLI (`brief`, `next`, `inbox`, `plan`, `submit`, `evaluate`, `spec validate`, `arch check`)"},
	}
	for _, row := range opCmds {
		b.WriteString(fmt.Sprintf("| `%s` | %s |\n", row[0], row[1]))
	}
	b.WriteString("\n")
	if strings.TrimSpace(agentMD) != "" {
		b.WriteString("## Agent Lifecycle Reference (`docs/agent.md`)\n\n")
		b.WriteString(rewriteMarkdownForVitePress(stripFirstH1(agentMD), "docs/agent.md", lctx))
		b.WriteString("\n")
	}
	return b.String()
}

func buildVitePressDownloadsENMD(repo, changelogMD string, lctx LinkContext) string {
	repoURL := "https://github.com/" + repo
	base := repoURL + "/releases/latest/download"
	releasesURL := repoURL + "/releases"

	var b strings.Builder
	b.WriteString("---\n")
	b.WriteString("title: Downloads & Installation\n")
	b.WriteString("description: Release binaries for vrn and vrn-desk, SHA-256 verification, macOS/Linux installers, and building from source.\n")
	b.WriteString("---\n\n")
	b.WriteString("# Downloads & Installation\n\n")
	b.WriteString(fmt.Sprintf("Release binaries for `vrn` and `vrn-desk` are published in [GitHub Releases](%s) alongside `checksums.txt` and installer scripts.\n\n", releasesURL))

	if name, url := macOSDownload(releasesURL, changelogMD); name != "" {
		b.WriteString("## Vernier for macOS (Apple Silicon)\n\n")
		fmt.Fprintf(&b, "Download [%s](%s) and its [SHA-256 file](%s.sha256) to the same folder.\n\n", name, url, url)
		fmt.Fprintf(&b, "In Terminal, run `shasum -a 256 -c %s.sha256` in that folder. If it prints `OK`, [install the app](/guide/macos-app).\n\n", name)
	}

	b.WriteString("## Install the CLI and Desk server {#install}\n\n")
	b.WriteString("Download the installer, inspect its contents first, and then run it. On Windows, use the PowerShell script when both `.exe` assets for your architecture are present in the release.\n\n")
	b.WriteString("::: code-group\n\n")
	b.WriteString("```sh [macOS / Linux (install.sh)]\n")
	fmt.Fprintf(&b, "curl -fsSLO %s/install.sh\nless ./install.sh\nsh ./install.sh\nexport PATH=\"$HOME/.local/bin:$PATH\"\nvrn setup\n", base)
	b.WriteString("```\n\n")
	b.WriteString("```powershell [Windows PowerShell (install.ps1)]\n")
	fmt.Fprintf(&b, "Invoke-WebRequest %s/install.ps1 -OutFile install.ps1\nGet-Content ./install.ps1\n./install.ps1\n", base)
	b.WriteString("```\n\n")
	b.WriteString("```sh [From source (Go)]\n")
	b.WriteString(fmt.Sprintf("git clone %s.git\n", repoURL))
	b.WriteString("cd vernier\n")
	b.WriteString("make build\n")
	b.WriteString("./bin/vrn setup --install-bin\n")
	b.WriteString("```\n\n")
	b.WriteString(":::\n\n")

	b.WriteString("### Download via GitHub CLI\n\n")
	b.WriteString("Sign in with `gh auth login`. Inside an empty directory, download both binaries, the installer, and `checksums.txt` from the same release. Replace `darwin-arm64` with your platform from the table below.\n\n")
	b.WriteString("```sh\n")
	fmt.Fprintf(&b, "gh release download --repo %s -p '*-darwin-arm64' -p checksums.txt -p install.sh\n", repo)
	b.WriteString("less ./install.sh\nVRN_BASE_URL=\"file://$PWD\" sh ./install.sh\n```\n\n")
	b.WriteString("The installer verifies the SHA-256 checksum of every binary against `checksums.txt` before installing into `~/.local/bin`.\n\n")

	b.WriteString("## Platform Binaries\n\n")
	b.WriteString("| Platform | Architecture | CLI (`vrn`) | Desk Server (`vrn-desk`) |\n")
	b.WriteString("| :--- | :--- | :--- | :--- |\n")
	published := []struct{ Label, OS, Arch string }{
		{"macOS (Apple Silicon)", "darwin", "arm64"},
		{"macOS (Intel)", "darwin", "amd64"},
		{"Linux (x86_64)", "linux", "amd64"},
		{"Linux (ARM64)", "linux", "arm64"},
	}
	for _, p := range published {
		cliAsset := fmt.Sprintf("vrn-%s-%s", p.OS, p.Arch)
		deskAsset := fmt.Sprintf("vrn-desk-%s-%s", p.OS, p.Arch)
		b.WriteString(fmt.Sprintf("| %s | `%s/%s` | [`%s`](%s/%s) | [`%s`](%s/%s) |\n",
			p.Label, p.OS, p.Arch, cliAsset, base, cliAsset, deskAsset, base, deskAsset))
	}
	b.WriteString("| Windows (x86_64) | `windows/amd64` | When included in release | When included in release |\n")
	b.WriteString("| Windows (ARM64) | `windows/arm64` | When included in release | When included in release |\n\n")

	b.WriteString(fmt.Sprintf("Additional release assets: [`checksums.txt`](%s/checksums.txt) · [`install.sh`](%s/install.sh) · [`install.ps1`](%s/install.ps1).\n\n",
		base, base, base))
	b.WriteString("To build the native macOS app **`Vernier.app`** and `.dmg` installer with bundled PostgreSQL 17, run `make macos-dmg` (see [Native macOS App](/guide/macos-app)).\n\n")
	b.WriteString("## First Steps After Installation\n\n")
	b.WriteString("Launch the demo sandbox with `vrn demo --open`, follow [Getting Started](/guide/getting-started), or inspect the [CLI Reference](/guide/cli).\n\n")

	if strings.TrimSpace(changelogMD) != "" {
		b.WriteString("## Changelog\n\n")
		b.WriteString(rewriteMarkdownForVitePress(stripFirstH1(changelogMD), "CHANGELOG.md", lctx))
		b.WriteString("\n")
	}
	return b.String()
}
