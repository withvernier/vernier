# Задачи

## Реализация

### R1 — Shell-токенизатор, unwrapper обёрток и детектор секретов/защищённых путей
Утверждённые пути записи:
- `openspec/changes/shell-pretool-guard/`
- `internal/hook/shell_tokenize.go`
- `internal/hook/shell_tokenize_test.go`
- `internal/hook/secrets.go`
- `internal/hook/secrets_test.go`

- [ ] Реализовать в `internal/hook/shell_tokenize.go` POSIX-совместимый токенизатор (кавычки `'...'`, `"..."`, `$'...'`, экранирование, редиректы, конвейеры, списки, `$(...)`/`` `...` ``) и unwrapper обёрток (`env` с `-S`, `sudo`, `command`, `nohup`, `nice`, `time`, `timeout`, `stdbuf`, `sh -c`/`bash -c`/`zsh -c`) с fail-closed обработкой ошибок разбора.
- [ ] Реализовать в `internal/hook/secrets.go` деобфускацию путей, детектор чувствительных файлов (`.env`, `.env.*`, `*.key`, `*.pem`, ключи и файлы учётных данных, включая glob-обходы) и детектор защищённых контрактных путей (`openspec/`, `docs/adr/`, `openspec/architecture.yaml`).
- [ ] Покрыть токенизатор, unwrapper и детектор юнит-тестами в `internal/hook/shell_tokenize_test.go` и `internal/hook/secrets_test.go`.

### R2 — Фазовая политика PreToolUse и табличные сценарии проверки
Утверждённые пути записи:
- `internal/hook/policy.go`
- `internal/hook/policy_test.go`

- [ ] Реализовать в `internal/hook/policy.go` классификацию read-only команд (строгий allowlist + `ctx-agent`) и фазовую политику `EvaluatePreToolPolicy` для `spec`, `review` и `implement` с fail-closed отказом на мутацию в `spec`/`review`, чтение секретов во всех фазах и несанкционированную мутацию защищённых путей в `implement`.
- [ ] Добавить табличные тесты в `internal/hook/policy_test.go`, проверяющие `sed -i`, `echo > file`, `python3 -c`, `env -S cat .env`, обфускацию/кавычки `.env` и `*.key`, пропуск `git status`, `go test`, `ctx-agent` и защиту `openspec/`/`docs/adr/`/`openspec/architecture.yaml`.

## Проверка

- [ ] Прогнать `go test -race -v ./internal/hook/...` — все табличные и краевые сценарии проходят без гонок.
- [ ] Проверить `ctx-agent spec validate shell-pretool-guard`.
