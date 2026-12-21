# Chat con el Coordinador y gestión de agentes

El **Chat con el Coordinador (`M`, `AgentChatOverlay`)** es el plano de orquestación de Vernier para dirigir agentes de programación IA en paralelo ([ADR-0025](/adr/ADR-0025)), mientras que la analítica del turno, `Review Fatigue` y la calibración `Hedwig` residen en **Hoy — turno (`S`, `TodayShiftOverlay`)**. En lugar de alternar pestañas de terminal o vigilar colisiones de `git worktree`, conversas con el Chief Coordinator, revisas las oleadas en el **dock inferior (`ChatLiveAgentsDock`)** con `Wave Plan Preview` y ajustas las políticas en **Ajustes**, manteniendo todos los portones **A0–A4**, `PreToolUse`, `test-guard` y `ACP · Gatekeeper`.

Consulta los detalles en [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029), [ADR-0035](/adr/ADR-0035), [ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0042](/adr/ADR-0042), [ADR-0043](/adr/ADR-0043) y [Resumen de conceptos (EN)](/concepts/overview).

## Interfaz del Chat con el Coordinador (`M`) y turno (`S`)

Pulsa **`M`** en cualquier punto de Sliding Desk para abrir el **Chat con el Coordinador (`AgentChatOverlay`)**; pulsa **`S`** para abrir **`TodayShiftOverlay`** ([detalles](/es/guide/sliding-desk)):

- **Respuesta en streaming con botón Stop:** Las respuestas se transmiten en tiempo real y sobreviven a recargas; **Stop** detiene el proceso al instante y conserva la parte ya generada en el historial.
- **Dock inferior (`ChatLiveAgentsDock`) y `Wave Plan Preview` ([ADR-0035](/adr/ADR-0035)):** Reúne workers del Coordinador y ejecuciones manuales (`vrn agent start`) con registros en vivo y lanzamiento en 1 clic. El panel interactivo **`Wave Plan Preview`** sobre `POST /api/waves/plan` previsualiza **capas DAG** deterministas (`Layer 1 -> Layer 2`), colisiones de rutas (`exact` / `nested` / `glob`), recomendación de ejecución secuencial cuando hay alta acoplamiento y una vista plegable del **`Shared Convention Block`**.
- **Riel de sesiones y Ajustes globales:** Agrupa conversaciones por día con búsqueda; la ventana global de **Ajustes** centraliza **Control**, **Runners** (incluido `acp` / **`ACP · Gatekeeper`**) y **Diario**.

## Planificador MWIS, `BatchMergeDialog`, `BisectBatch` y `mergiraf`

- **Planificador MWIS y capas DAG ([ADR-0035](/adr/ADR-0035)):** Calcula partes compatibles (`schedule.compatible`), motivos exactos de espera (`schedule.waiting`) y capas DAG sin conflictos; un índice único parcial (`coordinator_dispatch_active_uniq`) impide ejecuciones duplicadas del mismo `(task_key, part_key)`.
- **`BatchMergeDialog` con vista BLRD, `BisectBatch` y `mergiraf` ([ADR-0038](/adr/ADR-0038), [ADR-0041](/adr/ADR-0041), [ADR-0043](/adr/ADR-0043)):**
  - **Previsualización BLRD (`POST /api/git/merge-batch/plan`):** Evalúa el riesgo del lote y lo divide en sublotes seguros antes de fusionar (foco inicial en confirmar: `Enter` confirma, `Esc` cancela).
  - **Bisección `BisectBatch` en `O(log N)`:** Si falla la prueba conjunta del lote, `BisectBatch` aísla el culpable en `O(log N)` pasos garantizando el invariante estricto **`probe(Passed) == true`** para cada rama aceptada.
  - **Fusión estructural 3-way (`mergiraf`, opt-in):** Con `VRN_STRUCTURAL_MERGE=1`, resuelve conflictos sintácticamente independientes a nivel de AST antes de validar de nuevo los controles `A0`.

## Modos de despacho, nivel de control `A0..A4` y calibración `Hedwig`

| Modo | Comportamiento | Cuándo usarlo |
| :--- | :--- | :--- |
| **`suggest`** *(por defecto)* | Calcula la oleada óptima con `Wave Plan Preview` y espera tu clic en el dock para iniciar. | Flujo diario con control manual total sobre cada oleada. |
| **`armed`** | Lanza automáticamente partes compatibles dentro de `max_parallel` y `wave_budget`; pausa claramente al agotar presupuesto o activarse `FailFastBreaker`. | Ejecución por lotes de tareas independientes preparadas. |
| **`paused`** | Detiene nuevos despachos y muestra el motivo exacto y botón de reinicio si actuó el circuit breaker. | Pausa manual, **Stop All** o diagnóstico de incidentes. |

Reglas de **`Control Level A0..A4`** ([ADR-0029](/adr/ADR-0029)) y **`Hedwig`** ([ADR-0043](/adr/ADR-0043)):

- **`A0` a `A4`:** Las verificaciones deterministas **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) y **Override / Veto / Undo** en 1 clic son obligatorias en cualquier nivel.
- **Calibración dinámica `Hedwig` (12 h) y Anti-Rubber-Stamp Guard:** Vive en `TodayShiftOverlay` (`S`), calibra la confianza `A0–A4` en ventanas de 12 horas y **prohíbe estrictamente autodelegar `A3`, cambios de alto riesgo o decisiones bajo `Review Fatigue`**.

## Coordinador de tres bucles, runner ACP en vivo y `Gatekeeper`

- **Tres bucles ([ADR-0021](/adr/ADR-0021)):** **Bucle 1** (Quarantined Intake Spoke, 0 herramientas) aísla señales externas; **Bucle 2** (Event Coalescer y Chief Coordinator) genera **Action Cards** editables; **Bucle 3** valida `expected_state_digest` y `EvaluateControlGate` en servidor antes de lanzar workers en `.worktrees/`.
- **Runner ACP en vivo y `Gatekeeper` ([ADR-0042](/adr/ADR-0042)):** Además de `codex`, `claude` y `agy`, **Ajustes -> Runners** soporta el perfil **`acp`** (etiqueta **`ACP · Gatekeeper`**), que impone control en tiempo de escritura de **`AllowedPaths`**, **MCP de solo lectura** y **`LoopDetector`** contra ciclos bloqueados.
- **Fronteras estrictas:** `/api/coordinator/*` y `/api/runners/*` devuelven `403 Forbidden` a agentes; los workers reciben un entorno limpio sin tokens de operador ni variables de omisión de hooks.

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Sliding Desk y los espacios de trabajo](/es/guide/sliding-desk)
- [Señales externas y cuarentena (EN)](/guide/external-signals) · [Descargas (EN)](/guide/downloads)
- [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0035](/adr/ADR-0035) · [ADR-0042](/adr/ADR-0042) · [ADR-0043](/adr/ADR-0043) · [GitHub](https://github.com/withvernier/vernier)
