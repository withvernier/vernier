# Releasing Vernier, `.dmg`, and GitHub Pages

Releases are cut from Git tags. Before tagging, confirm that all intended changes are merged to `main` on GitHub, the working tree is clean, and CI is green on that exact commit.

---

## Verifying CLI Release Artifacts

1. Add a `## [vX.Y.Z]` section to [CHANGELOG.md](../../../CHANGELOG.md). Everything up to the next level-2 heading becomes the GitHub Release notes.
2. Trigger the [Release](https://github.com/withvernier/vernier/actions/workflows/release.yml) workflow manually against `main` with the target version. A manual dispatch validates builds and uploads artifacts to Actions without creating a tag or publishing a release.
3. Verify both binaries (`vrn` and `vrn-desk`) for every target platform, the installers, and SHA-256 digests. GitHub Actions artifact zip archives may strip executable bits; the macOS/Linux installer restores them during installation.
4. Once verified, push a signed or annotated tag on the tested commit. Pushing a `v*` tag publishes to [GitHub Releases](https://github.com/withvernier/vernier/releases). Never move an already published tag to a different commit.

Building a local release candidate from the repository root replaces the selected version folder inside `dist`:

```sh
make release VERSION=v0.4.0
cd dist/v0.4.0
shasum -a 256 -c checksums.txt
```

On Linux, run `sha256sum -c checksums.txt`. The primary release set ships `vrn` and `vrn-desk` for macOS and Linux on `amd64` and `arm64`. Windows builds are experimental; the presence of `install.ps1` alone does not guarantee both `.exe` binaries were uploaded.

---

## Packaging and Distributing macOS `.dmg` (`Vernier.app`)

The native **`Vernier-<version>-<arch>.dmg`** installer bundles `Vernier.app` (Swift 6 + AppKit + `WKWebView`), embedded `vrn`/`vrn-agent`/`vrn-desk` binaries, the Sliding Desk UI (9 locales), and a SHA-256-verified portable **PostgreSQL 17** runtime ([ADR-0020](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)).

### Local `.dmg` Build and Verification

```sh
# 1. Standalone disk image with bundled PostgreSQL 17 (BUNDLE_POSTGRES=1 by default)
make macos-dmg VERSION=v0.4.0

# 2. Verify the disk image SHA-256 checksum
shasum -a 256 -c dist/Vernier-v0.4.0-*.dmg.sha256

# 3. Lightweight app build without bundled PG17 (for machines with system PG17)
BUNDLE_POSTGRES=0 make macos-app
```

### Signing, Notarization, and Publication

- `macos/build-dmg.sh` builds a compressed `UDZO` disk image via standard `/usr/bin/hdiutil` with an `/Applications` symlink and writes a `.sha256` checksum file.
- For public distribution to other Macs without Gatekeeper warnings, provide `DEVELOPER_ID` (Apple Developer ID Application certificate) and `NOTARY_PROFILE` (`notarytool` profile). Without them, local builds use ad-hoc signing (`codesign --sign -`).
- Attach `Vernier-<version>-<arch>.dmg` and its SHA-256 digest (including the entry in `checksums.txt`) to the corresponding [GitHub Release](https://github.com/withvernier/vernier/releases). See [Native macOS App](macos-app.md) for bundle layout and the fast inner development loop.

---

## Verifying the Documentation Portal

From the repository root, run the commands below (requires Go, Bun, and Make):

```sh
make test-pages
make pages
cd docs-site
bun run preview --host 127.0.0.1
```

Open `/vernier/` at the address printed by VitePress. Inspect the home page, Getting Started, Downloads, EN/RU switcher, and C4 diagram on both desktop and mobile viewports. Edit source documents in `docs/` and the generator in `scripts/pagesgen/`, because the next build overwrites `docs-site/content`.

---

## Publishing to GitHub Pages

The [Deploy GitHub Pages](https://github.com/withvernier/vernier/actions/workflows/pages.yml) workflow builds the portal on pushes to `main` and on manual dispatch. The `github-pages` artifact is retained for seven days. When Pages is disabled, the build still runs in Actions and skips the deploy step.

Before enabling Pages, verify who will be able to access the site: it publishes architecture diagrams, ADRs, research dossiers, and OpenSpec specifications. On GitHub Free for organizations, Pages is available only for public repositories (see [GitHub Pages documentation](https://docs.github.com/en/pages/getting-started-with-github-pages/what-is-github-pages)).

When Pages is enabled and publication is authorized, select **Settings -> Pages -> Build and deployment -> Source -> GitHub Actions**, run the workflow on `main`, and verify the live URL in the `deploy` job summary (default domain: `https://withvernier.github.io/vernier/`).

## Related Reading

- [Native macOS App (`Vernier.app` and `.dmg`)](macos-app.md)
- [Getting Started with Vernier](getting-started.md)
- [ADR-0020: Native macOS App (`Vernier.app`) and `.dmg`](../../adr/ADR-0020-macos-desktop-app-and-dmg.md)
- [ADR-0028: UI Internationalization and Multilingual Docs](../../adr/ADR-0028-i18n-and-multilingual-docs.md)
