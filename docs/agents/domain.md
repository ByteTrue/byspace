# Domain Docs

How the engineering skills should consume this repo's domain documentation when exploring the codebase.

## Before exploring, read these

- **`docs/glossary.md`**: this repo's authoritative and sole glossary (never create a parallel glossary at the repository root).
- **`docs/adr/`**: read ADRs that touch the area you're about to work in when present.

If `docs/adr/` does not exist yet, **proceed silently**. Don't flag its absence; don't suggest creating it upfront. The `/domain-modeling` skill creates ADRs lazily when architectural decisions get recorded.

## File structure

```
/
├── docs/
│   ├── glossary.md
│   └── adr/
│       └── 0001-example-decision.md
├── internal/
└── web/
```

## Use the glossary's vocabulary

When your output names a domain concept (in an issue title, a refactor proposal, a hypothesis, a test name), use the term as defined in `docs/glossary.md`. Don't drift to synonyms the glossary explicitly avoids.

If the concept you need isn't in the glossary yet, that's a signal: either you're inventing language the project doesn't use (reconsider) or there's a real gap (note it for `/domain-modeling`).

## Flag ADR conflicts

If your output contradicts an existing ADR, surface it explicitly rather than silently overriding:

> _Contradicts ADR-0007, but worth reopening because…_
