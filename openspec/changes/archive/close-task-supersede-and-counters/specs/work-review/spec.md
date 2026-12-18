## ADDED Requirements

### Requirement: Операторское закрытие и дедупликация задач (cancel/supersede)
Сервер `vrn-desk` SHALL поддерживать operator-only действие `close_task` со статусами `cancelled` и `superseded` (с опциональными `superseded_by` и `reason`), отклонять вызов от `X-VRN-Actor: agent` со статусом `403 Forbidden` и исключать закрытые задачи из открытой очереди `brief`.

#### Scenario: Разработчик закрывает дубликат задачи, а агент получает отказ
- **WHEN** оператор вызывает `close_task` (`superseded` со ссылкой на основную задачу), а агент с `X-VRN-Actor: agent` пытается вызвать `close_task`
- **THEN** задача переходит в статус `superseded` и исчезает из открытых задач `brief`, а запрос агента отклоняется с `403 Forbidden`
