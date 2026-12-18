## ADDED Requirements

### Requirement: Сверка реальных межкомпонентных импортов с architecture.yaml (Reflexion Check)

Система SHALL статически извлекать межкомпонентные импорты Go и TypeScript/TSX из путей `components[].code`, сопоставлять их со связями `relations` в `openspec/architecture.yaml` и классифицировать результат на `convergences`, `divergences` и `absences` в `ctx-agent arch check -reflexion` и на карте C4 в Почте.

#### Scenario: Обнаружение необъявленного импорта как divergence

- **WHEN** исходный файл компонента `A` импортирует пакет компонента `B`, а в `openspec/architecture.yaml` отсутствует связь `from: A, to: B`
- **THEN** `arch check -reflexion` включает `(A -> B)` с примером файла в список `divergences`, а при флаге `-strict` завершается с ошибкой

#### Scenario: Совпадающая связь попадает в convergences

- **WHEN** компонент `A` импортирует компонент `B` и в `openspec/architecture.yaml` объявлена связь `from: A, to: B`
- **THEN** `arch check -reflexion` относит `(A -> B)` к `convergences`, а карта C4 в Почте показывает сводку совпадений и расхождений
