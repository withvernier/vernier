# Build, release and installation settings

CI reads the Go version from `go.mod` and the Bun version from `.bun-version`. The Dockerfile and the shared Ollama image in Compose pin OCI index digests so both supported architectures resolve from the same versioned image. When updating a tool, update its version or tag and digest together, then rerun the release configuration checks and the affected suites. Desk CI expects PostgreSQL 17 and checks `postgres`, `pg_ctl`, `initdb`, `pg_dump` and `psql` before setting `VRN_PG_BIN`.

`scripts/release-platforms.tsv` lists the artifacts for each platform. Darwin and Linux CLI pairs are required on arm64 and amd64. Windows CLI pairs are optional unless `RELEASE_STRICT_WINDOWS=1`. The macOS DMG is required on arm64. Release verification checks every required file and checksum. The Unix and PowerShell installers expose `--list-assets` and `-ListAssets` for platform checks that do not download or install anything.

## macOS signing

Local builds default to ad hoc signing. A manual preview uses `macos-build-preview`, signs Vernier.app ad hoc and never publishes. A tag build uses the `macos-release` environment. Restrict it to release tags and authorized reviewers.

- **All six settings empty.** The workflow checks the ad hoc app signature and the DMG checksum. GitHub release notes warn that Apple has not verified the developer or notarized the app. Gatekeeper may block the first launch.
- **All six settings configured.** Set the variable `MACOS_DEVELOPER_ID` to the full Developer ID Application identity. Store `MACOS_CERTIFICATE_P12` (base64), `MACOS_CERTIFICATE_PASSWORD`, `MACOS_APPLE_ID`, `MACOS_APPLE_TEAM_ID` and `MACOS_NOTARY_PASSWORD` as environment secrets. The workflow loads the certificate in a temporary keychain, checks both signatures and validates the notarization ticket before uploading the DMG.
- **Partial configuration or failed signing.** The release stops. An import or notarization failure also stops publication. The workflow never retries with an ad hoc signature.

The `.dmg.sha256` file covers the disk image. `checksums.txt` covers the CLI binaries.

## Installation

`VERNIER_APP_DST` selects the local macOS app path for install, sync and dogfood. It defaults to `/Applications/Vernier.app` and accepts an absolute `.app` path. Install and sync verify any existing bundle at this path, and stop only processes using its executables. Use `--no-launch` on the scripts when the app should stay closed.

The CLI installers support `VRN_REPO`, `VRN_VERSION` and `VRN_INSTALL_DIR`. With `VRN_BASE_URL`, provide `VRN_CHECKSUMS_SHA256` for the mirror's exact `checksums.txt`. Obtain that digest from a trusted copy of the release manifest, independently of the mirror. Mirrors use HTTPS, with loopback HTTP available for local testing. The installers verify both binary checksums before replacing either executable. They send `GITHUB_TOKEN` only to `https://github.com` on the default download route and discard authorization on a cross-origin redirect.
