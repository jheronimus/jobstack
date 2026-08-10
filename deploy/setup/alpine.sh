#!/bin/sh
# Provision jobstack on Alpine (OpenRC): podman, caddy, persistent service,
# scoped passwordless doas for `just update`.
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
apk add podman caddy doas
rc-update add cgroups default
rc-service cgroups start || true

# Persistence via OpenRC.
cp "$deploy/openrc/jobstack.initd" /etc/init.d/jobstack
chmod 0755 /etc/init.d/jobstack
cp "$deploy/openrc/jobstack.confd" /etc/conf.d/jobstack
chmod 0644 /etc/conf.d/jobstack
rc-update add jobstack default

# Passwordless escalation for `just update`, scoped to the maintenance
# commands it runs. Keep any existing doas configuration.
if [ ! -f /etc/doas.d/doas.conf ]; then
	mkdir -p /etc/doas.d
	echo "permit persist :wheel" >/etc/doas.d/doas.conf
fi
for cmd in tar cp chown chmod mkdir tee podman rc-service apk; do
	if ! grep -q "cmd ${cmd}$" /etc/doas.d/doas.conf; then
		echo "permit nopass :wheel cmd ${cmd}" >>/etc/doas.d/doas.conf
	fi
done
chmod 0644 /etc/doas.d/doas.conf

# Keep a fresh copy of deploy/ on the host for `just update`.
mkdir -p "$src"
cp -a "$deploy" "$src/"
chown -R agent:agent "$src"

install_caddyfile "$host" "$deploy/caddy/Caddyfile.jobstack"
rc-update add caddy default
rc-service caddy restart

rm -rf "$staging"
echo "[alpine] setup complete"
