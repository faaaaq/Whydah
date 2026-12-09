"""Prints qBittorrent's WebUI\\Password_PBKDF2 value for a password.

    python3 hash-qbt-password.py <password>

Paste the output into the torrent container's qBittorrent.conf while the
container is stopped (qBittorrent overwrites the file on exit otherwise):
    WebUI\\Password_PBKDF2 = @ByteArray(...)
"""
import base64
import hashlib
import os
import sys


def main() -> int:
    if len(sys.argv) < 2:
        print("usage: hash-qbt-password.py <password>")
        return 2
    salt = os.urandom(16)
    key = hashlib.pbkdf2_hmac("sha512", sys.argv[1].encode(), salt, 100_000)
    print("@ByteArray(" + base64.b64encode(salt + key).decode() + ")")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
