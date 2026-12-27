# Локальный аудит кода

Для проверки гипотез используй `vrn agent discovery` (вызывай `vrn agent` или абсолютный путь). `vrn agent audit` ищет скрытый Unicode, инъекции и секреты. `vrn agent discover` сразу шлёт предложение из активного запуска.

## 1. Доказательства

1. Проверь ветку и статус: `git status -sb`. Черновик привязан к `HEAD`; незакоммиченные правки отмечай отдельно.
2. Навигация: `vrn agent code map`, `code outline`, `code refs`, `code http`, `code impact`, `vrn agent arch check -reflexion -full`, `vrn agent rag search`/`read`.
3. Опровергни гипотезу контрпримером: запиши путь и строку, команду, ожидаемый и фактический результат, пробелы охвата (`unknown` не доказывает отсутствие).

## 2. Черновик и правила `PreToolUse`

`PreToolUse` в read-only фазе (`spec`/`review`/unbound `main`) запрещает bare `VAR=$(...)`, создание временных файлов вне worktree и перенаправление `>`.

- Шаблон смотри в stdout: `vrn agent discovery draft` (поля `version` и `head` не меняй).
- Объект в `findings`:

```json
{"id":"F1","title":"Пустой список вызывает ошибку","status":"confirmed","evidence":"src/list.ts:17. Тест emptyList ожидал [], получен TypeError."}
```

- Статусы: `confirmed`, `refuted`, `inconclusive`. Без секретов и ПДн.
- Без временных файлов: используй `vrn agent discover` (в активном запуске) или `vrn agent proposal -rev N -title "..." -body "..."` (в read-only фазе).
- Если оператор поручил локальный черновик, храни его только по разрешённому пути worktree, проверь `vrn agent discovery check <file>` и не коммить. При смене `HEAD` перепроверь.

## 3. Публикация

Возьми ревизию из `vrn agent brief -compact` и выполни `vrn agent discovery promote <file> --id F1 --rev N`. Жди ответа через `vrn agent wait -letter ID`.
