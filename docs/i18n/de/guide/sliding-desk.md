# Sliding Desk und die vier Bereiche

**Sliding Desk** (`http://127.0.0.1:8791/`) ist das lokale Entscheidungscockpit von Vernier ohne dauerhafte Seitenleisten oder unübersichtliche Browser-Tabs. Aufgaben, Diffs, Pläne, ADRs und C4-Komponenten öffnen sich horizontal von links nach rechts als gleitende Blätter, während nummerierte Buchrücken deinen Arbeitskontext bewahren.

Den architektonischen Hintergrund findest du in [Konzepte-Übersicht (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014) und [ADR-0015](/adr/ADR-0015).

## Die vier Bereiche von Vernier

Du wechselst jederzeit zwischen vier Arbeitsbereichen, ohne deine geöffnete Blattkette zu verlieren:

| Bereich | Zweck | Aufruf |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Horizontale Kette gleitender Blätter (Stream, Task, Diff, Plan, ADR, C4) mit fixiertem Anker und rechter **Links**-Leiste | Standardansicht (`H` für Stream, `O` für Exposé, `S` für Today) |
| **HQ (Koordinator)** | Parallele MWIS-Agentenwellen, Modi `suggest` / `armed` / `paused`, Live-Logs und Action Cards | Koordinator-Pill in der oberen Leiste ([Leitfaden](/de/guide/coordinator)) |
| **Knowledge (Wissen)** | Versionierter OpenSpec-Katalog, ADR-Register, interaktive C4-Karte und hybride Suche | `B` |
| **Graph (RealityGraph)** | Bidirektionaler Graph über alle 5 Kontextschichten mit zwei deterministischen Linsen (`V` zum Umschalten) | `G` |

## Stream, fixierter Anker und Collision Radar

- **Drei klare Spuren:** Das linke **Stream**-Blatt trennt **Awaiting Decision** (ausschließlich A1–A4-Entscheidungen), **External Signals** (quarantänierte `.eml`-, Jira- und externe KI-Nachrichten sowie direkte `Git · main`-Commits) und **Recently in main** (per `git_proof` verifizierte Commits).
- **Fixierter Anker:** Blatt `#1` wird selbst bei mehr als 6 offenen Blättern nicht verdrängt; ältere Zwischenblätter falten sich kompakt ein. Über `1`–`6` oder Klick auf die Buchrücken fokussierst du jedes Blatt direkt.
- **Links-Leiste und Collision Radar:** Rechts neben dem aktiven Blatt erscheinen bis zu 7 priorisierte Verknüpfungen. Live-Konflikte (`≠ Divergences`, einschließlich `concurrent_touch` bei parallelen Dateiänderungen) stehen stets ganz oben.

## Zweilinsiger RealityGraph (`G`)

Mit `G` öffnest du das **RealityGraph**-Overlay; mit `V` schaltest du zwischen beiden deterministischen Ansichten um (ohne die normale `Tab`-Fokusnavigation zu blockieren):

1. **Desk Horizon (Standard):** Zeigt deinen offenen Blattpfad mit hervorgehobenem Hauptstrang, 1-Hop-Nachbarn und abgedunkeltem 2-Hop-Horizont (`<= 20` Knoten, `<= 35` Kanten).
2. **Layer Map (`V`):** Ordnet Knoten deterministisch in fünf Spalten an: `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`.

Ein Klick öffnet das Blatt rechts im Desk und kehrt zur Arbeitsfläche zurück; `Shift + Klick` hängt es an deine Spur an, ohne den Graphen zu verlassen.

## Abgestufte A0–A4-Freigaben und lokaler Merge

| Stufe | Zuständigkeit |
| :--- | :--- |
| **A0** | Vollautomatische deterministische Prüfungen: `tree_sha`, `PreToolUse`-Schreibgrenzen, Secret-Scan, `test-guard` und isoliertes `evaluate`. |
| **A1** | Rückfragen eines Agenten bei fehlenden Infos oder benötigten Dateipfaden (`vrn agent ask`). |
| **A2** | Menschliche Freigabe des OpenSpec-Plans (erlaubte Pfade und Pflicht-Checks) sowie unabhängige Abnahme je Teil auf Basis von Diff und Testnachweisen. |
| **A3** | Kritische Architektur- oder Vertragsänderung mit sofortigem Stopp abhängiger Arbeiten bis zur Entscheidung. |
| **A4** | Expliziter lokaler Merge: Das Abnehmen eines Teils führt niemals zu einem Auto-Merge; nach Abschluss aller Teile mergt der Operator per Fast-Forward oder kontaktlosem `git merge-tree` nach `main`. |

Wichtige Tastenkürzel: `P` (Plan), `D` (Diff), `A` (Freigeben), `R` (Zurückweisen), `T` (Hell/Dunkel), `Esc` (Overlay schließen).

## Weiterführende Links

- [Erste Schritte](/de/guide/getting-started)
- [Integrierter Koordinator und HQ](/de/guide/coordinator)
- [Downloads (EN)](/guide/downloads) · [C4-Architektur](/architecture/) · [OpenSpec](/specs/) · [ADR-Register](/adr/) · [GitHub](https://github.com/withvernier/vernier)
