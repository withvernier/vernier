# Sliding Desk et les espaces de travail

**Sliding Desk** (`http://127.0.0.1:8791/`) est le poste local de décision de Vernier, conçu sans barres latérales permanentes ni accumulation d'onglets. Tâches, diffs, plans, ADR et composants C4 s'ouvrent horizontalement de gauche à droite en feuilles coulissantes, tandis que des tranches verticales numérotées conservent votre fil d'analyse. L'interface propose **12 thèmes OKLCH adaptatifs** (5 clairs + 7 sombres, WCAG AA+) et **9 langues**.

Le contexte architectural est détaillé dans [Vue d'ensemble des concepts (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025), [ADR-0029](/adr/ADR-0029) et [ADR-0045](/adr/ADR-0045).

## Espaces, « Aujourd'hui — session » et recherche native

Passez librement entre les espaces, le panneau de session **Aujourd'hui (`S`)**, Spotlight natif macOS et le filtre du Stream sans perdre votre chaîne de feuilles :

| Espace / panneau | Rôle | Accès |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Chaîne horizontale de feuilles coulissantes (Stream, Tâche, Diff, Plan, ADR, C4) avec Ancre fixe et rail droit **Links** | Espace par défaut (`H` focalise Stream, `O` ouvre Exposé) |
| **Chat Coordinateur** *(`AgentChatOverlay`)* | Dialogue en direct avec le Chief Coordinator, dock inférieur (`ChatLiveAgentsDock`) avec `Wave Plan Preview`, rail de sessions et paramètres globaux ([guide](/fr/guide/coordinator)) | `M` |
| **Aujourd'hui — session** *(`TodayShiftOverlay`)* | Graphique de parallélisme et commits, carte `Review Fatigue` (`TodayShiftOversight`), calibration `Hedwig` et **Sources de friction de la session** (`TodayShiftFriction`) avec création de tâche en 1 clic | `S` |
| **Knowledge** *(`KnowledgeOverlay`)* | Catalogue OpenSpec, cartes vivantes des **16 invariants système `INV-001..INV-016`** ([ADR-0044](/adr/ADR-0044)), registre ADR, carte C4 interactive et zones de contexte | `B` |
| **Graph** *(`GraphOverlay` / RealityGraph)* | Graphe en direct avec `Working-Set Dual Projection` ([ADR-0045](/adr/ADR-0045)), `Node Inspector` droit (`340 px`) avec `Code Pin`, HUD flottant et `Kind Lens` | `G` |
| **Recherche (Spotlight / Stream / CLI)** | Spotlight natif macOS au-dessus de toute fenêtre (tâches, documents, code, commandes), filtre du Stream `/` et `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtre Stream) |

## Spotlight natif, thèmes OKLCH et paramètres globaux

- **Spotlight natif macOS, filtre du Stream et CLI :** Sur macOS, `⌃⌥Space` / `⌥⌘K` ouvre le panneau Spotlight natif de `Vernier.app` adossé à PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) avec les préfixes `#` (Tâches), `@` (Documents), `/` (Code) et `>` (Commandes) ; dans le navigateur, `/` filtre le Stream et `vrn agent search` interroge le même index en CLI.
- **Paramètres globaux, 12 thèmes et focus des dialogues :** La barre supérieure regroupe le sélecteur de niveau de contrôle (`A0 | A1 | A2 | A3 | A4`), **Paramètres** (**Contrôle**, **Runners**, **Journal**) et **12 thèmes OKLCH adaptatifs** (5 clairs + 7 sombres, WCAG AA+). Dans `DeskApproveDialog` et `BatchMergeDialog`, le focus initial se place sur le bouton de confirmation (`Enter` confirme, `Esc` annule).

## Fiche de tâche, `DiffSheet` et liens de flux nets

- **Fiche de tâche structurée :** Sous l'énoncé, cinq cartes neutres repliables organisent l'avancement : **Plan**, **Résultat**, **Contrôles et journaux**, **Fichiers modifiés** et **Historique**.
- **`DiffSheet` structuré ([ADR-0034](/adr/ADR-0034), [ADR-0036](/adr/ADR-0036)) :**
  - **Architectural Flow Order :** Trie les fichiers dans l'ordre logique de lecture (`contracts -> domain -> adapters -> tests -> other`) et masque automatiquement le bruit généré.
  - **Bannière `Intent vs. Diff Drift` et filtres instantanés :** Compare le plan approuvé au diff réel et propose des filtres en 1 clic (**`Tous`**, **`Hors plan`**, **`Haut risque`**, **`Code seul`**, **`Mutants survivants`**).
  - **Navigation clavier et mutants survivants :** Les touches **`[`** et **`]`** parcourent les fichiers visibles ; lors d'un `l4_mutation_failed`, `DiffSheet` résume le score de mutation et surligne chaque mutant survivant ligne par ligne dans le diff.
- **Liens de flux sans arcs croisés :** Entre les feuilles ouvertes, les liaisons s'ajustent fluidement au réordonnancement via tranches (`1`-`6`) ou glisser-déposer.

## Aujourd'hui — session (`S`, `TodayShiftOverlay`)

Appuyez sur **`S`** pour ouvrir **`TodayShiftOverlay`**, distinct du Chat Coordinateur (`M`) :

- **Graphique de parallélisme et commits :** Affiche l'activité parallèle des workers et les commits validés dans `main`.
- **`Review Fatigue` (`TodayShiftOversight`) et calibration `Hedwig` ([ADR-0043](/adr/ADR-0043)) :** Suit la fatigue de revue et affiche la calibration dynamique 12 heures `A0–A4` directement dans `TodayShiftOverlay` (sans encombrer la barre supérieure).
- **Sources de friction (`TodayShiftFriction`) :** Regroupe retours, échecs `A0` et collisions par catégorie et composant C4, avec création d'une tâche en 1 clic.

## Stream, `KnowledgeOverlay` (`B`), `C4NodeSheet` et `GraphOverlay` (`G`)

- **Stream, Ancre fixe et Collision Radar :** **Stream** sépare **Awaiting Decision**, **External Signals** (y compris `Git · main`) et **Recently in main** ; la feuille `#1` reste ancrée et le rail **Links** épingle `!= Divergences` ([ADR-0016](/adr/ADR-0016)) avec sélection automatique de lentille (`defaultLensForNode`).
- **Cartes vivantes des 16 invariants (`INV-001..INV-016`, [ADR-0044](/adr/ADR-0044)) :** `KnowledgeOverlay` (`B`) et `C4NodeSheet` affichent des cartes vivantes avec statut et lien cliquable vers le fichier de test vérificateur et la spécification OpenSpec.
- **`GraphOverlay` (`G`, [ADR-0045](/adr/ADR-0045)) :**
  - **`Working-Set Dual Projection` :** Se concentre par défaut sur le travail actif, affiche le compteur de nœuds masqués et un état vide honnête permettant de basculer en 1 clic vers le graphe complet.
  - **`Node Inspector` droit (`340 px`) et HUD flottant :** Un clic ouvre l'inspecteur avec **`Code Pin` (`PinnedCodeExcerpt`)** intégré ; prise en charge de `drag-to-pan`, zoom `Cmd/Ctrl+wheel`, HUD flottant (`Zoom/Fit/Legend`), `defaultLensForNode` + **`Kind Lens`** et `V` pour **Desk Horizon** / **Layer Map**.

## Échelle cumulative de niveau de contrôle (`Control Level A0..A4`)

Le sélecteur dans la barre supérieure et les paramètres suit une échelle cumulative unifiée **A0..A4** ([ADR-0029](/adr/ADR-0029)). Les vérifications machine déterministes **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, détection de secrets, `test-guard`, `reflexion`, `erosion`) demeurent **toujours** obligatoires à chaque niveau.

