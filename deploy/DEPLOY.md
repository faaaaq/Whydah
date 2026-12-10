# Deploying Whydah

**One container, two image profiles.** The `full` image contains the web app, the job engine, the
announcement engine, qBittorrent-nox, SABnzbd and WireGuard. The `base` image contains only the app:
libraries, metadata, indexers, search, announcements, imports, and connections to existing download
clients. SQLite lives in the config volume. The UI/API listens on `8787` inside the container; the
default single-container compose joins the external `npm` network for a reverse proxy
(`http://whydah:8787`) and publishes only `6881` for torrent peers. Uncomment the `8787` mapping if
you want direct host/LAN access. Engine web UIs are loopback-only.

A modular stack (`docker-compose.modular.yml` + `Dockerfile.modular`) remains for PostgreSQL and
per-engine network namespaces; it is not used by default.

## Base or full

```bash
# Full: embedded qBittorrent, SABnzbd and WireGuard
docker compose -f docker-compose.yml up -d --build

# Base: bring your own qBittorrent/SABnzbd (no TUN, NET_ADMIN or peer port)
docker compose -f docker-compose.base.yml up -d --build
```

Both use the same `deploy/.env`. `WHYDAH_MODULES` controls the optional first-party feature packs:
`base` keeps non-core modules opt-in, `all` enables every available module, and a comma list such as
`core,anime` is an explicit allowlist. Feature modules (Anime, Playback tracking) are offered during
the first-run setup and can also be toggled under **Settings → Modules**; the change takes effect
after restarting the container. Deployment modules (embedded
engines and VPN) only exist in the full image and require its container permissions.

## One-time setup

```bash
# On the Docker host
cd ~/whydah
cp deploy/.env.example deploy/.env
# Edit deploy/.env:
#   WHYDAH_SECRET_KEY=$(openssl rand -base64 32)
#   WHYDAH_TMDB_KEY=<v4 read token or v3 key>
#   STORAGE_PATH=/srv/media
#   WHYDAH_CONFIG_DIR=/opt/whydah/data/config
#   WHYDAH_MODULES=all          # or base / core,anime

cd deploy
docker compose --env-file .env up -d --build
```

Open `https://whydah.example.com` (reverse proxy → `http://whydah:8787`) and create the admin account.
For direct access, uncomment the `8787` port mapping and use `http://your-host:8787`.

First boot seeds:

- **full only:** download clients `qBittorrent` (`http://127.0.0.1:8080`) and `SABnzbd`
  (`http://127.0.0.1:8081`) with the SABnzbd API key generated in `/config/sab-api-key`;
- the **Nyaa** indexer (TV, plus anime when that module is enabled), the **Nyaa anime feed** RSS
  source when anime is enabled, and the **IPTorrents IRC** source (no account needed for that
  channel);
- root folders `/storage/Movies` and `/storage/TV`, plus `/storage/Anime` when the anime module is
  enabled (naming preset: Plex).

Add the IPTorrents *indexer* with your account credentials when you want to grab from it.

### OIDC single sign-on

Set `WHYDAH_OIDC_ISSUER`, `WHYDAH_OIDC_CLIENT_ID` and `WHYDAH_OIDC_CLIENT_SECRET` to enable a
**Sign in with single sign-on** button on the login page. The callback is
`/api/v1/auth/oidc/callback` (override with `WHYDAH_OIDC_REDIRECT_URL`). New accounts default to
the `user` role; set `WHYDAH_OIDC_ADMIN_GROUP` to map an IdP group to `admin`. Existing local login
continues to work. OIDC identities are stored separately from local users, so an account created
through SSO cannot be used to bypass the IdP with a local password.

## Importing an existing library

Settings → Media Management → **Scan & import** on each root folder. This is metadata-first: folders
become library items (TMDB lookups are cached) and filenames are matched to episodes; no FFprobe
runs. Progress is visible under Jobs.

`WHYDAH_AUTO_IMPORT=1` in `.env` queues the same import automatically on first boot.

New titles found by a scan are **unmonitored by default**, except series that are still airing
(TMDB "Returning Series"/TVDB "Continuing", or a future episode). This avoids hunting upgrades for
media you already have while still watching for new episodes. Change the policy under
**Settings → Media Management → Import monitoring**; the same panel can re-apply it to the existing
library (applies to all items, files untouched) after a confirmation.

## Storage layout

```
${STORAGE_PATH}/            mounted at /storage inside the container
├── Movies/
├── TV/
├── Anime/
└── downloads/
    ├── incomplete/         qBittorrent temp + SABnzbd incomplete
    └── complete/           SABnzbd complete
```

