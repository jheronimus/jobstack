# shellcheck shell=sh
# Shared helpers for the setup scripts (sourced by alpine.sh / debian.sh).

# Install the jobstack site into /etc/caddy/Caddyfile without clobbering an
# existing config that hosts other services. $1 = site host, $2 = template.
install_caddyfile() {
	host="$1"
	template="$2"
	caddyfile=/etc/caddy/Caddyfile
	if [ -f "$caddyfile" ] && grep -q "jobstack" "$caddyfile"; then
		echo "[caddy] jobstack already configured in $caddyfile; leaving untouched"
		return 0
	fi
	if [ -f "$caddyfile" ] && grep -Eq "^http://${host}[[:space:]]" "$caddyfile"; then
		echo "[caddy] ERROR: site http://${host} already exists in $caddyfile"
		echo "        without a jobstack block. Add this handle to it manually,"
		echo "        then reload caddy:"
		echo "        handle /jobstack* { reverse_proxy 127.0.0.1:8000 }"
		exit 1
	fi
	if [ -f "$caddyfile" ]; then
		sed "s/__HOST__/${host}/g" "$template" >>"$caddyfile"
		echo "[caddy] appended jobstack site block to $caddyfile"
	else
		sed "s/__HOST__/${host}/g" "$template" >"$caddyfile"
		echo "[caddy] created $caddyfile for http://${host}"
	fi
}
