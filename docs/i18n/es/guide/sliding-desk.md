# Sliding Desk y los espacios de trabajo

**Sliding Desk** (`http://127.0.0.1:8791/`) es la cabina local de decisiones de Vernier, diseñada sin barras laterales permanentes ni proliferación de pestañas. Tareas, diffs, planes, ADR y componentes C4 se despliegan horizontalmente de izquierda a derecha como hojas deslizantes, preservando tu recorrido en lomos verticales numerados. Incluye **12 temas OKLCH adaptativos** (5 claros + 7 oscuros, WCAG AA+) y **9 idiomas**.

Para el trasfondo arquitectónico, consulta [Resumen de conceptos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029) y [ADR-0045](/adr/ADR-0045).

## Espacios, «Hoy — turno» y búsqueda nativa

Cambia entre los espacios de trabajo, la vista de turno **Hoy (`S`)**, macOS Spotlight nativo y el filtro del Stream sin perder la cadena de hojas abiertas:

| Espacio / capa | Función | Cómo abrirlo |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadena horizontal de hojas deslizantes (Stream, Tarea, Diff, Plan, ADR, C4) con Ancla fija y riel derecho **Links** | Lienzo por defecto (`H` enfoca Stream, `O` abre Exposé) |
| **Chat con el Coordinador** *(`AgentChatOverlay`)* | Conversación en vivo con el Chief Coordinator, dock inferior (`ChatLiveAgentsDock`) con `Wave Plan Preview`, riel de sesiones y ajustes globales ([guía](/es/guide/coordinator)) | `M` |
| **Hoy — turno** *(`TodayShiftOverlay`)* | Gráfico de paralelismo y commits, tarjeta `Review Fatigue` (`TodayShiftOversight`), calibración `Hedwig` y **Principales fuentes de fricción del turno** (`TodayShiftFriction`) con creación de tarea en 1 clic | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | Catálogo OpenSpec, tarjetas vivas de **16 invariantes del sistema `INV-001..INV-016`** ([ADR-0044](/adr/ADR-0044)), registro ADR, mapa C4 interactivo y zonas de contexto | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | Grafo en vivo con `Working-Set Dual Projection` ([ADR-0045](/adr/ADR-0045)), `Node Inspector` derecho (`340 px`) con `Code Pin`, HUD flotante y `Kind Lens` | `G` |
| **Búsqueda (Spotlight / Stream / CLI)** | Spotlight nativo de macOS sobre cualquier ventana (tareas, documentos, código, comandos), filtro del Stream `/` y `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtro Stream) |

## Spotlight nativo, temas OKLCH y ajustes globales

- **Spotlight nativo de macOS, filtro del Stream y CLI:** En macOS, `⌃⌥Space` / `⌥⌘K` abre el panel nativo Spotlight de `Vernier.app` sobre PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) con prefijos `#` (Tareas), `@` (Documentos), `/` (Código) y `>` (Comandos); en el navegador `/` filtra el Stream y `vrn agent search` consulta el mismo índice desde CLI.
- **Ajustes globales, 12 temas y foco en diálogos:** La barra superior reúne el selector de nivel de control (`A0 | A1 | A2 | A3 | A4`), **Ajustes** (**Control**, **Runners**, **Diario**) y **12 temas OKLCH adaptativos** (5 claros + 7 oscuros, WCAG AA+). En `DeskApproveDialog` y `BatchMergeDialog`, el foco inicial cae sobre el botón de confirmación (`Enter` confirma, `Esc` cancela).

## Tarjeta de tarea, `DiffSheet` y conexiones de flujo limpias

- **Tarjeta de tarea estructurada:** Debajo del planteamiento, cinco tarjetas neutras plegables organizan todo el estado: **Plan**, **Resultado**, **Verificaciones y registros**, **Archivos modificados** e **Historial**.
- **`DiffSheet` inteligente ([ADR-0034](/adr/ADR-0034), [ADR-0036](/adr/ADR-0036)):**
  - **Architectural Flow Order:** Ordena los archivos por flujo arquitectónico (`contracts -> domain -> adapters -> tests -> other`) y oculta automáticamente el ruido generado.
  - **Banner `Intent vs. Diff Drift` y filtros instantáneos:** Compara los archivos planificados frente al diff real y ofrece chips de filtro rápido (**`Todos`**, **`Fuera de plan`**, **`Alto riesgo`**, **`Solo código`**, **`Mutantes vivos`**).
  - **Navegación por teclado y mutantes vivos:** Pulsa **`[`** y **`]`** para recorrer los archivos visibles; ante `l4_mutation_failed`, `DiffSheet` resume los mutantes supervivientes y los resalta línea a línea en el diff.
