# ADR-0015 — v0.6.4 hardening: bound evidence, strict statuses, real cancellation

- Statut : accepté (v0.6.4)
- Date : 2026-12-08

## Contexte

L'audit indépendant de v0.6.3 a conclu BLOCKED : les preuves QA/Security
n'étaient pas liées au Change Set exact, des contrôles non exécutés
pouvaient réussir, Ctrl-C n'atteignait pas l'agent, et les exports
suivaient les symlinks.

## Décision

- Les campagnes portent une phase (pre_agent, post_agent, manual), un
  fingerprint du Change Set et la tentative Development ; le gate de
  Delivery exige les campagnes post_agent liées au dernier Change Set
  vérifié et revérifie artefacts et findings.
- Les statuts sont stricts : seul passed satisfait un contrôle requis ;
  not_applicable rend explicite la non-applicabilité.
- Le CLI s'exécute sous un contexte SIGINT/SIGTERM transmis au runner
  de processus, qui termine le groupe entier sur Unix.
- Les exports sont atomiques, vérifiés et refusent symlinks et
  destinations non vides.
- Les commandes issues de la configuration projet exigent
  verification.trust_project_commands dans la configuration globale.
- Les plans d'agents pinent provider, exécutable, fallback et capacités.

## Conséquences

Schéma v10 additif ; les anciennes campagnes (phase manual, fingerprint
vide) restent consultables mais ne satisfont jamais le gate strict.
Aucune sandbox n'est introduite : agents et commandes approuvées
conservent les permissions du processus ΦBelix.
