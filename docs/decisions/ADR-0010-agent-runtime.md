# ADR-0010 — Agent Runtime indépendant et routage déterministe

- Statut : accepté (v0.6.0)
- Contexte : v0.5.1 ne connaît qu'un agent, construit à la volée dans
  `app.ActiveAgent`, et l'exécute directement dans `executeStep`. Le moteur
  de workflow et l'exécution d'agent sont couplés ; il n'existe ni registre,
  ni routage par département, ni tentative persistée, ni annulation réelle.
- Décision :
  1. `internal/agent` porte le modèle déclaratif (`Spec`), le `Registry`
     (fabriques d'adaptateurs par provider) et le `Router` (étape →
     agent, fallback explicite).
  2. `internal/agentruntime` porte le cycle de vie d'une exécution et ne
     dépend ni de `workflow`, ni de `storage`.
  3. `internal/process` centralise l'exécution argv : jamais de shell,
     groupe de processus sur Unix, SIGTERM puis SIGKILL, timeout,
     annulation, sorties plafonnées.
  4. Le plan d'agents d'un run est figé au démarrage et stocké dans les
     options du run. Une reprise ne substitue jamais silencieusement un
     agent ; un fallback doit être déclaré dans la configuration.
  5. `Generic` reste l'adaptateur par défaut et conserve son comportement
     one-shot. Les capacités non supportées (sessions, streaming
     structuré) sont déclarées explicitement, jamais supposées.
- Conséquences : le runtime est testable sans workflow ; les configurations
  v0.5.1 restent valides via la clé `agent` historique ; les secrets ne
  sont jamais persistés (références de variables uniquement).
