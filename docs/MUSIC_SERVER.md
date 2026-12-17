# Music server module (Subsonic-compatible)

The optional `music-server` module serves a Subsonic-compatible API at **`/rest/*`** on the existing Whydah host and port. It is disabled by default, requires the `music` module, and starts no additional listener or port.

Enable it under **Settings → Modules** (or `WHYDAH_MODULES=music,music-server`), restart, then go to **Music → Server** and turn on the endpoint.

## Authentication

Every request authenticates with standard Subsonic parameters (`u` username, `p` plaintext or `enc:<hex>`, or `t`+`s` = `md5(password + salt)`), plus `v`, `c` (client name) and optional `f=json` (default is XML).

- **Named accounts** are created in **Music → Server → Add account**, linked to an existing Whydah user. Passwords are stored encrypted (`SecretBox`), never plaintext. A named account gets per-user stars, 0–5 ratings, playlists, play queue, play counts/history and now-playing. Generated passwords are 20-character Crockford Base32 and accept case/space/dash-insensitive typing; `md5(password+salt)` clients must use the displayed token exactly.
- **Shared legacy token** (music integrations `music-server-token`) works with any username and the 20-character token as password. It has no private per-user namespace: state writes fail explicitly with code 50, and starred/queue/now-playing lists come back empty.
- Role checks live inside the Subsonic protocol only: `admin_role` overrides all roles but never grants a Whydah admin session. Roles: `settings_role` (startScan), `download_role` (stream/download), `playlist_role`, `cover_art_role`, `share_role`, `scrobbling_enabled`. Named-account-only writes: star/unstar, setrating, scrobble, saveplayqueue*.
- Failed sign-ins are rate limited per IP (60/minute → code 50).
- Disabling the endpoint or the linked Whydah account (or deleting the music server account) takes effect on the next request.

## Protocol

- API version `1.16.1`; `type="Whydah"`; `openSubsonic=true`.
- JSON envelope: `{"subsonic-response": {status, version, type, serverVersion, openSubsonic, ...}}`; XML envelope: `<subsonic-response xmlns="http://subsonic.org/restapi" ...>`.
- Error codes: `0` generic/unknown action/unimplemented, `10` missing/malformed parameter, `40` wrong username or password, `50` not authorized/legacy state write/rate limit/busy (with `Retry-After: 2` for transcode saturation), `70` not found.
- IDs: artists `ar<id>`, albums `al<id>`, songs `tr<file-id>`; the music folder is `1`. `stream`, `download` and `getCoverArt` also accept a bare id.
- Extensions advertised: `transcodeOffset` v1, `topSongsByArtistId` v1, `indexBasedQueue` v1.

### Supported actions

| Action | Behavior |
| --- | --- |
| `ping` | ok envelope |
| `getLicense` | `license.valid=true` |
| `getMusicFolders` | one folder `{id:1,name:"Music"}` |
| `getOpenSubsonicExtensions` | extension list |
| `getScanStatus` | `{scanning:false, count}` playable song count |
| `startScan` | requires settings role; no-op returning scan status |
| `getArtists` / `getIndexes` | A–Z groups (`#` last), decorated with the caller's stars/ratings |
| `getArtist` | artist with albums |
| `getMusicDirectory` | `1` → artists, `ar` → albums, `al` → songs (bare id probed) |
| `getAlbum` | album with songs |
| `getAlbumList` / `getAlbumList2` | `newest`, `byYear`, `alphabeticalByName`, `alphabeticalByArtist`, `random`, plus per-user `starred`, `highest`, `frequent`, `recent` |
| `getArtistInfo`/`2`, `getAlbumInfo`/`2` | MusicBrainz ids and overview |
| `getGenres` | empty list stub |
| `getSong` | song by `tr<file-id>` |
| `search` / `search2` / `search3` | `query` search (search/search2 return `searchResult2`; search3 returns `searchResult3`) |
| `getRandomSongs`, `getTopSongs`, `getSongs` | paged/random listings; top songs by artist id or name |
| `getSongsByGenre`, `getSimilarSongs`/`2`, `getSonicSimilarTracks` | empty list stubs |
| `getLyrics`, `getLyricsBySongId` | empty stubs |
| `stream`, `download` | range-capable direct/cache playback, or live FFmpeg conversion honoring `format`, `maxBitRate`, `timeOffset`; per-account `stream_quality` or global preference; `original` serves the file |
| `getCoverArt`, `getAvatar` | cached album cover (private, max-age 86400); 1×1 transparent avatar |
| `getShares`, `getPodcasts`, `getNewestPodcasts`, `getInternetRadioStations`, `getChatMessages`, `getVideos`, `getBookmarks` | empty well-formed stubs |
| `getPlaylists`, `getPlaylist`, `createplaylist`, `updateplaylist`, `deleteplaylist` | per-user playlists keyed by file id; owner-only mutation, `public` readable by others |
| `getPlayQueue`, `getPlayQueueByIndex`, `saveplayqueue`, `saveplayqueuebyindex` | per-user queue with position and current index |
| `getNowPlaying` | named accounts active in the last 10 minutes (max 100) |
| `getStarred`, `getStarred2`, `star`, `unstar`, `setrating` | transactional per-user marks |
| `scrobble` | batch play events (or now-playing when `submission=false`), requires scrobbling enabled |
| `getUser` | username and protocol roles of the caller |

Unlisted actions return code 0 `"This Subsonic action is not implemented."`

## Data model (`0036_music_server.sql`)

`music_server_settings` (enabled, revision), `music_server_users`, `music_playback_marks`, `music_playlists`, `music_playlist_entries`, `music_play_queue`, `music_play_queue_entries`, `music_play_events`, `music_now_playing`.

## Administration API

All under `/api/v1/music/server` (admin only, requires both `music` and `music-server`):
- `GET /music/server`, `PUT /music/server {enabled, revision}`
- `GET /music/server/users`, `POST /music/server/users {userId, username, password?, roles…}`, `PUT /music/server/users/:id`, `DELETE /music/server/users/:id`, `POST /music/server/users/:id/password`
- `POST /music/server/token`, `DELETE /music/server/token`

## Limits

- PNG avatar is a placeholder; lyrics, shares, podcasts, radio, chat, videos and bookmarks are empty stubs; `startScan` never starts a library scan (use Music → Import).
- `search2`'s artist/album/title parameters are ignored (only `query` is used).
- Client compatibility was verified with contract tests against the JSON/XML envelopes, auth variants, range streaming and per-user state; run a real client smoke test (DSub/Ultrasonic/Feishin) against your deployment before relying on it.
