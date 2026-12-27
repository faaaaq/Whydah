"""Sets the qBittorrent WebUI password (PBKDF2-SHA512, 100k iterations).

Run inside the torrent container:
    python3 set-qbt-password.py <password>

The linuxserver/qbittorrentofficial image generates a random temporary password
when none is configured; this makes the credential stable and known to Whydah.
"""
import base64
import configparser
import glob
import hashlib
import io
import os
import sys
from pathlib import Path

PREFIX = "WebUI" + "\\"
USERNAME_KEY = PREFIX + "Username"
PASSWORD_KEY = PREFIX + "Password_PBKDF2"
LOCALAUTH_KEY = PREFIX + "LocalHostAuth"


def main() -> int:
    if len(sys.argv) < 2 or len(sys.argv[1]) < 8:
        print("usage: set-qbt-password.py <password (min 8 chars)>")
        return 2
    files = glob.glob("/config/qBittorrent/qBittorrent.conf") or glob.glob("/config/qBittorrent/*/qBittorrent.conf")
    if not files:
        print("qBittorrent.conf not found")
        return 1
    path = files[0]
    salt = os.urandom(16)
    key = hashlib.pbkdf2_hmac("sha512", sys.argv[1].encode(), salt, 100000)
    value = "@ByteArray(" + base64.b64encode(salt + key).decode() + ")"

    parser = configparser.ConfigParser()
    parser.optionxform = str
    parser.read(path)
    if not parser.has_section("Preferences"):
        parser.add_section("Preferences")
    parser.set("Preferences", USERNAME_KEY, "admin")
    parser.set("Preferences", PASSWORD_KEY, value)
    parser.set("Preferences", LOCALAUTH_KEY, "false")
    out = io.StringIO()
    parser.write(out)
    Path(path).write_text(out.getvalue(), encoding="utf-8")
    print("password set in", path)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
