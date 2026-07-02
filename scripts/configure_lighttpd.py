"""Configuration script to safely update lighttpd redirect settings on HTPC."""

from __future__ import annotations

import subprocess
import sys
from pathlib import Path


def main() -> None:
    routes_file = Path("/etc/lighttpd/routes.conf")
    if not routes_file.exists():
        sys.exit("Error: routes.conf not found.")

    content = routes_file.read_text("utf-8")
    if '"^/jobstack$"' in content:
        print("Redirect already exists, skipping.")
        sys.exit(0)

    target = '"^/roms/.*" => "http://server.local:8080/"'
    replacement = target + ',\n  "^/jobstack$" => "/jobstack/"'
    if target not in content:
        sys.exit("Error: target roms redirect line not found.")

    routes_file.write_text(content.replace(target, replacement), "utf-8")
    print("Successfully added redirect rule. Restarting lighttpd...")
    subprocess.run(["systemctl", "restart", "lighttpd"], check=True)
    print("lighttpd restarted successfully.")


if __name__ == "__main__":
    main()
