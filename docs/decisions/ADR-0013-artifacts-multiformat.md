# ADR-0013 — Artefacts multi-formats, manifestes et provenance

- Statut : accepté (v0.6.3)
- Contexte : `artifact.Save` écrit toujours un `.md` et ne stocke que
  kind/chemin/sha256/taille. Les livraisons réelles contiennent du JSON, des
  patchs, des rapports, des binaires et des ensembles de fichiers.
- Décision :
  1. Le stockage physique reste sur disque, les métadonnées en SQLite.
  2. Chaque artefact enregistre format, MIME, run, étape, tâche, tentative,
     Change Set, provenance, statut de validation et manifeste éventuel.
  3. Un artefact multi-fichiers est un répertoire accompagné d'un manifeste
     JSON (chemins relatifs, tailles, types, SHA-256). Les chemins sont
     confinés, les symlinks dangereux refusés, et les gros fichiers ne sont
     jamais chargés intégralement en mémoire.
  4. L'intégrité est vérifiable (hashes, fichiers manquants/modifiés,
     références orphelines) et l'export est explicite.
  5. Le comportement Markdown v0.5.1 est préservé.
- Conséquences : les livraisons sont vérifiables et reproductibles ; la
  compatibilité des artefacts historiques est assurée par des valeurs par
  défaut.
