# Network storage and mounted media

Whydah treats every root folder as a normal mounted filesystem. It does not create SMB/NFS mounts or
store their credentials; mount the share on the host (or as a Docker volume) and point a root folder
at the path inside the container.

## Keep `/config` local

The database, WAL files, secret key and backups must stay on **local disk**. SQLite locking and WAL
are unreliable on SMB/NFS and can corrupt the database if the share drops mid-write. Only `/storage`
belongs on the network share.

## NFS example

```yaml
services:
  whydah:
    volumes:
      - ./data/config:/config          # local disk
      - /mnt/nas/media:/storage        # NFS mount on the host
```

On the host:

```bash
sudo mount -t nfs 10.0.0.10:/volume1/media /mnt/nas/media
```

Use the same export for downloads and the library if you want hardlinks. Ensure the export is
mounted with permissions that allow `PUID:PGID` to write (avoid `all_squash` unless the anonymous
user maps to that uid/gid).

## SMB/CIFS example

```bash
sudo mount -t cifs //nas/media /mnt/nas/media \
  -o credentials=/etc/whydah-smb.creds,uid=1000,gid=1000,file_mode=0664,dir_mode=0775
```

Then mount `/mnt/nas/media` into the container at `/storage`. CIFS hardlink support depends on the
server; Whydah probes it and falls back to copying when unavailable.

## mergerfs

mergerfs pools work normally. Keep downloads and the library inside the same pool so imports can
hardlink. Set `PUID`/`PGID` to the pool owner, and ensure the pool branches are writable by that
user/group.

## Hardlinks, copies and space

- Imports hardlink when the download and library are on the same filesystem.
- If hardlinks fail (`EXDEV`, `EPERM`, `EACCES`, `ENOTSUP`, or an SMB server that does not support
  them), Whydah copies. The original download stays for seeding, so plan for roughly double space
  until seeding/cleanup removes it.
- Saving a root folder probes hardlink, rename and symlink support and warns if imports will copy.

## Permissions

Set `PUID`/`PGID` to the owner/group of the media and config directories. The full image keeps
qBittorrent and SABnzbd on separate uids for VPN scoping but gives them `PGID` as their group, so
downloads stay group-writable and imports can hardlink across owners.

**Settings → Storage → Permissions** shows the actual uid/gid and read/write/traverse access for each
root. The container never recursively chowns `/storage`.

## Symlinks

Enable **Settings → Media Management → Library scanning → Follow symlinked files and folders** for
symlink-heavy NAS layouts. It applies to both initial library imports and scheduled scans. Leave it
off if your share contains symlink loops or duplicate links.

## Offline mounts and retries

- A scheduled **Check storage roots** job runs every 15 minutes and records an activity entry when a
  root goes offline or comes back.
- **Settings → System → Health** reports unavailable roots and low free space.
- Scans and imports treat `ESTALE`, `EIO`, timeouts and connection errors as transient, so the job
  engine retries with backoff instead of marking files missing or failing permanently.
- Failed partial copies use `.part` files and are removed before a retry.

## External download clients

If qBittorrent/SABnzbd run in another container or host, set **Client path → Local path** on the
download client so Whydah translates the client's reported path to the mounted path it can see. The
same filesystem must be mounted at both paths for hardlinks.

## Troubleshooting

| Symptom | Check |
| --- | --- |
| “Permission denied” on import | `PUID`/`PGID`, mount `uid=`, `gid=`, `file_mode`, `dir_mode` |
| Imports are slow and use double space | Hardlinks unavailable; save the root folder to see the probe result |
| Library suddenly shows everything missing | Root mount dropped; check Health and the storage job activity, then re-run reconciliation |
| Symlinked files ignored | Enable follow-symlinks, or replace links with real paths |
| Database errors / locks | Move `/config` off the network share |

## Browser uploads through a reverse proxy

Manual imports from the browser are sent in **32 MB chunks** so they pass Cloudflare's per-request
body limit, then assembled into one staging file before the import job runs.

- Nginx Proxy Manager defaults to a **1 MB** `client_max_body_size`, which rejects almost every video.
  Add `client_max_body_size 60g;` to `/data/nginx/custom/server_proxy.conf` in the NPM container and
  reload Nginx, or set the equivalent limit in your proxy.
- Cloudflare still caps each request (100 MB on common plans); the 32 MB chunks remain below it.
- Uploads go to `/storage/downloads/.whydah-uploads/<token>` and are moved into the library by the
  import job. A failed upload is cleaned up; a completed one is deleted after import.
