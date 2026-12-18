# Проектирование

1. **Часть R1 (базовые спецификации, C4, ADR, `doctor -garden`)**:
   - Обновить базовые `openspec/specs/*/spec.md` (в т.ч. привести `worktree-git/spec.md` в соответствие с ADR-0007 о слиянии в открытую ветку и отразить ключевые принятые возможности: CLI split `vrn`/`vrn agent`, lifecycle hooks, контекстные зоны, Day Mode, Huma/SSE).
   - Добавить пакет `internal/security` в `openspec/architecture.yaml` и перевести `ADR-0006`, `ADR-0007` в статус `accepted` в самих ADR и `docs/adr/README.md`.
   - Добавить флаг `-garden` в `internal/agentcli/doctor.go`: read-only отчёт по незаархивированным изменениям в `openspec/changes/`, `proposed` ADR и пакетам `internal/*`, не привязанным к `openspec/architecture.yaml`.
2. **Часть R2 (архивация завершённых изменений)**:
   - Перенести завершённые исторические директории из `openspec/changes/` в `openspec/changes/archive/` после завершения R1, сохранив валидность `vrn agent spec validate`.
