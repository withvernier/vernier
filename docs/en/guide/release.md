# Releasing Vernier, `.dmg`, and GitHub Pages

Vernier releases are built from Git tags. Before tagging, confirm that all intended changes are merged into `main` on GitHub, your working tree is clean, and CI passed on that exact commit.

---

## Building and Verifying CLI Releases

1. Add a `## [vX.Y.Z]` section to [CHANGELOG.md](../../../CHANGELOG.md) -- everything up to the next level-2 heading becomes the GitHub Release notes.
2. Trigger the [Release](https://github.com/withvernier/vernier/actions/workflows/release.yml) workflow manually against `main` with the target version. A manual run validates builds and saves artifacts in Actions without creating a tag or publishing a release.
3. Verify both binaries (`vrn` and `vrn-desk`) for every target platform, the installer scripts, and `checksums.txt`. GitHub Actions zip archives may strip executable permissions; the macOS/Linux installer restores them automatically.
4. Once verified, push a signed or annotated `v*` tag on the tested commit to publish to [GitHub Releases](https://github.com/withvernier/vernier/releases). Never move an already published tag to a different commit.

Building a local release candidate from the repository root updates the target version folder in `dist/`:

```sh
make release VERSION=v0.5.2
cd dist/v0.5.2
shasum -a 256 -c checksums.txt
```

On Linux, run `sha256sum -c checksums.txt`. The primary release set includes `vrn` and `vrn-desk` for macOS and Linux (`amd64` and `arm64`). Windows builds are experimental: the presence of `install.ps1` alone does not guarantee both `.exe` binaries were uploaded.

---

## Packaging and Distributing macOS `.dmg` (`Vernier.app`)

The **`Vernier-<version>-<arch>.dmg`** disk image packages the standalone `Vernier.app` desktop application, embedded `vrn`, `vrn-agent`, and `vrn-desk` binaries, the Sliding Desk UI (9 languages), and a SHA-256-verified portable **PostgreSQL 17** runtime ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)). For end users, installation is straightforward: download the `.dmg`, verify its checksum, drag `Vernier.app` into **Applications**, and open it for a calm, read-only first run or demo sandbox.

### Local `.dmg` Build and Verification

```sh
# 1. Standalone disk image with bundled PostgreSQL 17 (default)
make macos-dmg VERSION=v0.5.2

# 2. Verify the disk image SHA-256 checksum
(cd dist && shasum -a 256 -c Vernier-v0.5.2-*.dmg.sha256)

# 3. Lightweight app build without bundled PG17 (for machines with system PG17)
BUNDLE_POSTGRES=0 make macos-app
```

### Signing, Notarization, and Publication

- `macos/build-dmg.sh` creates a compressed `.dmg` image via standard `hdiutil` with an `/Applications` shortcut and generates a `.sha256` checksum file.
- For public distribution to other Macs without Gatekeeper warnings, set `DEVELOPER_ID` (Apple Developer ID Application certificate) and `NOTARY_PROFILE` (`notarytool` profile). Without them, local builds use ad-hoc signing.
- Tag builds use [macos-release](https://github.com/withvernier/vernier/blob/main/docs/config-release.md). If all six Apple settings are empty, the workflow signs Vernier.app ad hoc and adds a Gatekeeper warning to the release. A full configuration enables Developer ID and notarization. Partial settings or signing errors stop publication. Manual previews always use ad hoc signing.
- Attach `Vernier-<version>-<arch>.dmg` and its separate `.dmg.sha256` file to the corresponding [GitHub Release](https://github.com/withvernier/vernier/releases). See [Native macOS App](macos-app.md) for installation details and fast daily updates.

---

## Verifying the Documentation Portal

From the repository root, run the commands below (requires Go, Bun, and Make):

```sh
make test-pages
make pages
cd docs-site
bun run preview --host 127.0.0.1
```

Open `/vernier/` at the address printed by VitePress and check the home page, Getting Started, Downloads, EN/RU switcher, and C4 diagram on both desktop and mobile viewports. Always edit source files in `docs/` and the generator in `scripts/pagesgen/`, since the next build overwrites `docs-site/content`.

---

## Publishing to GitHub Pages

The [Deploy GitHub Pages](https://github.com/withvernier/vernier/actions/workflows/pages.yml) workflow builds the portal on pushes to `main` and on manual dispatch. The `github-pages` artifact is retained for seven days. When Pages is disabled, the build runs in Actions and skips deployment.

Before enabling Pages, confirm who can access the site: it publishes architecture diagrams, ADRs, research dossiers, and OpenSpec specifications. On GitHub Free for organizations, Pages is available only for public repositories (see [GitHub Pages documentation](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages)).

To publish, open **Settings -> Pages -> Build and deployment -> Source -> GitHub Actions**, run the workflow on `main`, and verify the live URL in the `deploy` job summary (default domain: `https://withvernier.github.io/vernier/`).

## Related Reading

- [Native macOS App (`Vernier.app` and `.dmg`)](macos-app.md)
- [Getting Started with Vernier](getting-started.md)
- [ADR-0020: Native macOS App (`Vernier.app`) and `.dmg`](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0028: UI Internationalization and Multilingual Docs](../../adr/ADR-0028-i18n-and-multilingual-docs.md)
