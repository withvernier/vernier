# Инструкции для агентов репозитория Vernier

Протокол работы с задачами и хуками задан в `skills/vernier/SKILL.md` и `.vernier/policy.yaml` (`document: ru`, `communication: ru`, `enforce: block`). Ниже — проектные команды и архитектурные инварианты именно этого репозитория.

## Команды сборки, генерации и проверок

- **Go-ядро:** `make build-core`, `go vet ./...`, `go test -race ./...`, `make lint-critical`, `make lint-diff`.
- **Плагины (`pkg/pluginapi` и `plugins/*`):** `make build-plugins`, `make test-plugins` (отдельные Go-модули; `go.work` не коммитить).
- **Web UI (`web/`):** `cd web && ./node_modules/.bin/tsc --noEmit && bun test && bun run build` (не использовать `bunx tsc`; `internal/desk/ui/dist/` не коммитить).
- **Кодогенерация:** `make sqlc` (`internal/desk/sql/{migrations,queries}/*.sql` -> `internal/desk/dbgen/`), `make generate-api` (`web/openapi.json`, `web/src/api/generated/`), `make test-pages` (`scripts/gen_pages_test.go`).
- **Стражи перед `submit`:** `vrn agent test-guard -worktree && vrn agent arch check -reflexion -strict && vrn agent arch check -erosion -base <base>` (при правках `openspec/` или `docs/adr/` также `vrn agent spec validate`).

## Архитектурные стражи репозитория

1. **Гигиена окружения (`ADR-0065`, `arch.env-hygiene`):** в prod Go-файлах `internal/**` запрещены новые `os.Getenv`/`os.LookupEnv`/`os.Setenv` (allowlist: `cmd/**`, `internal/runtimeconfig/`, `internal/processenv/`, `internal/agentcli/`, `internal/hook/`). Конфигурация передаётся через DI (`internal/runtimeconfig` или листовые опции для `internal/eval` и `internal/coordinator`), межпроцессное окружение — через `internal/processenv`.
2. **SQL-гигиена (`TestNoInlineSQLInDeskGoFiles`):** в `internal/desk/**/*.go` запрещён inline SQL/DDL. Все миграции и запросы — в `internal/desk/sql/{migrations,queries}/*.sql` -> `sqlc.yaml` -> `make sqlc` -> `internal/desk/dbgen/` с последовательным владением через `-depends`.
3. **Границы Desk (`internal/desk/archtest/`, `ADR-0031`):**
   - В корне `internal/desk/`: `<= 15` prod-файлов, `<= 30` методов `*App`, запрещены глобальные `map[*App]` и `sync.Map`.
   - Leaf-пакеты `deskkit`, `dbgen`, `pgops`, `riskpath` не импортируют домены и друг друга; `orchestration/*` и `transaction` не импортируют корневой `desk`.
   - `github.com/danielgtaylor/huma/v2` разрешён только в HTTP-файлах (`api.go`, `routes.go`, `api_*.go`, `*_api.go`, `routes/`, `deskkit/huma.go`).
4. **Маршруты и ACL (`internal/desk/routes/acl_rules.go`, `acl_plugins.go`):** deny-by-default для всех ролей. `/api/plugins*`, `/api/coordinator*`, `/api/runners*`, `/api/pair*`, `/api/git/merge*`, `/api/decisions/batch`, `/api/sync/snapshot`, `/api/config/effective` — строго operator-only (`403` для агентов). Все агентские ручки регистрируются под `/api/agent/*`.
5. **Плагины (`ADR-0064`, `pkg/pluginapi`):** `Manifest v1` (`manifest.json` + `--manifest`), `permissions.network` только точные `host[:port]` без `*` и схем, секреты строго через `fd:3` (`VRN_SECRETS_FD=3`, AEAD), `stderr` очищается `NewSecretScrubber`; упаковка macOS строго в `Contents/Helpers/plugins/<id>/`.
6. **Эрозия (`.vernier/policy.yaml`):** `<= 600` строк/файл, `<= 120` строк/функция, `max_nesting <= 7`, `max_cognitive_complexity <= 60`, `clone_ratio <= 15%`. Если изменяемый файл `>= 520` строк, сразу закладывай новый sibling-файл в `-path` плана.
7. **Хуки и CLI в worktree:** вызывай `vrn agent` (не `../../bin/vrn`), на `main` запускай `git worktree add` отдельной командой без `&&`/`$()`, не пиши в `/tmp/` в `implement`-фазе, используй `check-write -all`, multi-scenario `.evidence` и `printf '%s\n'` (не `echo` в `zsh`).
