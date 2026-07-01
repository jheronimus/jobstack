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

All layers are **multi-user by design**: every data model and storage
schema is keyed by user identity. Single-user deployment is the current
operating mode; multi-user load hardening is a separate future task.

## Branches

- `main` — stable; receives commits only after CI passes on `testing`
- `testing` — all development work; CI runs here

## Agent directives

### Document size limit

**No document in this repo may exceed 5 KB.** If a file crosses that
threshold, stop, notify the user, and plan a split before adding more
content.

### Validation gate

Before proposing commits or reporting tasks as done, run the quality gate:

```sh
just verify
```

The gate is automatically enforced locally on `git push` via a pre-push hook.
Detailed code quality rules are documented in [QUALITY.md](file:///home/user/Projects/jobstack/docs/QUALITY.md).

### Layout rules

- `src/` contains one subdirectory per domain (`telegram/`, `hh/`,
  `agent/`, `digest/`, `bot/`, `server/`).
- `__init__.py` files stay empty — no re-exports, no side effects.
- Import from submodules directly: `from telegram.collect import fetch`.

### See also

- `docs/RULES.md` — project-level principles
- `docs/STYLE.md` — Python coding standards
