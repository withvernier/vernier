# Sliding Desk et les quatre espaces

**Sliding Desk** (`http://127.0.0.1:8791/`) est le poste local de décision de Vernier, conçu sans barres latérales permanentes ni accumulation d'onglets. Tâches, diffs, plans, ADR et composants C4 s'ouvrent horizontalement de gauche à droite en feuilles coulissantes, tandis que des tranches verticales numérotées conservent votre fil d'analyse.

Le contexte architectural est détaillé dans [Vue d'ensemble des concepts (EN)](/concepts/overview), [ADR-0014](/adr/ADR-0014) et [ADR-0015](/adr/ADR-0015).

## Les quatre espaces de Vernier

Passez librement d'un espace à l'autre sans perdre la chaîne de feuilles ouvertes :

| Espace | Rôle | Accès |
| :--- | :--- | :--- |
| **Desk (Sliding Desk)** | Chaîne horizontale de feuilles coulissantes (Stream, Tâche, Diff, Plan, ADR, C4) avec Ancre fixe et rail droit **Links** | Espace par défaut (`H` pour Stream, `O` pour Exposé, `S` pour Today) |
| **HQ (Coordinateur)** | Orchestration de vagues MWIS en parallèle, modes `suggest` / `armed` / `paused`, journaux en direct et Action Cards | Pastille Coordinateur dans la barre supérieure ([guide](/fr/guide/coordinator)) |
| **Knowledge (Connaissances)** | Catalogue versionné OpenSpec, registre ADR, carte C4 interactive et recherche hybride | `B` |
| **Graph (RealityGraph)** | Graphe bidirectionnel en direct à deux lentilles (`V` pour basculer) sur les 5 couches de contexte | `G` |

## Stream, Ancre fixe et Collision Radar

- **Trois voies distinctes :** La feuille **Stream** à gauche sépare **Awaiting Decision** (uniquement les décisions L1–L4 attendant votre arbitrage), **External Signals** (e-mails `.eml`, Jira, notes externes en quarantaine et commits directs `Git · main`) et **Recently in main** (commits validés par `git_proof`).
- **Ancre fixe :** La feuille `#1` n'est jamais évincée au-delà de 6 feuilles ouvertes ; les feuilles intermédiaires plus anciennes se replient dans un jeton compact. Utilisez `1`–`6` ou cliquez sur une tranche pour la focaliser.
- **Rail Links et Collision Radar :** À droite de la feuille active, jusqu'à 7 liens prioritaires s'affichent avec `≠ Divergences` épinglé en tête (y compris les conflits `concurrent_touch` lorsque deux tâches ou `Git · main` modifient les mêmes fichiers).

## RealityGraph à double lentille (`G`)

Appuyez sur `G` pour ouvrir **RealityGraph**, puis sur `V` pour basculer entre les deux vues déterministes (sans détourner la touche `Tab`) :

1. **Desk Horizon (par défaut) :** Met en lumière votre parcours de feuilles ouvertes avec les voisins à 1 saut et un horizon atténué à 2 sauts (`<= 20` nœuds, `<= 35` arêtes).
2. **Layer Map (`V`) :** Aligne les nœuds en 5 colonnes déterministes : `C4 Components -> ADR -> OpenSpec -> Active Tasks -> Diff / ≠`.

Un clic attache la feuille à droite du bureau et revient au canevas ; `Shift + clic` l'ajoute à votre piste sans quitter le graphe.

## Jalons gradués L0–L4 et fusion locale

| Niveau | Responsabilité |
| :--- | :--- |
| **L0** | Contrôles déterministes automatiques : `tree_sha`, périmètre d'écriture `PreToolUse`, détection de secrets, `test-guard` et `evaluate` isolé. |
| **L1** | Demandes de clarification de l'agent en cas de contexte ou de chemins manquants (`vrn agent ask`). |
| **L2** | Validation humaine du plan OpenSpec (chemins autorisés et scénarios requis) puis acceptation indépendante de chaque partie sur diff et preuves. |
| **L3** | Escalade de changement critique d'architecture ou de contrat mettant en pause les travaux dépendants jusqu'à votre décision. |
| **L4** | Fusion locale explicite : accepter une partie ne fusionne jamais automatiquement dans `main` ; une fois tout validé, l'opérateur déclenche le fast-forward ou `git merge-tree` sans contact. |

Raccourcis clés : `P` (Plan), `D` (Diff), `A` (Approuver), `R` (Renvoyer), `T` (Thème clair/sombre), `Esc` (fermer le panneau actif).

## Pour aller plus loin

- [Démarrage rapide](/fr/guide/getting-started)
- [Coordinateur intégré et HQ](/fr/guide/coordinator)
- [Téléchargements (EN)](/guide/downloads) · [Architecture C4](/architecture/) · [OpenSpec](/specs/) · [ADR](/adr/) · [GitHub](https://github.com/withvernier/vernier)
