# ADR-0003: gstack as an external, dynamically discovered skill provider

- Status: accepted
- Date: 2026-11-28

## Context

gstack supplies the working methods (skills) Obelix uses. The installation
location varies per machine, the skill set evolves independently of Obelix, and
the real layout contains several skill roots (generated copies, canonical
sources, variant sets) that can duplicate the same skill under different paths.

## Decision

- gstack is a **dependency, read-only**: Obelix never modifies its files.
- Skill discovery is **dynamic**: scan candidate roots to a bounded depth,
  parse `SKILL.md` YAML frontmatter, deduplicate by name keeping the
  shallowest path, record other copies as variants, and report invalid files
  as issues instead of failing the whole discovery.
- The generic `skill.Provider` interface isolates the model from gstack so
  other skill sources can be added later.

## Consequences

- No hardcoded skill catalog; `obelix skills` reflects the real installation.
- One broken SKILL.md never hides the others.
- Multi-version/multi-installation support has a defined seam
  (`gstack.Installation`, `Find`, `Candidate`).
