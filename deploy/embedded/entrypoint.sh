#!/bin/sh
# Drop root to PUID:PGID (LinuxServer-style) before starting the application.
# Used by the app-only images (base target + modular image), which have no root
# supervisor. The full image starts the supervisor as root instead; it spawns
# the app as PUID:PGID itself.
set -eu

PUID="${PUID:-1000}"
PGID="${PGID:-1000}"

case "$PUID" in
  ''|*[!0-9]*) echo "whydah: PUID must be numeric (got '$PUID')" >&2; exit 64 ;;
esac
case "$PGID" in
  ''|*[!0-9]*) echo "whydah: PGID must be numeric (got '$PGID')" >&2; exit 64 ;;
esac
if [ "$PUID" -lt 1 ] || [ "$PUID" -gt 65535 ] || [ "$PGID" -lt 1 ] || [ "$PGID" -gt 65535 ]; then
  echo "whydah: PUID/PGID must be between 1 and 65535 (got $PUID:$PGID)" >&2
  exit 64
fi

# Match the full image: new files 664, new directories 775.
umask 002

if [ "$(id -u)" = "0" ]; then
  # App-owned config state only. /storage is only touched for missing standard
  # roots; an existing library is never re-chowned or chmodded.
  for path in /config /config/whydah.db /config/whydah.db-* /config/secret.key /config/backups /config/artwork /config/.cache; do
    [ -e "$path" ] || continue
    chown -R "$PUID:$PGID" "$path" 2>/dev/null || true
  done
  [ -d /config ] && chmod 0775 /config 2>/dev/null || true
  for dir in /storage /storage/Movies /storage/TV /storage/Anime /storage/downloads; do
    [ -d "$dir" ] && continue
    mkdir -p "$dir" 2>/dev/null || continue
    chown "$PUID:$PGID" "$dir" 2>/dev/null || true
    chmod 0775 "$dir" 2>/dev/null || true
  done
  exec setpriv --reuid="$PUID" --regid="$PGID" --clear-groups --no-new-privs "$@"
fi

exec "$@"
