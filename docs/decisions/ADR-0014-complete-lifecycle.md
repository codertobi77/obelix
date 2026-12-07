# ADR-0014 — Cycle logiciel complet `idea-to-delivery`

- Statut : accepté (v0.6.3)
- Contexte : `workflow.Standard()` déclare neuf étapes, mais seules les
  quatre premières sont exécutables. Development → Retrospective n'ont ni
  comportement ni vérification.
- Décision :
  1. Un nouveau builtin `idea-to-delivery@1.0.0` intègre les neuf étapes ;
     `discovery-to-architecture` reste inchangé et disponible.
  2. `workflow.Step` gagne `operation`, `scope`, `required_capabilities` et
     des checks typés (phase pré/post, paramètres, commande nommée,
     optionnel). Les champs sont `omitempty` pour préserver les snapshots
     historiques.
  3. Development prépare un workspace, exécute l'agent Engineering, capture
     le Change Set, évalue le périmètre et produit les artefacts.
  4. Quality Assurance exécute build/tests avant de demander le rapport à
     l'agent, puis vérifie le rapport et bloque si un check requis échoue.
  5. Security Review analyse le Change Set et les dépendances, signale les
     limites des outils absents et bloque les vulnérabilités critiques.
  6. Delivery génère un manifeste, des notes de version et des instructions
     de build déterministes, vérifie les checks antérieurs et reste soumise
     à approbation humaine. Aucun déploiement automatique.
  7. Retrospective est générée depuis les enregistrements réels (tasks,
     attempts, changes, vérifications, approbations, événements) ; l'agent
     n'invente aucune métrique.
  8. Aucune boucle de correction automatique : la reprise est explicite.
- Conséquences : les runs historiques restent lisibles avec leur snapshot ;
  un projet de démonstration peut être développé, vérifié et préparé pour
  sa livraison avec un faux agent dans les tests.