| Niveau | Responsabilité et délégation cumulative |
| :--- | :--- |
| **A0** *(par défaut)* | Seules les vérifications machine déterministes tournent automatiquement ; toutes les décisions **A1–A4** restent sous contrôle de l'opérateur. |
| **A1** | Délègue les clarifications (`vrn agent ask`) et entrées internes à faible risque au Chief Coordinator avec validation serveur et Override en 1 clic. **A2–A4** restent à l'opérateur. |
| **A2** | Ajoute à **A1** la validation de plans et l'acceptation de livrables propres (`<= 350 LOC`, 100 % des contrôles **A0** verts). **A3** et **A4** restent strictement réservés à l'opérateur. |
| **A3** | Sur choix explicite de l'opérateur, délègue aussi les jalons **A3** (décisions critiques, diffs à haut risque, périmètre protégé, `> 350 LOC`, taint IFC, quarantaine), tout en conservant **A0** obligatoire et Override en 1 clic. La fusion **A4** reste à l'opérateur. |
| **A4** | Ajoute à **A3** la fusion Git locale dans `main`, protégée par **A0** obligatoire, branche cible propre, fenêtre de veto et Undo en 1 clic. |

Raccourcis clés : `⌃⌥Space` / `⌥⌘K` (Spotlight), `/` (filtre Stream), `M` (Chat Coordinateur), `S` (Aujourd'hui — session), `B` (Knowledge), `G` (Graph), `[` / `]` (feuilles ou fichiers dans `DiffSheet`), `P` (Plan), `D` (Diff), `A` (Approuver), `R` (Renvoyer), `T` (Thème), `Esc` (fermer le panneau actif).

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Chat Coordinateur et gestion des agents](/fr/guide/coordinator)
- [Téléchargements (EN)](/guide/downloads) · [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
