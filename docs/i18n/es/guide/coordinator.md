# Coordinador integrado y HQ

**HQ** (el Coordinador integrado dentro de `vrn-desk`) es el plano de orquestación de Vernier para agentes de programación IA en paralelo. En lugar de coordinar pestañas de terminal a mano o vigilar colisiones entre `git worktree`, gestionas oleadas sin conflictos, perfiles de runners CLI y presupuestos de oleada desde una sola cabina, manteniendo intactos todos los controles **L0–L4**, hooks `PreToolUse` y `test-guard`.

Consulta la especificación completa en [ADR-0021](/adr/ADR-0021) y [Resumen de conceptos (EN)](/concepts/overview).

## Planificador determinista MWIS

El núcleo del Coordinador utiliza un planificador determinista **MWIS** (*Maximum Weight Independent Set*, `internal/schedule`) que recalcula el trabajo elegible tras cada cambio relevante de revisión:

1. **Partes compatibles (`schedule.compatible`):** Partes con plan **L2** aprobado cuyas `allowed_paths` son disjuntas entre sí y respecto a cualquier ejecución activa.
2. **Partes en espera (`schedule.waiting`):** Partes bloqueadas junto con el motivo exacto (solapamiento de rutas, dependencia `R1 -> R2` pendiente, escalado **L3** abierto o plan sin aprobar).
3. **Unicidad garantizada en base de datos:** Un índice único parcial (`coordinator_dispatch_active_uniq`) en PostgreSQL 17 impide dos despachos activos simultáneos para el mismo `(task_key, part_key)`.

## Tres modos del Coordinador

Cambia de modo desde la barra superior o dentro de **HQ**:

| Modo | Comportamiento | Cuándo usarlo |
| :--- | :--- | :--- |
| **`suggest`** (por defecto) | Calcula la oleada MWIS óptima y muestra sugerencias. Ningún worker arranca hasta que pulsas **Launch**. | Flujo diario con control manual total sobre cada oleada. |
| **`armed`** | Lanza automáticamente partes compatibles de bajo riesgo dentro de `max_parallel` y `wave_budget`. Se pausa al agotar el presupuesto o activarse `FailFastBreaker`. Nunca ejecuta decisiones **L1–L4** ni Action Cards de alto riesgo. | Ejecución por lotes de tareas independientes ya aprobadas. |
| **`paused`** | Detiene todos los nuevos despachos. Si lo activó el breaker, HQ muestra el motivo exacto y el botón de reinicio. | Pausa manual, parada de emergencia **Stop All** o diagnóstico de incidentes. |

## Coordinador Chief de tres bucles y cuarentena de entrada

Según [ADR-0021](/adr/ADR-0021), Vernier separa los datos externos no confiables de la orquestación privilegiada mediante tres bucles estrictos:

1. **Bucle 1 — Quarantined Intake Spoke (0 herramientas):** Procesa correos `.eml`, Jira, MCP y notas externas sin acceso a ninguna herramienta, produciendo resúmenes estructurados `IntakeBrief` para bloquear inyecciones indirectas de prompts.
2. **Bucle 2 — Event Coalescer y Chief Coordinator:** Agrupa ráfagas de eventos SSE por niveles `P0..P3` dentro de un presupuesto de intervención humana del `10–18%` y redacta **Action Cards** editables (`dispatch_batch`, `plan_proposal`, `triage_intake`, `unblock_conflict`, `recovery_action`, `escalation_l3`) con alternativa contrastiva para acciones sensibles.
3. **Bucle 3 — Plano de ejecución determinista:** Al aprobar una Action Card verifica `expected_state_digest` (`409 Conflict` si el estado quedó obsoleto) y lanza cada worker en su propio `.worktrees/` y grupo de procesos `-pgid`.

## Runners CLI y fronteras de seguridad

- **Perfiles incluidos:** Soporte nativo para `codex`, `claude` y `agy`, con detección automática de binarios, prueba **Dry-Run** y visor de registros en tiempo real.
- **Exclusivo del operador:** Todos los endpoints `/api/coordinator/*` y `/api/runners/*` responden `403 Forbidden` ante credenciales de `agent` o `connector`.
- **Entorno saneado y protección ante fallos:** Los procesos hijos reciben solo una lista blanca de variables de entorno, eliminando `VRN_OPERATOR_TOKEN`, `VRN_CONNECTOR_TOKEN` y variables de omisión de hooks; el watchdog y `FailFastBreaker` frenan fallos en cascada.

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Sliding Desk y los cuatro espacios](/es/guide/sliding-desk)
- [Señales externas y cuarentena (EN)](/guide/external-signals) · [Descargas (EN)](/guide/downloads)
- [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR-0021](/adr/ADR-0021) · [GitHub](https://github.com/withvernier/vernier)
