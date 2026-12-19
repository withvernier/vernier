# Sliding Desk y los cuatro espacios

**Sliding Desk** (`http://127.0.0.1:8791/`) es la cabina local de decisiones de Vernier, diseñada sin barras laterales permanentes ni proliferación de pestañas. Tareas, diffs, planes, ADR y componentes C4 se despliegan horizontalmente de izquierda a derecha como hojas deslizantes, preservando tu recorrido en lomos verticales numerados.

Para el trasfondo arquitectónico, consulta [Resumen de conceptos (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014) y [ADR-0015](/adr/ADR-0015).

## Los cuatro espacios de Vernier

Cambia entre los cuatro espacios de ingeniería sin perder la cadena de hojas abiertas:

| Espacio | Función | Cómo abrirlo |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Cadena horizontal de hojas deslizantes (Stream, Tarea, Diff, Plan, ADR, C4) con Ancla fija y riel derecho **Links** | Lienzo por defecto (`H` enfoca Stream, `O` abre Exposé, `S` abre Today) |
| **HQ (Coordinador)** | Orquestación de oleadas paralelas MWIS, modos `suggest` / `armed` / `paused`, registros en vivo y Action Cards | Indicador del Coordinador en la barra superior ([guía](/es/guide/coordinator)) |
| **Knowledge (Conocimiento)** | Catálogo versionado de OpenSpec, registro ADR, mapa C4 interactivo y búsqueda híbrida | `B` |
| **Graph (RealityGraph)** | Grafo bidireccional en vivo con dos lentes (`V` alterna vista) sobre las 5 capas de contexto | `G` |

## Stream, Ancla fija y Radar de colisiones

- **Tres carriles claros:** La hoja izquierda **Stream** separa **Awaiting Decision** (solo solicitudes A1–A4 que requieren tu respuesta), **External Signals** (correos `.eml`, Jira, notas externas en cuarentena y commits directos `Git · main`) y **Recently in main** (commits verificados mediante `git_proof`).
- **Ancla fija:** La hoja `#1` nunca se expulsa al superar 6 hojas abiertas; las hojas intermedias más antiguas se pliegan de forma compacta. Pulsa `1`–`6` o haz clic en un lomo para enfocarlo.
- **Riel Links y Collision Radar:** A la derecha de la hoja activa se muestran hasta 7 vínculos priorizados, fijando en la parte superior `≠ Divergences` (incluidos conflictos `concurrent_touch` cuando dos tareas o `Git · main` tocan los mismos archivos).

## RealityGraph de doble lente (`G`)

Pulsa `G` para abrir **RealityGraph** y `V` para alternar entre sus dos lentes deterministas (sin secuestrar la tecla `Tab`):

1. **Desk Horizon (por defecto):** Muestra tu ruta de hojas abiertas con vecinos a 1 salto y horizonte atenuado a 2 saltos (`<= 20` nodos, `<= 35` aristas).
2. **Layer Map (`V`):** Organiza los nodos en 5 columnas deterministas: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`.

Haz clic en un nodo para acoplar su hoja a la derecha del escritorio; usa `Shift + clic` para añadirla a tu recorrido sin salir del grafo.

## Aprobación gradual A0–A4 y fusión local

| Nivel | Responsabilidad |
| :--- | :--- |
| **A0** | Comprobaciones deterministas automáticas: `tree_sha`, límites de escritura `PreToolUse`, detección de secretos, `test-guard` y `evaluate` aislado. |
| **A1** | Preguntas de aclaración del agente cuando falta información o permisos de ruta (`vrn agent ask`). |
| **A2** | Aprobación humana del plan OpenSpec (rutas permitidas y escenarios obligatorios) y aceptación independiente de cada parte revisando diff y evidencia. |
| **A3** | Escalado de cambios críticos de arquitectura o contrato que detiene trabajos dependientes hasta tu veredicto. |
| **A4** | Fusión local explícita: aprobar una parte nunca fusiona automáticamente en `main`; cuando todas las partes están listas, el operador ejecuta el merge fast-forward o `git merge-tree` sin contacto. |

Atajos clave: `P` (Plan), `D` (Diff), `A` (Aprobar), `R` (Devolver), `T` (Tema claro/oscuro), `Esc` (cerrar capa superior).

## Lecturas relacionadas

- [Primeros pasos](/es/guide/getting-started)
- [Coordinador integrado y HQ](/es/guide/coordinator)
- [Descargas (EN)](/guide/downloads) · [Arquitectura C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
