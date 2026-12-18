# Проектирование: Автономный локальный поиск и сканер безопасности audit

## Контекст

Локальный поиск по репозиторию должен работать автономно из коробки без внешнего индекса, явно сообщая о неполноте (`truncated`, `issues`), а входящие материалы (`.SKILL.md`, `.eml`, `docs/`, `openspec/`) должны проверяться на скрытые Unicode-атаки и prompt-injection до попадания в контекст агента.

## Решения

1. **Сканер безопасности (`internal/security/audit.go`):**
   - Классы правил:
     - `unicode-bidi`: символы BiDi override/isolate (`U+202A..U+202E`, `U+2066..U+2069`, `U+200E`, `U+200F`, `U+061C`) — severity `high`.
     - `unicode-tag`: невидимый блок Unicode Tags (`U+E0000..U+E007F`) — severity `high`.
     - `unicode-zero-width`: скрытые символы нулевой ширины (`U+200B..U+200D`, `U+2060`, `U+FEFF` не в начале файла) — severity `medium`.
     - `prompt-injection`: шаблоны переопределения системных инструкций (например, `ignore previous instructions`, `disregard system prompt`, скрытые HTML-комментарии с инструкциями агенту, инъекции `curl ... | sh`) — severity `high`.
     - `secret-*`: делегируется существующему `ScanString` (`gitleaks/v8`) — severity `high`, без утечки исходного значения секрета.
   - `AuditPath(ctx, rootDir, targets...)` обходит указанные файлы/каталоги (по умолчанию: `openspec`, `docs`, `README.md`, `*.SKILL.md`, `SKILL.md`, `*.eml`), игнорируя `.git`, `node_modules`, `.worktrees` и бинарные файлы (с записью пропусков в `issues`).
2. **CLI `ctx-agent audit` (`internal/agentcli/audit.go`):**
   - Поддерживает `ctx-agent audit [-dir DIR] [-warn-only] [path...]`.
   - Возвращает JSON `{ok, scanned_files, findings, issues, high_count, medium_count}` и ненулевой код выхода при `high_count > 0` (если не задан `-warn-only`).
3. **Автономный локальный поиск и аудит `.eml` (`internal/desk/search.go`, `internal/desk/import.go`):**
   - `localBM25Index` индексирует `openspec/architecture.yaml`, `openspec/specs`, `openspec/changes`, `docs/adr`, `docs`, `README.md` (только текстовые `.md`/`.yaml` в пределах лимита размера).
   - `SearchResponse` дополняется полем `issues []SearchIssue` (`code`, `message`), явно фиксирующим деградацию/неполноту индекса или срабатывания аудита.
   - При импорте `.eml` (`internal/desk/import.go`) текст письма проходит `security.AuditText`; при обнаружении high-severity находок письмо помечается безопасным предупреждением о карантине (без раскрытия скрытых управляющих символов и без падения импорта).

## Риски и компромиссы

- Чтобы избежать ложных срабатываний на документацию самого сканера, правила prompt-injection требуют достаточно специфичных фраз переопределения инструкций, а невидимые Unicode-символы (`BiDi`, `Tag`) проверяются точно по кодовым точкам.
