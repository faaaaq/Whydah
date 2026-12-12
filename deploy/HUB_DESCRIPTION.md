# Whydah

A single-container, self-hosted media library and acquisition platform. It combines the roles of
Sonarr, Radarr, Prowlarr, Autobrr and a download client into one web application with SQLite.

## Images

- `faaaaq/whydah:1.2.11` — full: app, qBittorrent, SABnzbd, WireGuard, ffmpeg/ffprobe and mkvtoolnix.
  FFmpeg includes VAAPI, QSV, NVENC and CUDA; Intel/QSV drivers are bundled.
- `faaaaq/whydah-base:1.2.11` — app only; connect existing download clients. No TUN or `NET_ADMIN` required.

Tags: `1.2.11`, `1.2`, `latest`. The current images are `linux/amd64`.

## Quick start

```bash
mkdir -p ./whydah/config
docker run -d --name whydah \
  -p 8787:8787 -p 58891:6881 -p 58891:6881/udp \
  -e WHYDAH_SECRET_KEY="$(openssl rand -base64 32)" \
  -e TZ=America/New_York \
  -e PUID=1000 \
  -e PGID=1000 \
  -v ./whydah/config:/config \
  -v /path/to/media:/storage \
  faaaaq/whydah:1.2.11
```

`PUID`/`PGID` set the app user/group (default `1000:1000`). The full image's qBittorrent/SABnzbd
keep internal uids 59991/59992 for VPN scoping but share `PGID` as their group. See README →
**Permissions** for the exact read/write/traverse requirements and `chmod` examples; the running app
also reports them under **Settings → Storage → Permissions (PUID/PGID)**.

Open `http://host:8787`, create the admin account, and choose the feature modules for this instance
(Anime and Playback tracking are offered during setup). On first boot Whydah seeds qBittorrent/SABnzbd
clients and `/storage/{Movies,TV,Anime}` roots.

For a reverse proxy, attach the container to the proxy network instead of publishing `8787`, forward
to `whydah:8787`, and set `WHYDAH_SECURE_COOKIES=1`. Only the torrent peer port should be public.

## Features

- Movies, TV and anime libraries with metadata, posters, collections and a calendar
- Native Nyaa and IPTorrents indexers, Torznab proxy, RSS/IRC announcement engine
- Quality profiles, release preferences, custom formats, renames and hardlink imports
- qBittorrent, Transmission, SABnzbd and NZBGet adapters, seeding rules and storage forecasting
- Auto-unpacking, MKV title cleanup, artwork overrides, collections and recommendations
- Requests, user accounts, invites, Discord notifications and watch statistics
- Optional first-party modules for anime, playback tracking, embedded engines and VPN
- Hardware transcoding ready: Intel/QSV drivers included; AMD Mesa via build flag; NVIDIA via container toolkit
- Argon2id auth, CSRF protection, encrypted credentials and a verified VPN killswitch

Source and documentation: https://github.com/faaaaq/Whydah
