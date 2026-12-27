"""Removes the qBittorrent WebUI credentials so the container issues a fresh
temporary password on next start (used to recover from a bad manual hash)."""
import configparser
import glob
import io
from pathlib import Path

PREFIX = "WebUI" + "\\"
KEYS = (PREFIX + "Username", PREFIX + "Password_PBKDF2")


def main() -> int:
    files = glob.glob("/config/qBittorrent/qBittorrent.conf") or glob.glob(
        "/config/qBittorrent/*/qBittorrent.conf"
    )
    if not files:
        print("qBittorrent.conf not found")
        return 1
    path = files[0]
    parser = configparser.ConfigParser()
    parser.optionxform = str
    parser.read(path)
    if parser.has_section("Preferences"):
        for key in KEYS:
            if parser.has_option("Preferences", key):
                parser.remove_option("Preferences", key)
    out = io.StringIO()
    parser.write(out)
    Path(path).write_text(out.getvalue(), encoding="utf-8")
    print("cleared", path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
