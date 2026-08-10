# jobstack

A personal job-search daemon for non-tech roles in tech and digital. It
collects vacancies from Telegram and HH.ru, ranks them with an LLM, and sends a
daily Telegram digest. Structurally multi-user but currently runs for one user
on a trusted home-network host.

## Install on a clean host

Local machine needs `git`, `just`, `uv`, and an SSH alias (in `~/.ssh/config`)
for the host. Host must be Alpine or Debian/Ubuntu with root access over SSH.

### 1. Clone and configure

```sh
git clone git@github.com:jheronimus/jobstack.git && cd jobstack
cp deploy_sample.cfg deploy.cfg
```

Edit `deploy.cfg` (gitignored):
- `DEPLOY_REMOTE` — SSH alias from `~/.ssh/config`
- `DEPLOY_IMAGE` / `DEPLOY_GHCR_USER` — your GHCR repo and GitHub user
- `DEPLOY_GHCR_PAT` — a **classic** GitHub PAT with `read:packages` (fine-grained
  PATs do not work with GitHub Packages)
- `DEPLOY_URL` — e.g. `http://my-host.local/jobstack/`

### 2. Create credentials

- **Telegram user client** — https://my.telegram.org → *API development tools*;
  note the `api_id` and `api_hash`.
- **Telegram bot** — message @BotFather → `/newbot`, save the token.
- **AI API** — an OpenAI-compatible key, base URL, and model (e.g.
  `https://opencode.ai/zen/go/v1`, `deepseek-v4-flash`).
- **HH.ru session** — log in to hh.ru in a browser, export the cookie JSON array
  (EditThisCookie-style). The bot accepts the JSON or an uploaded file.

### 3. Provision the host

```sh
just setup
```

Installs podman, Caddy, and a persistent `jobstack` service (OpenRC on Alpine,
systemd on Debian/Ubuntu), then deploys the current image.

### 4. Write the host environment file

`just setup`/`just update` copy `deploy/env.example` to
`/home/user/.local/src/jobstack/.env` if absent. Fill it in on the host:

```sh
ssh my-host 'vim /home/user/.local/src/jobstack/.env'
```

```
TELEGRAM_BOT_TOKEN=...
TG_API_ID=...
TG_API_HASH=
```

### 5. Authorize the Telegram user session

The container needs an authorized Telethon session at
`/etc/jobstack/telegram.session`. Create it once (you'll be asked for the
phone number and the login code):

```sh
ssh my-host
sudo podman exec -it jobstack python - <<'PY'
import asyncio
from telethon import TelegramClient
async def main():
    c = TelegramClient("/etc/jobstack/telegram.session", API_ID, "API_HASH")
    await c.start()
    await c.disconnect()
asyncio.run(main())
PY
```

(Use your real `api_id`/`api_hash`.) Restart the service afterwards:
`sudo rc-service jobstack restart` (Alpine) or
`sudo systemctl restart jobstack` (Debian/Ubuntu).

### 6. First-run configuration

- Open the WebUI at `DEPLOY_URL` and add an AI profile (endpoint, model, key)
  under *AI Profiles*.
- Message your bot with `/start` — it registers the sender as pending. Approve
  the user and mark them as *me* under *Admin → Users* in the WebUI.
- Send `/hh_auth` to the bot and paste the HH.ru cookies JSON (or upload the
  file). The session is validated with headless Firefox.
- `/custom_prompt` appends a personal filter to the shared prompt.

### 7. Deploy updates

```sh
just update
```

Pulls the CI-built image, restarts the service, and verifies the WebUI.

## Day-to-day

| Command | Purpose |
|---|---|
| `just update` | Deploy the latest image |
| `just status` | Service status on the host |
| `just logs` | Tail container logs |
| `just ssh` | Interactive shell in the container |
| `just validate` | Local quality gate (also runs on every push) |

Architecture and product behavior are documented under `docs/`.
