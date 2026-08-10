# jobstack

A personal job-search daemon for non-tech roles in tech/digital
(marketing, product, content). It monitors Telegram channels and
HH.ru for new postings, uses an LLM to score and filter them, and
delivers a clean daily digest via Telegram bot.

## Architecture at a glance

| Layer | Role |
|---|---|
| Collectors | Pull raw job ads from Telegram and HH.ru |
| Classifier | Score each ad against the target scope via LLM |
| Digest builder | Assemble and format the daily summary |
| Delivery | Send the digest to the user over Telegram Bot API |
| Bot menu | Let the user manage their own preferences in-chat |
| Server UI | Admin panel for global settings (API keys, endpoints) |

Jobstack is **structurally multi-user but operationally single-user**. User-owned
data and service boundaries carry user identity; sources, ads, and global
settings remain explicitly shared. Onboarding, authorization hardening, and
multi-user load work are deferred until additional users are planned.

## Branches

- `main` — all active development; every push runs CI
- `jobstack-old` — archived pre-restart implementation; preserve unchanged

## Agent directives

### Document size limit

**No markdown documentation file (e.g. .md files in docs/ or AGENTS.md) in this repo may exceed 5 KB.** If a markdown file crosses that
threshold, stop, notify the user, and plan a split before adding more
content. This limit does not apply to source code files.


### Validation gate

Before proposing commits or reporting tasks as done, run the quality gate:

```sh
just validate
```

The gate is automatically enforced locally on `git push` via a pre-push hook
(`scripts/hooks/pre-push`, wired in with `core.hooksPath` by `just dev-setup`).

### Layout rules

- `src/jobstack/` contains one subdirectory per domain. Current set:
  `telegram/`, `headhunter/`, `agent/`, `digest/`, `bot/`, `server/`, `storage/`,
  `sql/`.
  The full layout is in `docs/adr/ARCHITECTURE.md` § Source layout.
- `__init__.py` files stay empty — no re-exports, no side effects.
- Import directly from namespaced submodules:
  `from jobstack.telegram.collect import fetch`.

### See also

- `docs/adr/RULES.md` — project-level principles
- `docs/DIGEST.md` — Telegram digest presentation contract
- `just setup` — provision a host (podman, persistent init, Caddy) once
- `just update` — pull the CI-built GHCR image to the host, restart, verify