Media and downloads share one bind mount so imports **hardlink** instead of copying. Keep them on
the same filesystem (the mergerfs pool here) for that to hold. For NFS, SMB, mergerfs, symlinks and
offline-mount handling, see [NETWORK_STORAGE.md](../docs/NETWORK_STORAGE.md). Keep `/config` on
local disk; SQLite locking is unreliable on network shares.

## UID/GID (PUID/PGID)

The app runs as **`PUID:PGID`** (default `1000:1000`). In the full image qBittorrent (uid `59991`)
and SABnzbd (uid `59992`) keep separate high uids so the four VPN scopes can target them
independently, but both use **`PGID`** as their group. This keeps downloads group-writable and lets
imports hardlink across owners.

- Set `PUID`/`PGID` to the owner/group of your media and config directories. Common values such as
  `99`, `100`, `1000`, `1001`, `1002` and `1026` are all available.
- `PUID` **59991** and **59992** are reserved for the embedded engines; the supervisor refuses them.
- The container chowns app-owned `/config` state and creates `/storage/downloads` plus the three
  standard roots (`Movies`, `TV`, `Anime`) **if they are missing**, owned by `PUID:PGID`. Existing
  library folders are never re-chowned or chmodded — media ownership stays yours.
- In the base image the entrypoint drops root to `PUID:PGID`; it never runs the app as root.
- New files are `664` and new directories `775` (umask `002`), so `PGID` should be a group your host
  user and other media apps share. Files written by qBittorrent/SABnzbd keep internal uid
  59991/59992 and group `PGID`.

**What the app needs:** read + traverse on library folders and files; **write + traverse** on a
library folder to import, rename or delete inside it; write on a file for in-place metadata edits.
`600` files are unreadable to a different `PUID`, and `755` folders block imports for a non-owner.
If the media is already group-writable, setting `PUID` to a different user only requires
`PGID` to match:

```bash
find /path/to/media -type d -exec chmod g+rwx {} +
find /path/to/media -type f -exec chmod g+rw {} +
```

Verify at any time under **Settings → Storage → Permissions (PUID/PGID)** — it shows the running
uid/gid and read/write/traverse for every root — or with
`docker exec -u PUID:PGID whydah sh -c 'touch /storage/Movies/.perm-test && rm /storage/Movies/.perm-test'`
(substitute your ids). The full matrix and chown examples are in the README → Permissions.

```yaml
environment:
  PUID: 1000
  PGID: 1000
```

## Operations

```bash
cd ~/whydah/deploy
docker compose ps                    # one container, health status
docker compose logs -f whydah        # supervisor + engines + app
docker exec whydah node server/index.js reset-password admin <new-password>
docker compose up -d --build         # upgrade
```

Back up the config directory (SQLite DB, secrets, engine configs):

```bash
docker compose stop
tar -czf ~/whydah-backup-$(date +%F).tgz -C ~/whydah/data config
docker compose start
```

Settings → System → **Back up now** also produces a consistent SQLite copy under
`/config/backups`.

### Calendar data after an upgrade

Migration `0005_movie_release_dates.sql` adds movie release windows and series air-time columns.
Existing libraries can be populated from the Jobs page by running `metadata.movie_release_dates`
and `metadata.series_air_times` once. The air-time job also runs hourly at :23 and needs no API key
(it uses TVMaze's public schedule endpoint); movie release windows come from the configured TMDB
provider. Set `WHYDAH_RELEASE_REGION` (default `US`) to change which regional release dates are
chosen.

## Engines

- **qBittorrent 4.6.3**, loopback WebUI, local auth bypassed because only the app in the same
  container can reach it. Downloads go to `/storage/downloads`; the peer port is published.
- **SABnzbd 4.2.2**, loopback, API key generated at `/config/sab-api-key`. Add Usenet servers via
  the Whydah Usenet page or SABnzbd's own config file.

### Hardware-accelerated transcoding

The image ships FFmpeg with VAAPI, QSV, NVENC and CUDA support. Pass `/dev/dri` for Intel/AMD or use
the NVIDIA Container Toolkit, and verify with `vainfo` / `ffmpeg -hwaccels`. AMD VAAPI requires
building with `--build-arg WHYDAH_AMD_VAAPI=1`. Full details and compose examples:
[HW_TRANSCODING.md](HW_TRANSCODING.md).

### External download clients

The base image does not run engines. Add an existing qBittorrent, Transmission, SABnzbd or NZBGet under **Settings →
Download Clients**; Whydah talks to it over its HTTP API. Two settings make a remote client work:

- **Save path on the client** — the folder the client writes to (for example `/downloads` or
  `D:\Downloads`). Leave it blank to use the client's own default.
- **Client path → Local path** — maps the path the client reports to where that storage is mounted
  inside Whydah. Example: client `/downloads` → local `/storage/downloads`. Set both or neither.

Whydah translates the client's reported content path before unpacking/importing, so the download
folder can live on another host as long as it is mounted into the Whydah container at a known path.
Use the local path picker to browse the container filesystem. The **Detect paths** button
reads the client's default save path and pre-fills both path fields (local defaults to
`/storage/downloads`); it works before or after saving. qBittorrent categories are created
automatically on save/test if they do not exist. Hardlinks still require the download and library
folders to be on the same filesystem; otherwise imports copy or move.

