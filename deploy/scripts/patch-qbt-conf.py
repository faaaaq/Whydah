"""Writes WebUI\\Username / WebUI\\Password_PBKDF2 into a qBittorrent.conf copy.

Run on the host while the torrent container is stopped:
    python3 patch-qbt-conf.py /tmp/qbt.conf '<@ByteArray(...) hash>'
"""
import sys
from pathlib import Path

USER_KEY = "WebUI" + "\\" + "Username"
PASS_KEY = "WebUI" + "\\" + "Password_PBKDF2"


def main() -> int:
    if len(sys.argv) < 3:
        print("usage: patch-qbt-conf.py <conf> <hash>")
        return 2
    path, hash_value = sys.argv[1], sys.argv[2]
    lines = Path(path).read_text(encoding="utf-8").splitlines()
    out, in_prefs = [], False
    for line in lines:
        if line.strip() == "[Preferences]":
            in_prefs = True
            out.append(line)
            continue
        if line.startswith("[") and line.strip() != "[Preferences]":
            in_prefs = False
        if in_prefs and (line.startswith(USER_KEY) or line.startswith(PASS_KEY)):
            continue
        out.append(line)
    if "[Preferences]" not in out:
        out += ["", "[Preferences]"]
    idx = out.index("[Preferences]")
    out[idx + 1:idx + 1] = [USER_KEY + "=admin", PASS_KEY + "=" + hash_value]
    Path(path).write_text("\n".join(out) + "\n", encoding="utf-8")
    print([line for line in out if line.startswith("WebUI")][:2])
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
