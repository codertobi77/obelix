# ADR-0011 — Workspace d'exécution et Change Sets

- Statut : accepté (v0.6.1)
- Contexte : en v0.5.1, l'agent travaille directement dans le dépôt de
  l'utilisateur. Aucun mécanisme ne permet de savoir ce qui a changé, et
  une erreur de l'agent peut altérer des fichiers non commités.
- Décision :
  1. Un projet Git propre est exécuté dans un `git worktree` détaché sous
     `~/.obelix/worktrees/<project>/<run>/<attempt>`.
  2. Un dépôt Git sale est refusé avec un diagnostic explicite. Les
     modifications préexistantes ne sont jamais déplacées, écrasées ou
     commitées.
  3. Un projet non Git est copié dans un répertoire de travail borné ; si
     la copie n'est pas fiable (symlinks dangereux, volume excessif), la
     phase Development est refusée.
  4. Un Change Set persiste le run, l'étape, la tentative, l'agent, le
     workspace, l'état de référence, les fichiers touchés, les patchs et
     les findings de périmètre.
  5. Un worktree est une isolation de travail, pas un sandbox de sécurité.
     Les permissions système de l'agent restent celles du processus.
  6. L'intégration finale n'est jamais automatique : export explicite,
     aucune fusion, aucun push.
- Conséquences : le dépôt utilisateur reste intact ; les changements sont
  inspectables indépendamment du processus ; le disque est consommé par
  les workspaces, dont la conservation est documentée.
