# Деплой headless-сервера Vernier (Remote Mode)

Практическое руководство по развёртыванию `vrn-desk` в серверном режиме (`VRN_MODE=remote`) с внешним PostgreSQL 17, TLS reverse proxy (Caddy), OAuth2/OIDC-аутентификацией и подключением тонких клиентов (Web UI / PWA, macOS `Vernier.app`, `vrn` CLI и `vrn mcp`).

## Архитектура стека

- **`Dockerfile.remote`** — облегчённый multi-stage образ (`debian:bookworm-slim`) без встроенного PostgreSQL 17. Внутри только `vrn-desk`, `vrn`, `vrn-agent`, `ca-certificates`, `curl` и `git`. Процесс работает от непривилегированного пользователя `vernier` (UID `10001`).
- **`postgres`** (`postgres:17-alpine`) — внешняя база данных PostgreSQL 17. В production предпочтительнее managed PostgreSQL 17 с TLS (`sslmode=verify-full`) и автоматическим PITR.
- **`caddy`** (`caddy:2-alpine` + `deploy/Caddyfile.remote`) — терминация HTTPS (ACME/Let's Encrypt), проброс `X-Forwarded-Proto`, `X-Forwarded-Host`, `X-Forwarded-For` и немедленный сброс буфера (`flush_interval -1`, `X-Accel-Buffering: no`) для SSE-потоков `/api/events` и `/api/coordinator/chief/stream`.

## 1. Быстрый старт (Docker Compose)

1. Создайте файл `.env` рядом с `deploy/docker-compose.remote.yml` (или экспортируйте переменные в окружение):

```env
VRN_PUBLIC_HOST=vernier.example.com
VRN_PUBLIC_URL=https://vernier.example.com

VRN_DB_USER=vernier
VRN_DB_PASSWORD=replace-with-strong-password
VRN_DB_NAME=vernier
# Для sidecar postgres внутри внутренней сети Docker:
VRN_DB_ALLOW_INSECURE_TLS=1

# Для внешнего managed PostgreSQL 17 раскомментируйте и уберите VRN_DB_ALLOW_INSECURE_TLS=1:
# DATABASE_URL=postgres://vernier:password@pg.internal:5432/vernier?sslmode=verify-full
# VRN_DB_ALLOW_INSECURE_TLS=0

VRN_TRUSTED_PROXIES=10.0.0.0/8,172.16.0.0/12,192.168.0.0/16
VRN_ADMIN_LOGINS=your-git-login
VRN_MASTER_KEY=k1:<64-hex-chars>

VRN_OAUTH_GITHUB_CLIENT_ID=<client-id>
VRN_OAUTH_GITHUB_CLIENT_SECRET=<client-secret>
```

2. Запустите стек:

```sh
docker compose -f deploy/docker-compose.remote.yml --env-file deploy/.env up -d --build
```

3. Проверьте готовность сервера и доступные провайдеры:

```sh
curl -i https://vernier.example.com/readyz
curl -sS https://vernier.example.com/api/capabilities
```

Ожидаемые ответы: `204 No Content` на `/readyz` и JSON с `"mode": "remote"` и списком `auth_providers` на `/api/capabilities`.

## 2. Настройка OAuth2 / OIDC провайдеров

Vernier запрашивает только минимальные identity-scopes (без `repo` / `write_repository`). Точный путь callback зависит от имени провайдера: `https://<domain>/api/auth/callback/{provider}`.

### GitHub (или GitHub Enterprise Server)

- **Authorization callback URL:** `https://vernier.example.com/api/auth/callback/github`
- **Scopes (запрашиваются сервером):** `read:user user:email`
- **Переменные окружения:**
  - `VRN_OAUTH_GITHUB_CLIENT_ID`
  - `VRN_OAUTH_GITHUB_CLIENT_SECRET`
  - Для self-hosted GHES дополнительно задайте `VRN_OAUTH_GITHUB_URL=https://github.corp.example`, при необходимости `VRN_OAUTH_GITHUB_API_URL=https://github.corp.example/api/v3` и добавьте хост в `VRN_OAUTH_ISSUER_ALLOWLIST`.

### GitLab (gitlab.com или self-hosted)

- **Redirect URI:** `https://vernier.example.com/api/auth/callback/gitlab`
- **Scopes:** `openid`, `profile`, `email`, `read_user`
- **Переменные окружения:**
  - `VRN_OAUTH_GITLAB_CLIENT_ID`
  - `VRN_OAUTH_GITLAB_CLIENT_SECRET`
  - Для self-hosted GitLab задайте `VRN_OAUTH_GITLAB_URL=https://gitlab.corp.example` и добавьте домен в `VRN_OAUTH_ISSUER_ALLOWLIST`.

### Gitea

- **Redirect URI:** `https://vernier.example.com/api/auth/callback/gitea`
- **Scopes:** `read:user`, `read:email`
- **Переменные окружения:**
  - `VRN_OAUTH_GITEA_CLIENT_ID`
  - `VRN_OAUTH_GITEA_CLIENT_SECRET`
  - `VRN_OAUTH_GITEA_URL=https://git.corp.example` (обязателен для Gitea)
  - `VRN_OAUTH_ISSUER_ALLOWLIST=https://git.corp.example`

## 3. Bootstrap первого администратора и роли

- `VRN_ADMIN_LOGINS` — список логинов провайдера через запятую (например `alice,bob`). При первом входе через OAuth2 пользователь из этого списка получает роль `admin`.
- `VRN_OAUTH_DEFAULT_ROLE` — роль для новых пользователей, не входящих в `VRN_ADMIN_LOGINS` (по умолчанию `viewer`).
- После первичного входа управление участниками и выпуск ограниченных токенов (`vrn_pat_`, `vrn_agt_`, `vrn_con_`) доступны администратору в настройках сервера.

## 4. Генерация `VRN_MASTER_KEY`

`VRN_MASTER_KEY` используется для AEAD-шифрования секретов (например, персональных токенов публикации PR в `actor_encrypted_secret`). Формат: `<key-id>:<64-hex-chars>` (256-битный ключ).

```sh
printf 'VRN_MASTER_KEY=k1:%s\n' "$(openssl rand -hex 32)"
```

Храните ключ в менеджере секретов (Vault, AWS Secrets Manager, Kubernetes Secret) и не коммитьте `.env` в Git.

## 5. Подключение клиентов

### Web UI и PWA

Откройте `https://vernier.example.com` в браузере и войдите через настроенного OAuth2-провайдера (`/api/auth/login/{provider}`). После входа сервер устанавливает `HttpOnly; Secure; SameSite=Lax` cookie `vrn_user_session`. Приложение поддерживает установку как PWA на desktop и mobile.

### macOS `Vernier.app` (`Cmd+Shift+K`)

1. Нажмите `Cmd+Shift+K` (File -> Connect to Server) и введите `https://vernier.example.com`.
2. Выберите способ аутентификации:
   - **OAuth / OIDC (`ASWebAuthenticationSession`):** клиент автоматически читает `GET /api/capabilities`, выбирает доступного провайдера и открывает `/api/auth/login/{provider}?redirect=vernier://auth-callback`, сохраняя cookie `vrn_user_session` в изолированном `WKWebsiteDataStore(forIdentifier: profile.id)`.
   - **Personal Access Token (`vrn_pat_...`):** токен хранится в macOS Keychain; перед загрузкой `WKWebView` клиент выполняет `POST /api/auth/session?include_token=1` с `Authorization: Bearer <pat>` и `X-VRN-Desk: 1`, устанавливая cookie `vrn_user_session` для `fetch()`, SSE и артефактов ревью.
3. При необходимости укажите SHA-256 пин сертификата для корпоративного PKI. Локальный режим (`Local Project`) работает независимо и может быть открыт параллельно в соседнем окне.

### CLI (`vrn login`)

Выпустите персональный токен (`vrn_pat_...`) в Web UI и выполните вход на рабочей машине:

```sh
vrn login --server https://vernier.example.com
```

Токен сохраняется в Keychain (или в `~/.config/vernier/credentials.json` с правами `0600`), а профиль сервера — в `~/.config/vernier/config.yaml`. Для явного указания сервера используйте `--server` или переменную окружения `VRN_SERVER_URL`.

### IDE и агенты (`vrn mcp`)

Подключите локальный stdio-прокси `vrn mcp` в конфигурации MCP вашей IDE (Cursor, Claude Code, Codex) без хранения plaintext-токенов в репозитории:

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

## 6. Топология C1 (Git-синхронизация удалённого репозитория)

В Топологии C1 локальные агенты разработчиков публикуют коммиты прогона в удалённый Git-remote (`refs/vernier/runs/<run_id>`), а сервер `vrn-desk` работает с серверным клоном репозитория в `/workspace`:

- Примонтируйте клон репозитория на хосте в `/workspace` с настроенным `origin` и доступом на чтение/запись (SSH deploy key или сервисный токен).
- Включите серверную синхронизацию в окружении `vernier`:
  - `VRN_GIT_AUTO_FETCH=1` — автоматический `git fetch` перед проверками и диффами;
  - `VRN_GIT_PUSH_ON_MERGE=1` — автоматический `git push` целевой ветки в remote после серверного merge;
  - `VRN_GIT_REMOTE=origin` — имя remote при использовании нестандартного имени.

## 7. Чек-лист безопасности

- **Внешний PostgreSQL 17:** в production используйте managed PostgreSQL с `sslmode=verify-full`, отключите `VRN_DB_ALLOW_INSECURE_TLS` (`0`) и настройте регулярные бэкапы / PITR (встроенный `BackupScheduler` и локальный `pgops` при заданном `DATABASE_URL` отключены).
- **Доверенные прокси (`VRN_TRUSTED_PROXIES`):** сузьте CIDR до реальной подсети Caddy/Ingress-контроллера; не задавайте `0.0.0.0/0`.
- **Self-hosted OAuth issuers:** добавляйте внутренние GitHub Enterprise / GitLab / Gitea домены в `VRN_OAUTH_ISSUER_ALLOWLIST` (только `https://`).
- **Секреты:** храните `DATABASE_URL`, `VRN_MASTER_KEY` и `VRN_OAUTH_*_CLIENT_SECRET` в защищённом хранилище секретов; периодически ротируйте PAT и OAuth-секреты.
- **SSE без буферизации:** при замене Caddy на Nginx или Envoy обязательно отключите буферизацию (`proxy_buffering off;`, `X-Accel-Buffering: no`) и увеличьте read timeout для `/api/events` и `/api/coordinator/chief/stream`.
- **Изоляция процесса:** контейнер `Dockerfile.remote` запускается от UID `10001` (`vernier`), а рабочие директории `/data` и `/var/tmp/vernier-eval` имеют права `0700`.
