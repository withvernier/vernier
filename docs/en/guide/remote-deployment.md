# Deploying Headless Vernier Server (Remote Mode)

Practical guide to deploying `vrn-desk` in server mode (`VRN_MODE=remote`) with an external PostgreSQL 17 database, a TLS reverse proxy (Caddy), OAuth2/OIDC authentication tied to Git accounts, and thin clients (Web UI / PWA, macOS `Vernier.app`, `vrn` CLI, and `vrn mcp`).

## Stack Architecture

- **`Dockerfile.remote`** -- lightweight multi-stage image (`debian:bookworm-slim`) without bundled PostgreSQL 17. Contains only `vrn-desk`, `vrn`, `vrn-agent`, `ca-certificates`, `curl`, and `git`, running as an unprivileged user `vernier` (UID `10001`).
- **`postgres`** (`postgres:17-alpine`) -- external PostgreSQL 17 database. For production, prefer a managed PostgreSQL 17 instance with TLS (`sslmode=verify-full`) and automated PITR backups.
- **`caddy`** (`caddy:2-alpine` + `deploy/Caddyfile.remote`) -- HTTPS termination (ACME / Let's Encrypt), `X-Forwarded-Proto`, `X-Forwarded-Host`, and `X-Forwarded-For` forwarding, and unbuffered streaming (`flush_interval -1`, `X-Accel-Buffering: no`) for `/api/events` and `/api/coordinator/chief/stream`.

## 1. Quick Start (Docker Compose)

1. Create a `.env` file next to `deploy/docker-compose.remote.yml` (or export the variables in your environment):

```env
VRN_PUBLIC_HOST=vernier.example.com
VRN_PUBLIC_URL=https://vernier.example.com

VRN_DB_USER=vernier
VRN_DB_PASSWORD=replace-with-strong-password
VRN_DB_NAME=vernier
# For the internal Docker network sidecar postgres:
VRN_DB_ALLOW_INSECURE_TLS=1

# For external managed PostgreSQL 17, uncomment and set VRN_DB_ALLOW_INSECURE_TLS=0:
# DATABASE_URL=postgres://vernier:password@pg.internal:5432/vernier?sslmode=verify-full
# VRN_DB_ALLOW_INSECURE_TLS=0

VRN_TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
VRN_ADMIN_LOGINS=your-git-login
VRN_MASTER_KEY=k1:<64-hex-chars>

VRN_OAUTH_GITHUB_CLIENT_ID=<client-id>
VRN_OAUTH_GITHUB_CLIENT_SECRET=<client-secret>
```

2. Start the stack:

```sh
docker compose -f deploy/docker-compose.remote.yml --env-file deploy/.env up -d --build
```

3. Verify readiness and advertised capabilities:

```sh
curl -i https://vernier.example.com/readyz
curl -sS https://vernier.example.com/api/capabilities
```

Expected responses: `204 No Content` from `/readyz`, and JSON with `"mode": "remote"` and configured `auth_providers` from `/api/capabilities`.

## 2. OAuth2 / OIDC Identity Providers

Vernier requests minimal identity-only scopes (never `repo` or `write_repository`). The callback URL follows `https://<domain>/api/auth/callback/{provider}`.

### GitHub (or GitHub Enterprise Server)

- **Authorization callback URL:** `https://vernier.example.com/api/auth/callback/github`
- **Scopes:** `read:user user:email`
- **Environment variables:**
  - `VRN_OAUTH_GITHUB_CLIENT_ID`
  - `VRN_OAUTH_GITHUB_CLIENT_SECRET`
  - For self-hosted GHES, also set `VRN_OAUTH_GITHUB_URL=https://github.corp.example`, optionally `VRN_OAUTH_GITHUB_API_URL=https://github.corp.example/api/v3`, and add the origin to `VRN_OAUTH_ISSUER_ALLOWLIST`.

### GitLab (gitlab.com or self-hosted)

- **Redirect URI:** `https://vernier.example.com/api/auth/callback/gitlab`
- **Scopes:** `openid`, `profile`, `email`, `read_user`
- **Environment variables:**
  - `VRN_OAUTH_GITLAB_CLIENT_ID`
  - `VRN_OAUTH_GITLAB_CLIENT_SECRET`
  - For self-hosted GitLab, set `VRN_OAUTH_GITLAB_URL=https://gitlab.corp.example` and add the origin to `VRN_OAUTH_ISSUER_ALLOWLIST`.

### Gitea

- **Redirect URI:** `https://vernier.example.com/api/auth/callback/gitea`
- **Scopes:** `read:user`, `read:email`
- **Environment variables:**
  - `VRN_OAUTH_GITEA_CLIENT_ID`
  - `VRN_OAUTH_GITEA_CLIENT_SECRET`
  - `VRN_OAUTH_GITEA_URL=https://git.corp.example` (required for Gitea)
  - `VRN_OAUTH_ISSUER_ALLOWLIST=https://git.corp.example`

## 3. First-Admin Bootstrap and Roles

- `VRN_ADMIN_LOGINS` -- comma-separated list of Git provider logins (for example, `alice,bob`). Matching users receive the `admin` project role on first OAuth2 login.
- `VRN_OAUTH_DEFAULT_ROLE` -- default role for new users not listed in `VRN_ADMIN_LOGINS` (defaults to `viewer`).
- Once signed in, admins manage project members (`admin`, `maintainer`, `member`, `viewer`), scoped API tokens (`vrn_pat_`, `vrn_agt_`, `vrn_con_`), and per-user encrypted Git secrets (`pr_publish`) from Settings.

## 4. Generating `VRN_MASTER_KEY`

`VRN_MASTER_KEY` encrypts per-user Git secrets (such as scoped PR publishing tokens in `actor_encrypted_secret`) using AES-256-GCM AEAD. Format: `<key-id>:<64-hex-chars>` (256-bit key).

```sh
printf 'VRN_MASTER_KEY=k1:%s\n' "$(openssl rand -hex 32)"
```

Store `VRN_MASTER_KEY` in a secret manager (Vault, AWS Secrets Manager, Kubernetes Secret) and never commit `.env` to Git.

## 5. Connecting Thin Clients

### Web UI and PWA

Open `https://vernier.example.com` in your browser and sign in via OAuth2 (`/api/auth/login/{provider}`) or a Personal Access Token (`vrn_pat_...` exchanged via `POST /api/auth/session`). The server issues an `HttpOnly; Secure; SameSite=Lax` cookie `vrn_user_session`. The Web UI supports PWA installation on desktop and mobile.

### macOS `Vernier.app` (`Cmd+Shift+K`)

1. Press `Cmd+Shift+K` (File -> Connect to Server) and enter `https://vernier.example.com`.
2. Choose an authentication method:
   - **OAuth / OIDC (`ASWebAuthenticationSession`):** the client reads `GET /api/capabilities`, opens `/api/auth/login/{provider}?redirect=vernier://auth-callback`, and stores the `vrn_user_session` cookie inside an isolated `WKWebsiteDataStore(forIdentifier: profile.id)`.
   - **Personal Access Token (`vrn_pat_...`):** the token is stored in macOS Keychain; before loading `WKWebView`, the app calls `POST /api/auth/session?include_token=1` with `Authorization: Bearer <pat>` and `X-VRN-Desk: 1`, setting `vrn_user_session` for `fetch()`, SSE, and review artifacts.
3. Optionally configure a SHA-256 certificate pin for corporate PKI. Local projects (`Local Project`) run independently and can stay open alongside Remote windows.

### CLI (`vrn login`)

Mint a personal token (`vrn_pat_...`) or agent token (`vrn_agt_...`) in Web UI Settings and sign in from your workstation:

```sh
vrn login --server https://vernier.example.com
```

Credentials are stored in Keychain (or `~/.config/vernier/credentials.json` with mode `0600`), and server profiles in `~/.config/vernier/config.yaml`. Pass `--server` or set `VRN_SERVER_URL` to target a specific remote server.

### IDE and Agents (`vrn mcp`)

Configure the local stdio-to-HTTPS proxy `vrn mcp` in your IDE (Cursor, Claude Code, Codex) without storing plaintext tokens in the repository:

```json
{
  "mcpServers": {
    "vernier": {
      "command": "vrn",
      "args": ["mcp", "--server", "https://vernier.example.com", "--project", "acme"]
    }
  }
}
```

## 6. Topology C1 (Remote Git Synchronization)

In Topology C1, local developer agents push run commits to the shared Git remote (`refs/vernier/runs/<run_id>`), while `vrn-desk` operates on a server-side clone at `/workspace`:

- Bind-mount a repository clone with configured `origin` read/write access (SSH deploy key or service token) to `/workspace`.
- Enable server-side Git synchronization on `vernier`:
  - `VRN_GIT_AUTO_FETCH=1` -- automatically `git fetch` run refs before checks and diffs;
  - `VRN_GIT_PUSH_ON_MERGE=1` -- automatically `git push` the target branch after a server merge;
  - `VRN_GIT_REMOTE=origin` -- custom remote name when not `origin`.

## 7. Security Checklist

- **External PostgreSQL 17:** use managed PostgreSQL with `sslmode=verify-full`, set `VRN_DB_ALLOW_INSECURE_TLS=0`, and configure external backups / PITR (built-in local `pgops` and `BackupScheduler` are disabled when `DATABASE_URL` is set).
- **Trusted proxies (`VRN_TRUSTED_PROXIES`):** restrict CIDR ranges to your actual Caddy / Ingress subnet; never use `0.0.0.0/0`.
- **Self-hosted OAuth issuers:** add internal GitHub Enterprise / GitLab / Gitea domains to `VRN_OAUTH_ISSUER_ALLOWLIST` (`https://` only).
- **Secrets:** keep `DATABASE_URL`, `VRN_MASTER_KEY`, and `VRN_OAUTH_*_CLIENT_SECRET` in a secret manager and rotate tokens periodically.
- **Unbuffered SSE:** if replacing Caddy with Nginx or Envoy, disable response buffering (`proxy_buffering off;`, `X-Accel-Buffering: no`) and raise read timeouts for `/api/events` and `/api/coordinator/chief/stream`.
- **Process isolation:** `Dockerfile.remote` runs as UID `10001` (`vernier`) with mode `0700` on `/data` and `/var/tmp/vernier-eval`.
