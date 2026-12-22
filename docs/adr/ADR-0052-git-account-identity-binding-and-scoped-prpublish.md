---
status: accepted
affects_c4: [desk, desk-orchestration, desk-transaction, gitcheck, security, model]
capabilities: [worktree-git, work-review, desk-workbench, mail]
---

# ADR-0052: Привязка идентичности пользователей к Git-аккаунтам и узко-скоупированный `prpublish`

> Уточняет продуктовую границу [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md), дополняет [ADR-0050](ADR-0050-remote-server-mode-authn-rbac-and-multi-user.md) и строго сохраняет принцип *No Human Surveillance* ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).

## Контекст

В командном удалённом сервере Vernier возникает задача аутентификации участников, синхронизации их прав доступа с правами на репозиторий, корректной атрибуции авторов коммитов при 3-way merge/откате и безопасной публикации веток/PR. При этом текущее состояние репозитория имеет три архитектурных расхождения:

1. **Продуктовая граница `ADR-0047`:** в [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) вшитые PR-клиенты и вендорские интеграции трекеров отнесены к *Explicit Non-Goals*. Для командной работы в `remote`-режиме требуется явно разграничить, что входит в минимальный опциональный адаптер идентичности и публикации ветки, а что по-прежнему остаётся вне границ Vernier.
2. **Небезопасный и неполный `prpublish`:** текущая реализация (`internal/gitcheck/prpublish/hosts.go`, `internal/gitcheck/prpublish/publish.go`, `internal/gitcheck/prpublish/provider_api.go`) использует один глобальный файл `~/.vernier/pr-tokens.json` или переменную `VRN_PR_TOKEN` и серверный `SSH_AUTH_SOCK`; неизвестные хосты молча трактуются как GitLab API, `internal/runtimeconfig/config.go` допускает только `github|gitlab` (поддержка **Gitea** отсутствует), а бесконтактное 3-way слияние (`internal/gitcheck/merge/threeway.go`) записывает системного автора `Vernier Desk <vrn-desk@local>`.
3. **Риск избыточных OAuth-скоупов и слежки за людьми:** запрос широких прав `repo`/`write_repository` при входе в систему превращает БД Vernier в точку компрометации всех репозиториев организации, а появление привязанных Git-аккаунтов создаёт соблазн собирать метрики продуктивности сотрудников, что прямо запрещено [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md).

## Решение

### 1. Уточнение продуктовой границы [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md)

В слой **Thin Shell / Opt-in Adapters** из [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) явно добавляются два минимальных адаптера, активируемых только в серверной конфигурации:

- **Git IdP AuthN Adapter (GitHub, GitLab, Gitea):** стандартный OAuth2/OIDC вход для привязки `actor` и синхронизации прав доступа к репозиторию;
- **Repo-Scoped `prpublish` Adapter (GitHub, GitLab, Gitea):** публикация проверенной ветки и создание/обновление PR как финализация A4.

При этом **Explicit Non-Goals** из [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md) сохраняются без ослаблений: Vernier не становится полноценным клиентом PR-дискуссий, трекером задач Jira/GitHub Issues или заменой веб-интерфейса Git-хостинга (внешние события продолжают приходить через внешний мост и карантинный `POST /api/ingest`).

### 2. Двухконтурное разделение: AuthN OAuth vs Repo-Scoped Git/PR Transport

Аутентификация пользователей и транспорт операций с репозиторием строго разделяются на два независимых контура с принципом минимальных привилегий:

- **Контур 1 — Вход пользователя (AuthN: OAuth2/OIDC + PKCE `S256` + `state`/`nonce`):**
  - Запрашиваются **строго минимальные identity-скоупы**:
    - GitHub: `read:user`, `user:email`;
    - GitLab: `openid`, `profile`, `email`, `read_user`;
    - Gitea: `read:user`, `read:email`.
  - **Запрещено** запрашивать широкий `repo`, `write_repository` или аналогичные права записи в репозитории при логине в Vernier: утечка сессионных или identity-данных не должна давать доступ к исходному коду и веткам других репозиториев сотрудников.
  - Self-hosted инстансы GitLab и Gitea допускаются исключительно через явный серверный allowlist доверенных issuer/host URL с обязательным TLS.
- **Стабильная привязка `actor_git_identity`:**
  - Таблица `actor_git_identity` хранит `(id, actor_id REFERENCES actor(id), provider, host, external_subject_id, login, email, email_verified)` с ограничением уникальности **`UNIQUE(provider, host, external_subject_id)`**.
  - Ключом идентичности служит исключительно **неизменяемый субъектный ID** аккаунта у провайдера — никогда не изменяемый `login` и не `email`.
  - Автоматическая склейка разных провайдеров или аккаунтов по `email` запрещена без `email_verified = true` и явного подтверждения владельца аккаунта.
- **Контур 2 — Доступ к репозиторию, проверка прав и `prpublish`:**
  - **Рекомендуемый режим (по умолчанию):** repo-scoped учётная запись на один конкретный репозиторий — **GitHub App** (короткоживущие installation tokens ~1 ч), **GitLab Project Access Token** или **Gitea App / repo-scoped token**.
  - Права пользователя в `project_member` синхронизируются по матрице прав репозитория у провайдера (кэш 1–5 минут + принудительная серверная перепроверка прав непосредственно перед `merge` и `prpublish`).
  - **Опциональный режим (PR от личного аккаунта автора):** допускается только как отдельный явный **incremental consent (step-up OAuth)** с узким скоупом, раздельным хранением и возможностью отзыва в один клик без разрыва основной сессии входа.
  - В `internal/gitcheck/prpublish/` добавляется полноценный адаптер **Gitea REST API** (включая поддержку `gitea` в `internal/runtimeconfig/config.go`), а молчаливый фоллбек неизвестных хостов на GitLab API (`internal/gitcheck/prpublish/provider_api.go`) заменяется явной ошибкой конфигурации.

