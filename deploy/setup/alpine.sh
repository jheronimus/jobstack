#!/bin/sh
# Provision jobstack on Alpine (OpenRC): docker, caddy, the jobstack
# container (kept alive by docker's restart policy), scoped passwordless
# doas for `just update`.
# Usage: alpine.sh <site-host> <remote-src> <staging>
set -e

host="$1"
src="$2"
staging="$3"
deploy="$staging/deploy"

. "$deploy/setup/common.sh"

# System user whose uid (1001) matches the container's --user for the
# mounted config/data volumes.
if ! id -u agent >/dev/null 2>&1; then
	adduser -D -u 1001 agent
	echo "[alpine] created user agent (uid 1001)"
fi

apk update
apk add docker caddy doas
rc-update add cgroups default
rc-service cgroups start || true
rc-update add docker default
rc-service docker start || true

# Drop the legacy podman-based OpenRC service: the container is now managed
# directly by docker via --restart unless-stopped.
if [ -x /etc/init.d/jobstack ]; then
	rc-service jobstack stop >/dev/null 2>&1 || true
	rc-update del jobstack >/dev/null 2>&1 || true
	rm -f /etc/init.d/jobstack /etc/conf.d/jobstack
	echo "[alpine] removed legacy jobstack OpenRC service"
fi
if command -v podman >/dev/null 2>&1 &&
	podman ps -a --filter name=jobstack --format '{{.Names}}' 2>/dev/null |
	grep -qx jobstack; then
	podman rm -f jobstack >/dev/null 2>&1 || true
fi

# Passwordless escalation for `just update`, scoped to the maintenance
# commands it runs. Keep any existing doas configuration; drop the legacy
# podman and rc-service scopes.
if [ ! -f /etc/doas.d/doas.conf ]; then
	mkdir -p /etc/doas.d
	echo "permit persist :wheel" >/etc/doas.d/doas.conf
fi
sed -i -E '/cmd (podman|rc-service)( |$)/d' /etc/doas.d/doas.conf
for cmd in tar cp chown chmod mkdir tee docker apk; do
	if ! grep -q "cmd ${cmd}$" /etc/doas.d/doas.conf; then
		echo "permit nopass :wheel cmd ${cmd}" >>/etc/doas.d/doas.conf
	fi
done
chmod 0644 /etc/doas.d/doas.conf

# Keep a fresh copy of deploy/ and scripts/ on the host for maintenance.
mkdir -p "$src"
cp -a "$deploy" "$src/"
if [ -d "$staging/scripts" ]; then
	cp -a "$staging/scripts" "$src/"
fi
chown -R agent:agent "$src"

# Download AI models for llama.cpp and System 1
if [ -f "$src/scripts/get-models.sh" ]; then
	su -s /bin/sh agent -c "$src/scripts/get-models.sh" || true
fi

install_caddyfile "$host" "$deploy/caddy/Caddyfile.jobstack"
rc-update add caddy default
rc-service caddy restart

rm -rf "$staging"
echo "[alpine] setup complete"
