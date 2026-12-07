# ADR-0012 — Moteur de vérification et commandes contrôlées

- Statut : accepté (v0.6.2)
- Contexte : les checks v0.5.1 se limitent à l'existence d'artefacts et à
  des titres Markdown. Un agent peut donc livrer du code qui ne compile pas
  et le workflow le déclare validé.
- Décision :
  1. `internal/verify` définit un contrat `Checker` et un registre fermé.
     Un workflow référence un type et des paramètres, jamais un exécutable.
  2. Les vérifications nécessitant un processus utilisent des commandes
     nommées déclarées dans `verification.commands` (argv séparé, working
     directory confiné, env filtré, timeout, annulation, sorties bornées).
     Aucun `sh -c`.
  3. Seuls des presets internes contrôlés (Go build/test/vet) sont ajoutés
     automatiquement, et uniquement lorsque `go.mod` est présent.
  4. Les résultats sont persistés (`verification_runs`, `checker_results`)
     et présentés à côté des preuves existantes ainsi que dans un artefact
     `verification`. Un check obligatoire en échec bloque la transition ;
     une approbation humaine ne peut pas le promouvoir.
  5. `skipped` et `blocked` sont des statuts distincts de `passed`. Un
     outil absent produit une limitation explicite, jamais un succès.
  6. Les commandes de tests exécutent du code du projet : elles ne sont pas
     considérées comme intrinsèquement sûres, et cela est documenté.
- Conséquences : les workflows restent des données non exécutables ; les
  échecs réels bloquent ; l'historique des vérifications est conservé.
