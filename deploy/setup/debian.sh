#!/bin/sh
# Provision jobstack on Debian/Ubuntu (systemd): docker, caddy, the
# jobstack container (kept alive by docker's restart policy), scoped
# passwordless sudo for `just update`.
# Usage: debian.sh <site-host> <remote-src> <staging>
set -e

host="$1"
src="$2"
staging="$3"
deploy="$staging/deploy"

. "$deploy/setup/common.sh"

export DEBIAN_FRONTEND=noninteractive

# System user whose uid (1001) matches the container's --user for the
# mounted config/data volumes.
if ! id -u agent >/dev/null 2>&1; then
	useradd -m -u 1001 -s /bin/bash agent
	echo "[debian] created user agent (uid 1001)"
fi

apt-get update
apt-get install -y docker.io sudo gnupg
systemctl enable docker
systemctl start docker

# Drop the legacy podman-based systemd service: the container is now managed
# directly by docker via --restart unless-stopped.
if [ -f /etc/systemd/system/jobstack.service ]; then
	systemctl stop jobstack 2>/dev/null || true
	systemctl disable jobstack 2>/dev/null || true
	rm -f /etc/systemd/system/jobstack.service /etc/jobstack.env
	systemctl daemon-reload
	echo "[debian] removed legacy jobstack systemd service"
fi

# Caddy is not in the default Debian/Ubuntu repos; add the official repo.
if ! command -v caddy >/dev/null 2>&1; then
	apt-get install -y debian-keyring debian-archive-keyring apt-transport-https curl
	curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/gpg.key' |
		gpg --dearmor -o /usr/share/keyrings/caddy-stable-archive-keyring.gpg
	curl -1sLf 'https://dl.cloudsmith.io/public/caddy/stable/debian.deb.txt' |
		tee /etc/apt/sources.list.d/caddy-stable.list
	apt-get update
	apt-get install -y caddy
fi

# Passwordless escalation for `just update`, scoped to the maintenance
# commands it runs (no shell, no arbitrary commands).
printf '%s\n' \
	'%sudo ALL=(root) NOPASSWD: /usr/bin/tar, /bin/tar, /usr/bin/cp, /bin/cp, /usr/bin/chown, /bin/chown, /usr/bin/chmod, /bin/chmod, /usr/bin/mkdir, /bin/mkdir, /usr/bin/tee, /bin/tee, /usr/bin/docker, /bin/docker' \
	>/etc/sudoers.d/jobstack
chmod 0440 /etc/sudoers.d/jobstack

# Keep a fresh copy of deploy/ and scripts/ on the host for maintenance.
mkdir -p "$src"
cp -a "$deploy" "$src/"
if [ -d "$staging/scripts" ]; then
	cp -a "$staging/scripts" "$src/"
fi
chown -R agent:agent "$src"

# Download AI models for llama.cpp and System 1
if [ -f "$src/scripts/get-models.sh" ]; then
	su -s /bin/bash agent -c "$src/scripts/get-models.sh" || true
fi

install_caddyfile "$host" "$deploy/caddy/Caddyfile.jobstack"
systemctl enable caddy
systemctl restart caddy

rm -rf "$staging"
echo "[debian] setup complete"