## VPN

Whydah runs WireGuard **inside its own container**; there is no sidecar. The container starts a
root supervisor that creates `wg0`, policy-routes selected uids through it, and installs an
iptables killswitch. The app, qBittorrent and SABnzbd still run unprivileged (uid PUID plus
59991/59992), and the only added capabilities are `NET_ADMIN` plus `/dev/net/tun` (already in
`docker-compose.yml`).

### Configure it

1. Get a WireGuard configuration from your provider (for Mullvad: **Account → WireGuard
   configuration**, choose a server and download `.conf`).
2. In Whydah open **Settings → VPN**.
3. Keep **Provider = Built-in WireGuard (single container)**.
4. Choose what to protect:
   - **Torrents (qBittorrent)** — uid 59991 only.
   - **Usenet (SABnzbd)** — uid 59992 only.
   - **Torrents + Usenet** — both download engines.
   - **Everything (app + downloads)** — also routes Whydah's metadata/indexer calls (uid PUID; default 1000).
     Inbound web access stays on the LAN in every mode; a dedicated app chain allows the UI's
     replies from port 8787.
5. Paste the whole config (`[Interface]` + `[Peer]`), then **Save & connect**.
6. Check **Status**: it should read *Protected (verified)*, show the exit IP, and the killswitch
   badge. **Verify exit IP** re-runs the check. `docker logs whydah | grep '\[vpn\]'` shows
   `tunnel up` with the resolved endpoint and scoped uids.

Example shape:

```ini
[Interface]
PrivateKey = ...
Address = 10.64.0.2/32
DNS = 10.64.0.1

[Peer]
PublicKey = ...
Endpoint = us-nyc-wg-101.example.net:51820
AllowedIPs = 0.0.0.0/0
```

The config is encrypted with `WHYDAH_SECRET_KEY` and stored in SQLite. The supervisor also saves it
under `/config/vpn/wg0.conf` (mode 600) so the tunnel is restored after a reboot. The config's `DNS`
is applied after the tunnel is up, and host routes send those resolver IPs through `wg0`, so all
container lookups use the provider's resolver (in download-only scopes only DNS — not the app's
other traffic — takes the tunnel). The original resolver is restored before a reconnect so a hostname
endpoint can be resolved. If your provider does not supply a resolver, use a public one.

### Killswitch behavior

qBittorrent and SABnzbd use a strict chain: the configured WireGuard endpoint (the encrypted outer
packets inherit the originating uid, so without this exception the tunnel would drop its own
traffic), loopback, `wg0`, and nothing else. In **Everything** mode the app gets a second chain that
additionally allows TCP replies from its web port 8787, with an `ip rule` sending those replies via
the main table; without that, routing the app would send the UI's own responses into the tunnel and
make Whydah unreachable from the LAN. IPv6 is blocked for scoped uids.
`docker exec whydah iptables -vnL WHYDAH_VPN_KS` and `iptables -vnL WHYDAH_VPN_APP` show the live
rules and counters.

On a fresh install with no saved WireGuard config the killswitch is not armed, so qBittorrent keeps
normal networking. The first successful **Save & connect** writes the config and arms it; from then
on the behavior is fail-closed across disconnects and restarts. If you need to pause VPN use,
disconnect in the UI and expect the torrent client to stay offline until you reconnect.

**Peer port:** the published `58891→6881` port is not reachable through the tunnel unless your
provider gives you a forwarded port. Configure that port in qBittorrent (or the provider's
forwarding UI) for inbound peers; outbound downloads work without it.

The modular stack's gluetun-style sidecar deployment remains available if you need a separate
network namespace per engine (`docker-compose.modular.yml`).

## Migrating from the modular deployment

The modular stack kept its data in PostgreSQL. On switching:

1. Export any filters/settings you care about via the API or the UI.
2. Stop the modular containers (`docker rm -f whydah whydah-worker whydah-db whydah-torrent whydah-usenet`).
   Named volumes are preserved for rollback.
3. Start the single container with the same `.env` values for the secret and TMDB key.
4. Recreate filters, then run **Scan & import** for each root (or `library-sync` jobs). Library
   metadata is rebuilt from disk; watch history is not migrated.