### 3. AEAD-шифрование секретов и эфемерный `GIT_ASKPASS`

- Любые хранимые токены установки/доступа шифруются алгоритмом **AEAD** (`AES-256-GCM` или `ChaCha20-Poly1305`) с мастер-ключом из KMS или `VRN_MASTER_KEY`, идентификатором версии ключа `key_id` (для ротации без простоя) и связанными аутентифицированными данными `AAD = (actor_id, provider, host)`.
- При выполнении `git fetch` и `git push` секреты **никогда** не подставляются в URL, аргументы командной строки, `.git/config` или постоянные файлы на диске: передача идёт исключительно через эфемерный скрипт/сокет `GIT_ASKPASS` (или одноразовый `http.extraHeader`) с немедленной очисткой после завершения процесса и без проброса хостового `SSH_AUTH_SOCK`.

### 4. Per-user авторство коммитов (`user.name` / `user.email`)

- При выполнении бесконтактного 3-way слияния (`internal/gitcheck/merge/threeway.go`) и A4 Undo/revert переменные окружения `GIT_AUTHOR_NAME` и `GIT_AUTHOR_EMAIL` заполняются из проверенного профиля `actor` (`git_name`, `git_email`), подтверждённого у Git-провайдера.
- Поля `GIT_COMMITTER_NAME` / `GIT_COMMITTER_EMAIL` остаются за `Vernier Desk`, явно отделяя ответственного за инженерное решение человека от механического исполнителя слияния.

### 5. Жёсткое сохранение принципа *No Human Surveillance* ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md))

- Идентичность Git-аккаунта (`actor_id`, `actor_git_identity`) используется строго для:
  1. аутентификации и авторизации (RBAC);
  2. проверки прав на репозиторий и публикации коммитов/PR;
  3. инженерной атрибуции решений (`decision`, `critical_decision`, `autonomy_audit_log`, `desk_commands`, `work_run.taint_endorsed_by`) и append-only аудита безопасности (`security_audit_log`).
- Категорически запрещено использовать `actor_id` и привязанные Git-аккаунты для расчёта скорости ревью, рейтингов, квот, серий одобрений, «усталости» или любых других метрик оценки продуктивности людей ([ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md)).

## Рассмотренные альтернативы

| Вариант | Причина отклонения | Выбранный подход |
| :--- | :--- | :--- |
| Запрашивать широкий `repo` / `write_repository` OAuth-скоуп сразу при входе | Нарушает принцип минимальных привилегий: компрометация БД Vernier открывает атакующему доступ ко всем личным и корпоративным репозиториям сотрудников. | Разделение на два контура: минимальные identity-скоупы при входе + repo-scoped GitHub App / Project Token / Gitea App (и opt-in step-up OAuth при необходимости). |
| Связывать пользователей по `email` или `login` без `external_subject_id` | Смена логина или переиспользование email приводит к потере прав или захвату чужого аккаунта (account takeover). | Уникальный ключ `(provider, host, external_subject_id)` + запрет авто-склейки без `email_verified = true` и явного подтверждения. |
| Использовать общий серверный `SSH_AUTH_SOCK` и `~/.vernier/pr-tokens.json` | Единый несменяемый секрет без скоупинга по репозиториям и с риском утечки дочерним процессам. | AEAD-хранение с KMS/`VRN_MASTER_KEY`, ротацией `key_id` и эфемерный `GIT_ASKPASS` без `SSH_AUTH_SOCK`. |

## Последствия и проверка

- **Положительные:**
  - Чётко очерчена граница [ADR-0047](ADR-0047-product-boundaries-and-non-goals.md): Vernier поддерживает единый вход через GitHub, GitLab и Gitea и безопасную repo-scoped публикацию без превращения в клон Git-хостинга.
  - Минимизирован радиус поражения при утечке токенов входа и полностью закрыт канал утечки через `SSH_AUTH_SOCK`/URL-токены.
  - История Git сохраняет честное авторство людей (`Author`) и инструмента (`Committer`), а команда защищена гарантией *No Human Surveillance*.
- **Компромиссы:**
  - Администратору удалённого инстанса требуется первичная настройка OAuth-приложения (для входа) и GitHub App / Project Token (для `prpublish`), а также управление мастер-ключом `VRN_MASTER_KEY`/KMS.
- **Способ проверки:**
  - Тесты OAuth2/OIDC (PKCE `S256`, `state`/`nonce`, проверка минимальных скоупов, allowlist self-hosted issuer'ов, запрет авто-склейки по неподтверждённому email и устойчивость к смене `login` при том же `external_subject_id`).
  - Тесты AEAD-шифрования (проверка `AAD`, отказ при подмене `actor_id`/`host`, ротация `key_id`) и эфемерного `GIT_ASKPASS` (отсутствие токенов в `argv`/URL/логах и очистка `SSH_AUTH_SOCK`).
  - Тесты адаптеров GitHub, GitLab и Gitea в `internal/gitcheck/prpublish/` (включая явный отказ на неизвестном хосте вместо фоллбека на GitLab) и per-user `GIT_AUTHOR_*` в `internal/gitcheck/merge/threeway.go`.
  - Проверка отсутствия human-метрик в API и UI согласно [ADR-0048](ADR-0048-agent-first-observability-and-no-human-surveillance.md), `vrn agent spec validate` и `vrn agent arch check -reflexion -strict`.
