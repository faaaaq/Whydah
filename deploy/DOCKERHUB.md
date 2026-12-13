# Publishing Whydah images

Images are built from `deploy/Dockerfile`. Two public images are published under `faaaaq` (1.2.11 is currently `linux/amd64`):

| Target | Tag pattern | Contents |
| --- | --- | --- |
| `full` (default) | `faaaaq/whydah:1.2.11`, `:1.2`, `:1`, `:latest` | App + qBittorrent + SABnzbd + WireGuard + ffmpeg/mkvtoolnix |
| `base` | `faaaaq/whydah-base:1.2.11`, `:1.2`, `:1`, `:latest` | App + ffmpeg/mkvtoolnix only; bring your own download clients |

`WHYDAH_MODULES=all` is baked into the full image; the base image defaults to `base`, where anime
and playback tracking are opt-in. Both read the same configuration; see `DEPLOY.md`.

## Current published state

- Public repos: `faaaaq/whydah` (full) and `faaaaq/whydah-base` (base), tags `1.2.11`, `1.2`, `1`, `latest`.
- `LICENSE` is MIT; OCI labels include source and licenses.
- Packed sizes: roughly **265 MB (full)** and **224 MB (base)** compressed.
- Media tooling uses a pinned static FFmpeg 8.1.4 shared build with VAAPI, QSV, NVENC and CUDA support.
  Intel/QSV VAAPI drivers ship in the image; AMD Mesa VAAPI is opt-in with
  `--build-arg WHYDAH_AMD_VAAPI=1`; NVIDIA uses the host container toolkit. See `HW_TRANSCODING.md` for device passthrough and the AMD build flag.
- Only `linux/amd64` is verified. Do not publish `linux/arm64` until qBittorrent, SABnzbd and the
  native modules (`argon2`, `sharp`) have been smoke-tested there.

## Release checklist

1. Bump the version in the root and workspace `package.json` files.
2. Commit, then tag `vX.Y.Z` and push the tag. `.github/workflows/release.yml` builds and pushes
   both targets (requires the `DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` repository secrets).
3. Pull the exact version tag into a clean config volume, create the admin account, and check
   `/api/v1/system/version`.
4. Only after that, leave the moving `X.Y` and `latest` tags in place.

## Manual build and push

```bash
# Full image, multi-arch (omit arm64 until it has been tested)
docker buildx build \
  --platform linux/amd64 \
  --target full \
  --build-arg WHYDAH_VERSION=1.2.11 \
  -f deploy/Dockerfile \
  -t faaaaq/whydah:1.2.11 \
  -t faaaaq/whydah:1.2 \
  -t faaaaq/whydah:1 \
  -t faaaaq/whydah:latest \
  --push .

# Base image
docker buildx build \
  --platform linux/amd64 \
  --target base \
  --build-arg WHYDAH_VERSION=1.2.11 \
  -f deploy/Dockerfile \
  -t faaaaq/whydah-base:1.2.11 \
  -t faaaaq/whydah-base:1.2 \
  -t faaaaq/whydah-base:1 \
  -t faaaaq/whydah-base:latest \
  --push .
```

`WHYDAH_VERSION` is exposed at `GET /api/v1/system/version` and in the OCI version label.

## Smoke test after publishing

1. Pull the exact version tag, not `latest`.
2. Run with a fresh `/config` volume and confirm first-run setup, a SQLite migration run, and
   `/api/v1/health`.
3. Confirm the base target drops from root to PUID/PGID (default 1000), and that the full target's
   supervisor brings up qBittorrent/SABnzbd/WireGuard with the app as PUID:PGID.
4. Check `/api/v1/system/version` reports the tag you published.
5. Push the same digest to the moving tags (`1.2`, `latest`) only after the smoke test passes.

## ARM64 enablement (when tested)

Before enabling multi-arch builds (omit arm64 until tested):

1. Run on ARM64 hardware and verify native modules work:
   - `sharp` image processing (posters, thumbnails)
   - `argon2` password hashing
   - qBittorrent and SABnzbd native binaries

2. Test hardware transcoding paths (VAAPI/QSV/NVENC/CUDA - only one can work per build):
   - ARM64 typically uses VAAPI via Mesa drivers

3. Verify release acquisition works:
   - Torznab/Nyaa search and download
   - Import with hardlinks and metadata

4. Update CI workflow to build and push both `linux/amd64` and `linux/arm64`:
   ```bash
   docker buildx build --platform linux/amd64,linux/arm64 --target full ...
   ```

## Minimal run

```bash
docker run -d --name whydah \
  -p 8787:8787 -p 58891:6881 -p 58891:6881/udp \
  -e WHYDAH_SECRET_KEY="$(openssl rand -base64 32)" \
  -e PUID=1000 -e PGID=1000 \
  -v /path/to/config:/config \
  -v /path/to/storage:/storage \
  faaaaq/whydah:1.2.11
```

For a reverse proxy, attach the container to the proxy network and do not publish `8787`:

```yaml
services:
  whydah:
    image: faaaaq/whydah:1.2.11
    container_name: whydah
    restart: unless-stopped
    cap_add: [NET_ADMIN]
    devices: ["/dev/net/tun:/dev/net/tun"]
    ports:
      - "58891:6881"
      - "58891:6881/udp"
    networks: [default, npm]
    environment:
      WHYDAH_SECRET_KEY: ${WHYDAH_SECRET_KEY:?set WHYDAH_SECRET_KEY}
      WHYDAH_TMDB_KEY: ${WHYDAH_TMDB_KEY:-}
      WHYDAH_MODULES: all
      PUID: ${PUID:-1000}
      PGID: ${PGID:-1000}
      TZ: ${TZ:-UTC}
    volumes:
      - ./data/config:/config
      - /path/to/storage:/storage
networks:
  npm:
    external: true
```

The proxy target is `http://whydah:8787`.

Permissions: the app runs as `PUID:PGID`; embedded qBittorrent/SABnzbd use internal uids
59991/59992 with `PGID` as their group. Library folders need read + traverse, and imports need
write + traverse (in-place metadata edits need file write). New files are `664`/`775`. The container
creates missing standard roots, but never re-chowns an existing library. See README → Permissions
and **Settings → Storage → Permissions (PUID/PGID)** in the app.
