# Sliding Desk et les quatre espaces

**Sliding Desk** (`http://127.0.0.1:8791/`) est le poste local de décision de Vernier, conçu sans barres latérales permanentes ni accumulation d'onglets. Tâches, diffs, plans, ADR et composants C4 s'ouvrent horizontalement de gauche à droite en feuilles coulissantes, tandis que des tranches verticales numérotées conservent votre fil d'analyse.

Le contexte architectural est détaillé dans [Vue d'ensemble des concepts (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014), [ADR-0015](/adr/ADR-0015), [ADR-0025](/adr/ADR-0025) et [ADR-0029](/adr/ADR-0029).

## Les quatre espaces et la recherche native

Passez librement entre les quatre espaces, Spotlight natif macOS et le filtre du Stream sans perdre la chaîne de feuilles ouvertes :

| Espace | Rôle | Accès |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Chaîne horizontale de feuilles coulissantes (Stream, Tâche, Diff, Plan, ADR, C4) avec Ancre fixe et rail droit **Links** | Espace par défaut (`H` focalise Stream, `O` ouvre Exposé) |
| **Chat Coordinateur** | Dialogue en direct avec le Chief Coordinator, dock inférieur des agents actifs, rail de sessions et paramètres globaux ([guide](/fr/guide/coordinator)) | `M` ou `S` |
| **Knowledge (Connaissances)** | Catalogue versionné OpenSpec, registre ADR, carte C4 interactive et zones de contexte | `B` |
| **Graph (RealityGraph)** | Graphe bidirectionnel en direct à deux lentilles (`V` pour basculer) sur les 5 couches de contexte | `G` |
| **Recherche (Spotlight / Stream / CLI)** | Spotlight natif macOS au-dessus de toute fenêtre (tâches, documents, code, commandes), filtre du Stream `/` et `vrn agent search` | `⌃⌥Space` / `⌥⌘K` (macOS), `/` (filtre Stream) |

## Spotlight natif macOS, filtre du Stream et paramètres globaux

- **Spotlight natif macOS, filtre du Stream et CLI :** L'ancienne fenêtre web `Cmd+K` a été retirée pour éviter tout doublon. Sur macOS, `⌃⌥Space` / `⌥⌘K` ouvre le panneau Spotlight natif de `Vernier.app` adossé à la recherche locale PostgreSQL 17 ([ADR-0026](/adr/ADR-0026)) avec les préfixes `#` (Tâches), `@` (Documents : ADR, OpenSpec, C4), `/` (Code) et `>` (Commandes) ; dans le navigateur, `/` filtre le Stream et `vrn agent search` interroge le même index en CLI.
- **Bouton global Paramètres dans la barre supérieure :** À côté du sélecteur de niveau de contrôle (`A0 | A1 | A2 | A3 | A4`), le bouton global **Paramètres** dans la barre supérieure ouvre la fenêtre de réglages regroupant les onglets **Contrôle**, **Runners** et **Journal**.

## Fiche de tâche, feuille Diff et liens de flux nets

- **Fiche de tâche structurée :** Sous l'énoncé de la tâche, cinq cartes neutres repliables organisent l'avancement sans surcharge visuelle : **Plan**, **Résultat**, **Contrôles et journaux**, **Fichiers modifiés** et **Historique**.
- **Feuille Diff épurée :** La feuille **Diff** présente distinctement les fichiers modifiés et les preuves déterministes **A0** sans cadres imbriqués superflus.
- **Liens de flux vivants sans arcs croisés :** Entre les feuilles ouvertes, des liaisons propres et sans croisements matérialisent les dépendances actives et se réajustent fluidement lorsque vous réordonnez les feuilles via leurs tranches (`1`-`6`) ou par glisser-déposer.

## Stream, Ancre fixe et Collision Radar

- **Trois voies distinctes :** La feuille **Stream** à gauche sépare **Awaiting Decision** (uniquement les décisions A1–A4 attendant votre arbitrage), **External Signals** (e-mails `.eml`, Jira, notes externes en quarantaine et commits directs `Git · main`) et **Recently in main** (commits validés par `git_proof`).
- **Ancre fixe :** La feuille `#1` n'est jamais évincée au-delà de 6 feuilles ouvertes ; les feuilles intermédiaires plus anciennes se replient dans un jeton compact. Utilisez `1`–`6` ou cliquez sur une tranche pour la focaliser.
- **Rail Links et Collision Radar :** À droite de la feuille active s'affichent les liens prioritaires avec `!= Divergences` épinglé en tête (y compris les conflits `concurrent_touch` lorsque deux tâches ou `Git · main` modifient les mêmes fichiers, [ADR-0016](/adr/ADR-0016)).

## RealityGraph à double lentille (`G`)

Appuyez sur `G` pour ouvrir **RealityGraph**, puis sur `V` pour basculer entre les deux vues déterministes (sans détourner la touche `Tab`) :

1. **Desk Horizon (par défaut) :** Met en lumière votre parcours de feuilles ouvertes avec les voisins à 1 saut et un horizon atténué à 2 sauts (`<= 20` nœuds, `<= 35` arêtes).
2. **Layer Map (`V`) :** Aligne les nœuds en 5 colonnes déterministes : `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / !=`.

Un clic attache la feuille à droite du bureau et revient au canevas ; `Shift + clic` l'ajoute à votre piste sans quitter le graphe.

## Échelle cumulative de niveau de contrôle (`Control Level A0..A4`)

Le sélecteur dans la barre supérieure et les paramètres suit une échelle cumulative unifiée **A0..A4** ([ADR-0029](/adr/ADR-0029)). Les vérifications machine déterministes **A0** (`Evaluator`, `tree_sha`, `PreToolUse`, détection de secrets, `test-guard`, `reflexion`, `erosion`) demeurent **toujours** obligatoires à chaque niveau.

| Niveau | Responsabilité et délégation cumulative |
| :--- | :--- |
| **A0** *(par défaut)* | Seules les vérifications machine déterministes tournent automatiquement ; toutes les décisions **A1–A4** restent sous contrôle de l'opérateur. |
| **A1** | Délègue les clarifications (`vrn agent ask`) et entrées internes à faible risque au Chief Coordinator avec validation serveur et Override en 1 clic. **A2–A4** restent à l'opérateur. |
| **A2** | Ajoute à **A1** la validation de plans et l'acceptation de livrables propres (`<= 350 LOC`, 100 % des contrôles **A0** verts). **A3** et **A4** restent strictement réservés à l'opérateur. |
| **A3** | Sur choix explicite de l'opérateur, délègue aussi les jalons **A3** (décisions critiques, diffs à haut risque, périmètre de sécurité protégé, `> 350 LOC`, taint IFC, quarantaine), tout en conservant les contrôles **A0** obligatoires et l'Override en 1 clic. La fusion **A4** reste à l'opérateur. |
| **A4** | Ajoute à **A3** la fusion Git locale dans `main` (fast-forward ou `git merge-tree` sans contact), protégée par les contrôles **A0** obligatoires, une branche cible propre, une fenêtre de veto configurable et un retour arrière (Undo) en 1 clic. |

Raccourcis clés : `⌃⌥Space` / `⌥⌘K` (Spotlight natif macOS), `/` (filtre Stream), `M` / `S` (Chat Coordinateur / Aujourd'hui), `P` (Plan), `D` (Diff), `A` (Approuver), `R` (Renvoyer), `T` (Thème clair/sombre), `Esc` (fermer le panneau actif).

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Chat Coordinateur et gestion des agents](/fr/guide/coordinator)
- [Téléchargements (EN)](/guide/downloads) · [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
