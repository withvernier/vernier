## ADDED Requirements

### Requirement: Защита от prompt injection через IFC Taint Tracking на активном запуске

Модуль `internal/hook/` и проверки запуска `work_run` в `desk` SHALL помечать сессию как tainted при чтении источника уровня `untrusted_external` и применять fail-closed блокировку всех side-effect операций (включая `check-write` и запись) до явного подтверждения человека `Endorsed`, сохраняя доступ к read-only операциям.

#### Scenario: Taint-сессия блокирует запись и пропускает read-only до явного Endorsed

- **WHEN** активный запуск `work_run` помечен после чтения `untrusted_external` и агент пытается выполнить read-only запрос и проверку записи `check-write` без подтверждения человека
- **THEN** read-only операция разрешается, а `check-write` и side-effect операции отклоняются в режиме fail-closed с указанием необходимости явного `Endorsed`

#### Scenario: Явное подтверждение Endorsed снимает блокировку, а повторный taint вновь её включает

- **WHEN** человек явно подтверждает `Endorsed` для tainted-запуска, а затем в этом же запуске снова фиксируется чтение нового `untrusted_external` источника
- **THEN** после `Endorsed` запись временно разрешается, а повторная пометка taint сбрасывает прежнее подтверждение и вновь блокирует side-effect операции
