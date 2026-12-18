# Задачи реализации

## R1: Команды `ctx-agent init`, `ctx-agent setup` и встроенный навык

- [ ] Создать `skills/embed.go` с `//go:embed` для `ctx-next/SKILL.md` и `ctx-next/agents/openai.yaml`.
- [ ] Реализовать `cmd/ctx-agent/init.go` (`ctx-agent init [--dry-run] [--local-only]`): каркас `openspec/`, идемпотентное слияние `.agents/hooks.json` и `.codex/hooks.json`, обновление `.gitignore` или `.git/info/exclude`.
- [ ] Реализовать `cmd/ctx-agent/setup.go` (`ctx-agent setup [--dry-run] [--force]`): распаковка встроенного навыка строго для `agy` и `codex`, контроль дрейфа по SHA-256 и идемпотентная установка `~/.codex/rules/ctx.rules`.
- [ ] Подключить подкоманды `init` и `setup` в `cmd/ctx-agent/main.go` и обновить `usage`.
- [ ] Покрыть `init` и `setup` тестами в `cmd/ctx-agent/init_test.go` и `cmd/ctx-agent/setup_test.go` (чистый и brownfield-репозиторий, `--dry-run`, `--local-only`, идемпотентность, сохранение правок, дрейф SHA-256).

## R2: Расширение `ctx-agent doctor` и режим `-brownfield`

- [ ] Расширить `cmd/ctx-agent/doctor.go` read-only проверками подключения хуков, наличия `~/.codex/rules/ctx.rules` и дрейфа навыков, свежести бинарника и dry-run задержки хука.
- [ ] Реализовать флаг `-brownfield` в `cmd/ctx-agent/doctor.go` и передать аргументы `doctor` из `cmd/ctx-agent/main.go`.
- [ ] Добавить тесты в `cmd/ctx-agent/doctor_test.go` на все новые проверки и режим `-brownfield`.
- [ ] Прогнать `go test ./cmd/ctx-agent/...` и `ctx-agent spec validate one-command-onboarding-and-doctor`.

## Утверждённые пути записи

- **R1**: `openspec/changes/one-command-onboarding-and-doctor/`, `skills/embed.go`, `cmd/ctx-agent/init.go`, `cmd/ctx-agent/init_test.go`, `cmd/ctx-agent/setup.go`, `cmd/ctx-agent/setup_test.go`, `cmd/ctx-agent/main.go`
- **R2**: `cmd/ctx-agent/doctor.go`, `cmd/ctx-agent/doctor_test.go`, `cmd/ctx-agent/main.go`
