"""Script to remove map-urlpath for Jobstack from lighttpd configuration on HTPC."""

from __future__ import annotations

import re
import subprocess
import sys
from pathlib import Path


def main() -> None:
    routes_file = Path("/etc/lighttpd/routes.conf")
    if not routes_file.exists():
        sys.exit("Error: routes.conf not found.")

    content = routes_file.read_text("utf-8")

    # Target specific block structure first
    target = """# 3. Jobstack (/jobstack/)
$HTTP["url"] =~ "^/jobstack($|/)" {
  proxy.header = (
    "map-urlpath" => (
      "/jobstack/" => "/"
    ),
    "upgrade" => "enable"
  )
  proxy.server = ("" => (("host" => "127.0.0.1", "port" => 8000)))
}"""

    replacement = """# 3. Jobstack (/jobstack/)
$HTTP["url"] =~ "^/jobstack($|/)" {
  proxy.header = (
    "upgrade" => "enable"
  )
  proxy.server = ("" => (("host" => "127.0.0.1", "port" => 8000)))
}"""

    if target in content:
        routes_file.write_text(content.replace(target, replacement), "utf-8")
        print("Successfully removed map-urlpath via direct replace.")
    else:
        # Regex fallback to remove map-urlpath block inside proxy.header
        new_content, count = re.subn(
            r'("map-urlpath"\s*=>\s*\(\s*"/jobstack/"\s*=>\s*"/"\s*\),\s*)',
            "",
            content,
        )
        if count > 0:
            routes_file.write_text(new_content, "utf-8")
            print(f"Successfully removed {count} occurrences of map-urlpath via regex.")
        else:
            print("map-urlpath not found or already removed.")
            sys.exit(0)

    print("Restarting lighttpd...")
    subprocess.run(["systemctl", "restart", "lighttpd"], check=True)
    print("lighttpd restarted successfully.")


if __name__ == "__main__":
    main()
