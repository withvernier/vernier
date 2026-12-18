# Проектирование: модульные навыки, 3-way manifest и vrn close

1. **Progressive Disclosure (`skills/embed.go`, `skills/vernier/`)**:
   - `//go:embed all:vernier` + helper `skills.ListSkillFiles()` возвращающий отсортированный список относительных путей внутри `ctx-next/`.
   - Компактное ядро `SKILL.md` (~1.5K токенов) с главными инвариантами (границы `vrn` vs `vrn agent`, trailing `/` на директориях в `-path`, запрет `VRN-N` в новом `proposal`, `schedule.compatible`, `evaluate`, `remediation`) и таблицей ссылок на `references/*.md`.
2. **3-way manifest в `vrn setup` (`internal/agentcli/setup.go`)**:
   - Хранение `last_installed_sha256` и списка управляемых путей в `~/.vernier/setup-state.json` (атомарная запись).
   - Если `actual == expected` → `up_to_date`.
   - Если файл не существует → `installed`.
   - Если `actual == last_installed` → `upgraded` (без `--force`!).
   - Если `actual != last_installed` и `!force` → `local_conflict` (при `--diff` включает компактный unified/line diff в JSON).
   - Устаревшие ранее установленные подфайлы в `skills/vernier/references/` аккуратно удаляются при синхронизации, если они не менялись пользователем.
3. **`SessionStart` drift-сигнал и `TestSkillCommandParity`**:
   - В `internal/agentcli/hook.go` на событии `session_start` выполнять быструю проверку sha256 установленного `SKILL.md` (без сети, <2ms) и при рассинхроне добавлять короткое предупреждение в контекст `SessionStart`.
   - В `internal/agentcli/skill_parity_test.go` проверять, что все публичные подкоманды `vrn agent` и ключевые операторские команды упомянуты в `skills.FS`, а все ссылки `references/*.md` из `SKILL.md` существуют.
4. **Проброс `vrn close` в `cmd/vrn/`**:
   - Зарегистрировать `Close` в корневом Kong CLI `cmd/vrn/main.go`, делегируя в `agentcli.RunOperatorClose`.
