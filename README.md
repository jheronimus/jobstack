# jobstack

A personal job-search daemon for non-tech roles in tech and digital. It
collects vacancies from Telegram and HH.ru, ranks them with an LLM, and sends a
daily Telegram digest.

Jobstack is structurally multi-user but currently runs for one user on a trusted
home-network host.

## Development

Requires Python 3.12+, [uv](https://docs.astral.sh/uv/), and
[just](https://just.systems/).

```sh
just setup
just validate
```

Architecture and product behavior are documented under `docs/`.