- **Conexiones de flujo sin arcos cruzados:** Entre hojas abiertas, enlaces limpios siguen el reordenamiento por lomos (`1`-`6`) o arrastrar y soltar.

## Hoy — turno (`S`, `TodayShiftOverlay`)

Pulsa **`S`** para abrir **`TodayShiftOverlay`**, separado del Chat con el Coordinador (`M`):

- **Gráfico de paralelismo y commits:** Visualiza la concurrencia de workers y los commits aterrizados en `main` durante el turno.
- **`Review Fatigue` (`TodayShiftOversight`) y calibración `Hedwig` ([ADR-0043](/adr/ADR-0043)):** Mide la fatiga de revisión y aloja la calibración dinámica de 12 horas `A0–A4` en `TodayShiftOverlay` (sin sobrecargar la barra superior).
- **Principales fuentes de fricción (`TodayShiftFriction`):** Agrupa retrocesos, fallos `A0` y colisiones por categoría y componente C4, con botón **Crear tarea** en 1 clic.

## Stream, `KnowledgeOverlay` (`B`), `C4NodeSheet` y `GraphOverlay` (`G`)

- **Stream, Ancla fija y Collision Radar:** **Stream** separa **Awaiting Decision**, **External Signals** (incluido `Git · main`) y **Recently in main**; la hoja `#1` permanece fija y el riel **Links** prioriza `!= Divergences` ([ADR-0016](/adr/ADR-0016)) con selección automática de lente (`defaultLensForNode`).
- **Tarjetas vivas de 16 invariantes (`INV-001..INV-016`, [ADR-0044](/adr/ADR-0044)):** `KnowledgeOverlay` (`B`) y `C4NodeSheet` muestran tarjetas vivas con estado y salto directo al archivo de prueba que valida cada invariante y a su especificación OpenSpec.
- **`GraphOverlay` (`G`, [ADR-0045](/adr/ADR-0045)):**
  - **`Working-Set Dual Projection`:** Centra el grafo en el trabajo activo por defecto, muestra el contador de nodos ocultos y ofrece un estado vacío honesto con salto en 1 clic al grafo completo.
  - **`Node Inspector` derecho (`340 px`) y HUD flotante:** Un clic abre el inspector con **`Code Pin` (`PinnedCodeExcerpt`)** integrado; soporta `drag-to-pan`, zoom con `Cmd/Ctrl+wheel`, HUD flotante (`Zoom/Fit/Legend`), `defaultLensForNode` + **`Kind Lens`** y `V` para alternar **Desk Horizon** y **Layer Map**.

## Escala acumulativa de nivel de control (`Control Level A0..A4`)

El selector de la barra superior y de los ajustes sigue una escala acumulativa unificada **A0..A4** ([ADR-0029](/adr/ADR-0029)). Las verificaciones deterministas de máquina **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, detección de secretos, `test-guard`, `reflexion`, `erosion`) son siempre obligatorias en cualquier nivel.

| Nivel | Responsabilidad y delegación acumulativa |
| :--- | :--- |
| **A0** *(por defecto)* | Solo se ejecutan automáticamente las verificaciones deterministas de máquina; todas las decisiones **A1–A4** permanecen en manos del operador. |
| **A1** | Delega aclaraciones (`vrn agent ask`) y entradas internas de bajo riesgo al Chief Coordinator con validación de servidor y Override en 1 clic. **A2–A4** siguen siendo del operador. |
| **A2** | Suma a **A1** la aprobación de planes y aceptación de entregas limpias (`<= 350 LOC`, 100% de comprobaciones **A0** en verde). **A3** y **A4** siguen estrictamente bajo control del operador. |
| **A3** | Si el operador selecciona explícitamente **A3**, también se delegan los portones **A3** (bloqueos críticos, diffs de alto riesgo, perímetro protegido, `> 350 LOC`, taint IFC y cuarentena), manteniendo obligatorias las comprobaciones **A0** y el Override en 1 clic. La fusión **A4** sigue siendo del operador. |
| **A4** | Suma a **A3** la fusión local en `main`, siempre protegida por verificaciones **A0** obligatorias, rama destino limpia, ventana de veto y Undo en 1 clic. |

Atajos clave: `⌃⌥Space` / `⌥⌘K` (Spotlight), `/` (filtro Stream), `M` (Chat con el Coordinador), `S` (Hoy — turno), `B` (Knowledge), `G` (Graph), `[` / `]` (hojas o archivos en `DiffSheet`), `P` (Plan), `D` (Diff), `A` (Aprobar), `R` (Devolver), `T` (Tema), `Esc` (cerrar capa superior).

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Chat con el Coordinador y gestión de agentes](/es/guide/coordinator)
- [Descargas (EN)](/guide/downloads) · [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
