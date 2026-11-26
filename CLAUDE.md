# CLAUDE.md — Blockchain Governance Watch

Persistent instructions for Claude Code sessions in this repository.

## Project

Distributed, fault-tolerant web crawler for blockchain governance proposals, improvement proposals and community discussions (individual course assignment, Phase 1). Phase 2 will add embeddings, AI extraction, RAG and GraphRAG on top of this system.

Roles: the user makes architectural and product decisions; Claude implements, tests, documents and handles Git when authorized. A senior developer reviews decisions and work externally.

## Always read first

- [docs/architecture.md](docs/architecture.md) — approved decisions, open decisions, risks, planned vs. implemented components.
- [docs/requirements.md](docs/requirements.md) — traceable requirements checklist and progress tracker.
- `docs/assignment/` — the authoritative assignment PDF and instructor notes. Local reference only: **never modify, delete, stage or commit anything in it.** It is Git-ignored.

Keep both docs current: update requirement statuses only after the acceptance criterion is verified, and mark components IMPLEMENTED in architecture.md when they land.

## Scope and architecture

- Implement **one clearly defined task or milestone at a time**.
- Do not introduce new technologies, dependencies or architectural patterns without the user's approval. The agreed stack is in architecture.md §3; no Kubernetes, object storage or extra infrastructure without discussion.
- Prefer straightforward implementations over unnecessary abstractions.
- Do not implement features that were not requested.
- When an unresolved architectural decision, a major trade-off, a conflict with the requirements, or a reason to change the agreed design comes up, **stop and ask the user at that moment** (use the interactive question tool): explain the problem, the alternatives, their pros and cons, and your recommendation. Wait for the answer before doing dependent work. Record the decision in architecture.md.
- Ordinary low-impact implementation choices that do not affect architecture, scope, compliance or course requirements can be made independently — mention them in the summary.
- Never weaken, drop or silently skip an assignment requirement. If a requirement cannot be met, say so explicitly.

## Code quality

- Readable, maintainable, idiomatic code (idiomatic Go; `gofmt`).
- Write and run relevant tests for every change.
- Unit tests use **saved fixtures**, never live websites. Do not crawl or fetch real sites unless the user explicitly authorizes it.
- Handle errors explicitly; do not swallow or hide failures.
- Never introduce hardcoded credentials, secrets or personal contact details; configuration comes from environment variables and is documented in `.env.example`.
- **No LLM or AI-based webpage extraction in Phase 1** — selectors, parsers and rules only. No regex-based HTML parsing.
- Respect crawling compliance in all code: robots.txt, terms of service, shared per-domain rate limits, `Retry-After`, no bot-detection evasion.

## Git workflow

- Never commit, push, merge or open a pull request **without the user's explicit authorization** for that action.
- Never overwrite, reset or discard existing work without permission.
- **Never run destructive operations without the user's explicit authorization** for that specific operation: for example `docker compose down -v` or other volume removal, database resets, dropping or truncating tables, deleting migrations' applied state, or deleting any persistent data. Ask first, naming exactly what would be deleted. Integration tests may wipe only a dedicated `*_test` database.
- Prefer small, coherent, meaningful commits; do not combine unrelated changes in one commit.
- Use descriptive commit messages following Conventional Commits (`feat:`, `fix:`, `test:`, `docs:`, `chore:`, `ci:`, `refactor:`).
- Work on feature branches, not directly on `main`.

## Review and communication

After each task or milestone:

- Explain significant implementation decisions.
- Report the tests run and their actual results (including failures).
- Identify assumptions, risks and limitations.
- Summarize the files changed.
- **Stop and wait for the user's review** before starting the next milestone.
