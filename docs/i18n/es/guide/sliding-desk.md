# Sliding Desk y los cuatro espacios

**Sliding Desk** (`http://127.0.0.1:8791/`) es la cabina local de decisiones de Vernier, diseñada sin barras laterales permanentes ni proliferación de pestañas. Tareas, diffs, planes, ADR y componentes C4 se despliegan horizontalmente de izquierda a derecha como hojas deslizantes, preservando tu recorrido en lomos verticales numerados.

Para el trasfondo arquitectónico, consulta [Resumen de conceptos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025) y [ADR-0029](/adr/ADR-0029).

## Los cuatro espacios y la búsqueda nativa

Cambia entre los cuatro espacios de ingeniería, macOS Spotlight nativo y el filtro del Stream sin perder la cadena de hojas abiertas:

| Espacio | Función | Cómo abrirlo |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadena horizontal de hojas deslizantes (Stream, Tarea, Diff, Plan, ADR, C4) con Ancla fija y riel derecho **Links** | Lienzo por defecto (`H` enfoca Stream, `O` abre Exposé) |
| **Chat con el Coordinador** | Conversación en vivo con el Chief Coordinator, barra inferior de agentes activos, riel de sesiones y ajustes globales ([guía](/es/guide/coordinator)) | `M` o `S` |
| **Knowledge (Conocimiento)** | Catálogo versionado de OpenSpec, registro ADR, mapa C4 interactivo y zonas de contexto | `B` |
| **Graph (RealityGraph)** | Grafo bidireccional en vivo con dos lentes (`V` alterna vista) sobre las 5 capas de contexto | `G` |
| **Búsqueda (Spotlight / Stream / CLI)** | Spotlight nativo de macOS sobre cualquier ventana (tareas, documentos, código, comandos), filtro del Stream `/` y `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtro Stream) |

## Spotlight nativo de macOS, filtro del Stream y ajustes globales

- **Spotlight nativo de macOS, filtro del Stream y CLI:** La antigua capa web `Cmd+K` se eliminó por redundante. En macOS, `⌃⌥Space` / `⌥⌘K` abre el panel nativo Spotlight de `Vernier.app` sobre la búsqueda local integrada en PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) con prefijos `#` (Tareas), `@` (Documentos: ADR, OpenSpec, C4), `/` (Código) y `>` (Comandos); en el navegador `/` filtra el Stream y `vrn agent search` consulta el mismo índice desde CLI.
- **Botón global de Ajustes en la barra superior:** Junto al selector de nivel de control (`A0 | A1 | A2 | A3 | A4`), el botón global de **Ajustes** en la barra superior abre la ventana central de configuración con las pestañas **Control**, **Runners** y **Diario**.

## Tarjeta de tarea, hoja Diff y conexiones de flujo limpias

- **Tarjeta de tarea estructurada:** Debajo del planteamiento de la tarea, cinco tarjetas neutras plegables organizan toda la información sin ruido visual: **Plan**, **Resultado**, **Verificaciones y registros**, **Archivos modificados** e **Historial**.
- **Hoja Diff limpia:** La hoja **Diff** presenta con claridad los cambios de archivos y las evidencias deterministas **A0** sin marcos anidados innecesarios.
- **Conexiones de flujo vivas sin arcos cruzados:** Entre hojas abiertas, enlaces limpios sin cruces reflejan las relaciones activas y se adaptan suavemente al reordenar hojas mediante los lomos (`1`-`6`) o arrastrar y soltar.

## Stream, Ancla fija y Radar de colisiones

- **Tres carriles claros:** La hoja izquierda **Stream** separa **Awaiting Decision** (solo solicitudes A1–A4 que requieren tu respuesta), **External Signals** (correos `.eml`, Jira, notas externas en cuarentena y commits directos `Git · main`) y **Recently in main** (commits verificados mediante `git_proof`).
- **Ancla fija:** La hoja `#1` nunca se expulsa al superar 6 hojas abiertas; las hojas intermedias más antiguas se pliegan de forma compacta. Pulsa `1`–`6` o haz clic en un lomo para enfocarlo.
- **Riel Links y Collision Radar:** A la derecha de la hoja activa se muestran los vínculos priorizados, fijando en la parte superior `!= Divergences` (incluidos conflictos `concurrent_touch` cuando dos tareas o `Git · main` tocan los mismos archivos, [ADR-0016](/adr/ADR-0016)).

## RealityGraph de doble lente (`G`)

Pulsa `G` para abrir **RealityGraph** y `V` para alternar entre sus dos lentes deterministas (sin secuestrar la tecla `Tab`):

1. **Desk Horizon (por defecto):** Muestra tu ruta de hojas abiertas con vecinos a 1 salto y horizonte atenuado a 2 saltos (`<= 20` nodos, `<= 35` aristas).
2. **Layer Map (`V`):** Organiza los nodos en 5 columnas deterministas: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=`.

Haz clic en un nodo para acoplar su hoja a la derecha del escritorio; usa `Shift + clic` para añadirla a tu recorrido sin salir del grafo.

## Escala acumulativa de nivel de control (`Control Level A0..A4`)

El selector de la barra superior y de los ajustes sigue una escala acumulativa unificada **A0..A4** ([ADR-0029](/adr/ADR-0029)). Las verificaciones deterministas de máquina **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, detección de secretos, `test-guard`, `reflexion`, `erosion`) son siempre obligatorias en cualquier nivel.

| Nivel | Responsabilidad y delegación acumulativa |
| :--- | :--- |
| **A0** *(por defecto)* | Solo se ejecutan automáticamente las verificaciones deterministas de máquina; todas las decisiones **A1–A4** permanecen en manos del operador. |
| **A1** | Delega preguntas de aclaración (`vrn agent ask`) y entradas internas de bajo riesgo al Chief Coordinator con validación de servidor y anulación en 1 clic (Override). **A2–A4** siguen siendo del operador. |
| **A2** | Suma a **A1** la aprobación de planes y aceptación de entregas limpias (`<= 350 LOC`, 100% de comprobaciones **A0** en verde). **A3** y **A4** siguen estrictamente bajo control del operador. |
| **A3** | Si el operador selecciona explícitamente **A3**, también se delegan los portones **A3** (bloqueos críticos, diffs de alto riesgo, perímetro de seguridad protegido, `> 350 LOC`, taint IFC y cuarentena), manteniendo obligatorias las comprobaciones **A0** y el Override en 1 clic. La fusión **A4** sigue siendo del operador. |
| **A4** | Suma a **A3** la fusión local en `main` (fast-forward o `git merge-tree` sin contacto), siempre protegida por verificaciones **A0** obligatorias, rama destino limpia, ventana de veto configurable y deshacer en 1 clic (Undo). |

Atajos clave: `⌃⌥Space` / `⌥⌘K` (Spotlight nativo de macOS), `/` (filtro Stream), `M` / `S` (Chat con el Coordinador / Hoy), `P` (Plan), `D` (Diff), `A` (Aprobar), `R` (Devolver), `T` (Tema claro/oscuro), `Esc` (cerrar capa superior).

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Chat con el Coordinador y gestión de agentes](/es/guide/coordinator)
- [Descargas (EN)](/guide/downloads) · [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
