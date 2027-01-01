# syntax=docker/dockerfile:1.7
# ─────────────────────────────────────────────────────────────────────────────
# Whydah — single-container images.
#
# `base` runs only the app: libraries, metadata, indexers, search,
# announcements, imports, and connections to existing download clients.
# `full` adds qBittorrent, SABnzbd, WireGuard and the root supervisor.
#
# Build the full image by default; use `--target base` for the slim profile.
# ─────────────────────────────────────────────────────────────────────────────
ARG WHYDAH_VERSION=1.4.10

FROM node:24-bookworm-slim AS build
WORKDIR /src
RUN corepack enable && apt-get update && apt-get install -y --no-install-recommends python3 make g++ ca-certificates && rm -rf /var/lib/apt/lists/*
COPY package.json pnpm-lock.yaml pnpm-workspace.yaml .npmrc ./
COPY packages/core/package.json packages/core/
COPY apps/server/package.json apps/server/
COPY apps/web/package.json apps/web/
RUN pnpm install --frozen-lockfile --ignore-scripts=false
COPY . .
RUN pnpm --filter @whydah/web build && pnpm --filter @whydah/server build && pnpm prune --prod

# Collect runtime deps next to the bundle (esbuild keeps pg as an external import).
RUN mkdir -p apps/server/dist/node_modules && cd apps/server \
 && node -e "const fs=require('fs'),p=require('path');const seen=new Set();const out=p.resolve('dist/node_modules');fs.mkdirSync(out,{recursive:true});function copy(name,from){const key=from+'|'+name;if(seen.has(key))return;seen.add(key);const src=p.join(from,name);if(!fs.existsSync(src))return;const real=fs.realpathSync(src);const dest=p.join(out,name);if(!fs.existsSync(dest))fs.cpSync(real,dest,{recursive:true,dereference:true});const pkg=JSON.parse(fs.readFileSync(p.join(real,'package.json'),'utf8'));const deps=Object.assign({},pkg.dependencies,pkg.optionalDependencies);for(const d of Object.keys(deps)){copy(d,p.dirname(real));copy(d,from);copy(d,p.join(real,'node_modules'));}}for(const d of ['pg','argon2','sharp'])copy(d,'node_modules');" \
 && du -sh dist/node_modules

# ── Static media tools ───────────────────────────────────────────────────────
# Ubuntu's ffmpeg package pulls libplacebo -> Mesa/LLVM (~360 MB of graphics
# libraries we never use). A pinned FFmpeg shared build replaces it with the
# codec libraries we actually need: ffmpeg + ffprobe are ~206 MB together.
# Pin one of upstream's monthly builds. Its daily autobuilds are deleted again
# after about two weeks, which broke the 1.4.0 image build on 2026-12-26; the
# monthly ones stay downloadable for months.
FROM ubuntu:24.04 AS media
ADD --checksum=sha256:e74164b65c9ea1487ace76af2c1ff7b3b1476bd4d62bd584b0fd986e0a8f3222 \
    https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/autobuild-2026-11-30-12-45/ffmpeg-n8.1.3-1018-g945159fc5b-linux64-gpl-shared-8.1.tar.xz \
    /tmp/ffmpeg.tar.xz
RUN apt-get update \
 && apt-get install -y --no-install-recommends xz-utils ca-certificates \
 && rm -rf /var/lib/apt/lists/* \
 && mkdir -p /opt/ffmpeg \
 && tar -xJf /tmp/ffmpeg.tar.xz -C /opt/ffmpeg --strip-components=1 \
 && rm /tmp/ffmpeg.tar.xz

# ── Base runtime: app + media CLI. No engines, VPN packages or capabilities. ──
FROM ubuntu:24.04 AS base
ARG WHYDAH_VERSION
# Intel/QSV VAAPI runtime is small and covers the common iGPU case. AMD's
# Mesa VAAPI driver pulls LLVM/gallium (~180 MB), so it is opt-in at build time.
ARG WHYDAH_AMD_VAAPI=0
LABEL org.opencontainers.image.title="Whydah"
LABEL org.opencontainers.image.description="Single-container media library, acquisition and request management"
LABEL org.opencontainers.image.version="${WHYDAH_VERSION}"
LABEL org.opencontainers.image.source="https://github.com/faaaaq/Whydah"
LABEL org.opencontainers.image.licenses="MIT"
WORKDIR /app
RUN apt-get update \
 && AMD_VAAPI=""; if [ "$WHYDAH_AMD_VAAPI" = "1" ]; then AMD_VAAPI="mesa-va-drivers"; fi; \
    apt-get install -y --no-install-recommends \
     7zip mkvtoolnix ca-certificates tini util-linux \
     libchromaprint-tools yt-dlp \
     libva2 libva-drm2 libvpl2 libmfx1 intel-media-va-driver vainfo \
     $AMD_VAAPI \
 && rm -rf /var/lib/apt/lists/* \
 && (getent group 1000 >/dev/null || groupadd -g 1000 whydah) \
 && (getent passwd 1000 >/dev/null || useradd -u 1000 -g 1000 -m -s /usr/sbin/nologin whydah)
COPY --from=build /usr/local/bin/node /usr/local/bin/node
# ffmpeg and ffprobe use an RPATH of $ORIGIN/../lib, so /usr/local/lib is the
# matching location for the codec libraries.
COPY --from=media /opt/ffmpeg/bin/ffmpeg /usr/local/bin/ffmpeg
COPY --from=media /opt/ffmpeg/bin/ffprobe /usr/local/bin/ffprobe
COPY --from=media /opt/ffmpeg/lib/ /usr/local/lib/
RUN ldconfig
COPY --from=build /src/apps/server/dist ./server
COPY --from=build /src/apps/server/package.json ./server/package.json
COPY --from=build /src/apps/web/dist ./public
COPY --from=build /src/packages/core/drizzle ./drizzle
COPY deploy/embedded/entrypoint.sh /app/docker-entrypoint.sh
RUN sed -i 's/\r$//' /app/docker-entrypoint.sh && chmod 0755 /app/docker-entrypoint.sh
ENV NODE_ENV=production \
    WHYDAH_DATA_DIR=/config \
    WHYDAH_STORAGE_DIR=/storage \
    WHYDAH_DB_DRIVER=sqlite \
    WHYDAH_DB_URL=/config/whydah.db \
    WHYDAH_STATIC_DIR=/app/public \
    WHYDAH_MIGRATIONS_DIR=/app/drizzle \
    WHYDAH_PORT=8787 \
    WHYDAH_MODULES=base \
    WHYDAH_SEED_DEFAULTS=1 \
    WHYDAH_FPCALC_PATH=/usr/bin/fpcalc \
    WHYDAH_YTDLP_PATH=/usr/bin/yt-dlp \
    HOME=/config
ENV WHYDAH_VERSION=${WHYDAH_VERSION}
RUN mkdir -p /config /storage/downloads /storage/Movies /storage/TV \
 && chown -R 1000:1000 /config /storage
EXPOSE 8787
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s --retries=3 \
  CMD node -e "fetch('http://127.0.0.1:8787/api/v1/health').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"
# Start as root only so the entrypoint can honor PUID/PGID; it drops to the
# requested uid/gid before starting the app (default 1000:1000).
ENTRYPOINT ["/usr/bin/tini", "--", "/app/docker-entrypoint.sh"]
CMD ["node", "/app/server/index.js", "serve"]

# ── Full runtime: embedded engines + VPN supervisor. ─────────────────────────
FROM base AS full
USER root
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      qbittorrent-nox sabnzbdplus wireguard-tools iptables iproute2 \
 && rm -rf /var/lib/apt/lists/* \
 && (getent group 59991 >/dev/null || groupadd -g 59991 qbt) \
 && (getent passwd 59991 >/dev/null || useradd -u 59991 -g 59991 -m -s /usr/sbin/nologin qbt) \
 && (getent group 59992 >/dev/null || groupadd -g 59992 sab) \
 && (getent passwd 59992 >/dev/null || useradd -u 59992 -g 59992 -m -s /usr/sbin/nologin sab)
COPY deploy/embedded/supervisor.mjs ./supervisor.mjs
COPY deploy/embedded/vpn.mjs ./vpn.mjs
COPY deploy/embedded/identity.mjs ./identity.mjs
ENV WHYDAH_MODULES=all \
    WHYDAH_SEED_DEFAULTS=1
RUN mkdir -p /storage/Anime && chown -R 1000:1000 /storage/Anime
EXPOSE 6881 6881/udp
# The container starts as root so the VPN supervisor can manage wg0 and the
# firewall; the supervisor spawns the app as PUID:PGID (default 1000:1000) and
# the engines as 59991/59992 with PGID as their group.
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["node", "/app/supervisor.mjs"]
