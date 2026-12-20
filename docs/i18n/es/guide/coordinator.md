# Chat con el Coordinador y gestión de agentes

El **Chat con el Coordinador (`M` / `S`)** es el plano de orquestación de Vernier para dirigir agentes de programación IA en paralelo ([ADR-0025](/adr/ADR-0025)). En lugar de alternar entre pestañas de terminal o vigilar colisiones entre `git worktree`, conversas directamente con el Chief Coordinator, supervisas cada ejecución en el **dock inferior de agentes activos** sobre el campo de entrada y ajustas las políticas en la ventana global de **Ajustes**, manteniendo intactos todos los portones **A0–A4**, hooks `PreToolUse` y `test-guard`.

Consulta la especificación completa en [ADR-0021](/adr/ADR-0021), [ADR-0029](/adr/ADR-0029) y [Resumen de conceptos (EN)](/concepts/overview).

## Cómo funciona el Chat con el Coordinador (`M` / `S`)

Pulsa `M` o `S` en cualquier lugar de Sliding Desk para abrir el **Chat con el Coordinador**:

- **Respuesta en streaming en vivo con botón Stop:** Las respuestas se transmiten en tiempo real y sobreviven a recargas o reconexiones breves. El botón **Stop** detiene de inmediato el proceso activo y conserva en el historial la parte ya generada.
- **Dock inferior plegable de agentes activos:** Justo encima del campo de mensaje muestra tanto los workers lanzados por el Coordinador como las ejecuciones manuales desde terminal (`vrn agent start`), con registros en vivo integrados, detención individual y lanzamiento de oleada en 1 clic. Cuando no hay actividad ni oleadas pendientes, permanece oculto.
- **Riel de sesiones con agrupación por días y búsqueda:** En el lateral izquierdo agrupa todas las conversaciones por fecha y ofrece búsqueda rápida para retomar cualquier sesión anterior.
- **Ventana global de Ajustes (botón en la barra superior):** Centraliza la configuración en tres pestañas: **Control** (nivel de control `A0..A4`, modo de despacho, límite de paralelismo, presupuesto de oleada, ventana de veto y parada de emergencia **Stop All**), **Runners** (detección automática de `codex`, `claude`, `agy`, prueba **Dry-Run** y estado de hooks) y **Diario** (cronología de turnos, decisiones delegadas y pausas de seguridad).

## Planificador determinista MWIS

El núcleo del Coordinador utiliza un planificador determinista **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) que recalcula el trabajo elegible tras cada cambio relevante de revisión:

1. **Partes compatibles (`schedule.compatible`):** Partes con plan **A2** aprobado cuyas `allowed_paths` son disjuntas entre sí y respecto a cualquier ejecución activa.
2. **Partes en espera (`schedule.waiting`):** Partes bloqueadas junto con el motivo exacto (solapamiento de rutas, dependencia `R1 -> R2` pendiente, escalado **A3** abierto o plan sin aprobar).
3. **Unicidad garantizada en base de datos:** Un índice único parcial (`coordinator_dispatch_active_uniq`) en PostgreSQL 17 impide dos despachos activos simultáneos para el mismo `(task_key, part_key)`.

## Modos de despacho y nivel de control acumulativo (`Control Level A0..A4`)

El **modo de despacho** decide quién inicia los workers, mientras que el **nivel de control (`A0..A4`)** ([ADR-0029](/adr/ADR-0029)) define de forma acumulativa qué decisiones de aprobación puede ejecutar el Coordinador bajo verificación de servidor:

| Modo | Comportamiento | Cuándo usarlo |
| :--- | :--- | :--- |
| **`suggest`** *(por defecto)* | Calcula la oleada MWIS óptima y ofrece un botón de lanzamiento en 1 clic en el dock de agentes activos. Ningún worker arranca sin tu confirmación. | Flujo diario con control manual total sobre cada oleada. |
| **`armed`** | Lanza automáticamente partes compatibles preparadas dentro de `max_parallel` y `wave_budget`. Se pausa con explicación clara al agotar el presupuesto o activarse `FailFastBreaker`. La delegación de portones sigue estrictamente el **nivel de control (`A0..A4`)** elegido por el operador. | Ejecución por lotes de tareas independientes ya preparadas. |
| **`paused`** | Detiene todos los nuevos despachos. Si lo activó el circuit breaker, los ajustes globales muestran el motivo exacto y el botón de reinicio. | Pausa manual, parada de emergencia **Stop All** o diagnóstico de incidentes. |

Reglas de la escala acumulativa **`Control Level A0..A4`**:

- **`A0` (por defecto):** Solo se ejecutan automáticamente las comprobaciones deterministas de máquina; el operador decide todos los portones **A1–A4**.
- **`A1..A4` (acumulativo por elección explícita del operador):** Cada nivel amplía la delegación verificada en servidor al siguiente escalón (`A1` aclaraciones y propuestas locales de bajo riesgo, `A2` planes y entregas verdes, `A3` decisiones críticas/alto riesgo/perímetro/taint/cuarentena solo al elegir `A3`/`A4`, `A4` fusión local en Git con ventana de veto).
- **Garantías permanentes:** Las verificaciones deterministas **A0** (`Evaluator`, `test-guard`, `reflexion`, `erosion`) y los controles de **Override / Veto / Undo** en 1 clic permanecen siempre activos en cualquier nivel.

## Coordinador Chief de tres bucles y cuarentena de entrada

Según [ADR-0021](/adr/ADR-0021), Vernier separa los datos externos no confiables de la orquestación privilegiada mediante tres bucles estrictos:

1. **Bucle 1 — Quarantined Intake Spoke (0 herramientas):** Procesa correos `.eml`, Jira, MCP y notas externas sin acceso a ninguna herramienta, produciendo resúmenes estructurados `IntakeBrief` para bloquear inyecciones indirectas de prompts.
2. **Bucle 2 — Event Coalescer y Chief Coordinator:** Agrupa ráfagas de eventos SSE por niveles `P0..P3` dentro de un presupuesto de intervención humana del `10–18%` y redacta **Action Cards** editables (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_a3`, `gate_decision`) con fundamento verificable y alternativa contrastiva.
3. **Bucle 3 — Plano de ejecución determinista:** Al aprobar una Action Card verifica `expected_state_digest` (`409 Conflict` si el estado quedó obsoleto), valida las reglas en servidor mediante `EvaluateControlGate` y lanza cada worker en su propio `.worktrees/` y grupo de procesos `-pgid`.

## Runners CLI y fronteras de seguridad

- **Perfiles incluidos:** Soporte nativo para `codex`, `claude` y `agy`, con detección automática de binarios, prueba **Dry-Run** en la pestaña **Runners** de los ajustes globales y visor de registros en vivo dentro del dock de agentes del Chat con el Coordinador.
- **Exclusivo del operador:** Todos los endpoints `/api/coordinator/*` y `/api/runners/*` responden `403 Forbidden` ante credenciales de `agent` o `connector`. Ningún agente puede elevar el nivel de control ni activar `armed`.
- **Entorno saneado y protección ante fallos:** Los procesos hijos reciben solo una lista blanca de variables de entorno, eliminando `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` y variables de omisión de hooks; el watchdog y `FailFastBreaker` frenan fallos en cascada.

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Sliding Desk y los cuatro espacios](/es/guide/sliding-desk)
- [Señales externas y cuarentena (EN)](/guide/external-signals) · [Descargas (EN)](/guide/downloads)
- [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [ADR-0029](/adr/ADR-0029) · [GitHub](https://github.com/withvernier/vernier)
