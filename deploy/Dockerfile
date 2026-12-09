# syntax=docker/dockerfile:1.7
# ─────────────────────────────────────────────────────────────────────────────
# Whydah — Alpine single-container image.
#
# `base` runs only the app: libraries, metadata, indexers, search,
# announcements, imports, and connections to existing download clients.
# `full` adds qBittorrent, SABnzbd, WireGuard and the root supervisor.
#
# Alpine removes Ubuntu's package overhead and the glibc FFmpeg/Mesa chain.
# qBittorrent 5.1 and SABnzbd 5.1 are verified against the adapters; SABnzbd
# comes from a pinned source release because Alpine has no package for it.
# ─────────────────────────────────────────────────────────────────────────────
ARG WHYDAH_VERSION=1.2.0

FROM node:24-alpine AS build
WORKDIR /src
RUN apk add --no-cache python3 make g++ linux-headers
RUN corepack enable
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

# ── SABnzbd from source (Alpine has no package) ─────────────────────────────
FROM alpine:3.22 AS sab
ARG SAB_VERSION=5.1.3
ADD --checksum=sha256:12a01e30ce166297a375ffc3a761f98bf7d93260e040391497f643f8a3525fed \
    https://github.com/sabnzbd/sabnzbd/releases/download/5.1.3/SABnzbd-5.1.3-src.tar.gz \
    /tmp/sab.tar.gz
RUN apk add --no-cache python3 py3-pip gcc musl-dev python3-dev libffi-dev openssl-dev libstdc++ \
 && mkdir -p /opt/sab \
 && tar -xzf /tmp/sab.tar.gz -C /opt/sab --strip-components=1 \
 && rm /tmp/sab.tar.gz \
 && python3 -m venv /opt/sabvenv \
 && /opt/sabvenv/bin/pip install --no-cache-dir -r /opt/sab/requirements.txt \
 && find /opt/sabvenv -type d -name __pycache__ -prune -exec rm -rf {} + \
 && rm -rf /opt/sab/tests /opt/sab/po /opt/sab/docs \
 && rm -rf /opt/sabvenv/lib/python*/site-packages/pip* \
           /opt/sabvenv/lib/python*/site-packages/setuptools* \
           /opt/sabvenv/lib/python*/site-packages/wheel*

# ── UnRAR (SAB requires the binary; not packaged by Alpine) ─────────────────
# UnRAR is freeware (not OSI); it is built from the pinned RARLAB source and
# distributed only as the extraction binary SABnzbd invokes.
FROM alpine:3.22 AS unrar
ADD --checksum=sha256:f61a1160d6e2ebbda2ad353c8e82f62ab4312f97fde23c6c2c982d25e0014f99 \
    https://www.rarlab.com/rar/unrarsrc-7.3.2.tar.gz \
    /tmp/unrar.tar.gz
RUN apk add --no-cache build-base \
 && mkdir -p /opt/unrar \
 && tar -xzf /tmp/unrar.tar.gz -C /opt/unrar --strip-components=1 \
 && make -C /opt/unrar -j"$(nproc)" \
 && install -m 0755 /opt/unrar/unrar /usr/local/bin/unrar

# ── Base runtime: app + media CLI. No engines, VPN packages or capabilities. ──
FROM alpine:3.22 AS base
ARG WHYDAH_VERSION
LABEL org.opencontainers.image.title="Whydah"
LABEL org.opencontainers.image.description="Single-container media library, acquisition and request management"
LABEL org.opencontainers.image.version="${WHYDAH_VERSION}"
LABEL org.opencontainers.image.source="https://github.com/faaaaq/Whydah"
LABEL org.opencontainers.image.licenses="MIT"
WORKDIR /app
RUN apk add --no-cache ffmpeg mkvtoolnix 7zip ca-certificates tini tzdata fontconfig font-dejavu \
 && addgroup -g 1000 whydah \
 && adduser -u 1000 -G whydah -D -H -s /sbin/nologin whydah
COPY --from=build /usr/local/bin/node /usr/local/bin/node
COPY --from=build /src/apps/server/dist ./server
COPY --from=build /src/apps/server/package.json ./server/package.json
COPY --from=build /src/apps/web/dist ./public
COPY --from=build /src/packages/core/drizzle ./drizzle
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
    HOME=/config
ENV WHYDAH_VERSION=${WHYDAH_VERSION}
RUN mkdir -p /config /storage/downloads /storage/Movies /storage/TV \
 && chown -R 1000:1000 /config /storage \
 && chmod 0775 /config /storage
EXPOSE 8787
HEALTHCHECK --interval=30s --timeout=5s --start-period=40s --retries=3 \
  CMD node -e "fetch('http://127.0.0.1:8787/api/v1/health').then(r=>process.exit(r.ok?0:1)).catch(()=>process.exit(1))"
USER 1000:1000
ENTRYPOINT ["/sbin/tini", "--"]
CMD ["node", "/app/server/index.js", "serve"]

# ── Full runtime: embedded engines + VPN supervisor. ─────────────────────────
FROM base AS full
USER root
RUN apk add --no-cache qbittorrent-nox wireguard-tools iptables iproute2 python3 libstdc++ par2cmdline \
 && addgroup -g 1001 qbt \
 && adduser -u 1001 -G qbt -D -H -s /sbin/nologin qbt \
 && adduser -u 1002 -G whydah -D -H -s /sbin/nologin sab
COPY --from=unrar /usr/local/bin/unrar /usr/local/bin/unrar
COPY --from=sab /opt/sab /opt/sab
COPY --from=sab /opt/sabvenv /opt/sabvenv
RUN printf '#!/bin/sh\nexec /opt/sabvenv/bin/python /opt/sab/SABnzbd.py "$@"\n' > /usr/local/bin/sabnzbdplus \
 && chmod 0755 /usr/local/bin/sabnzbdplus
COPY deploy/embedded/supervisor.mjs ./supervisor.mjs
COPY deploy/embedded/vpn.mjs ./vpn.mjs
ENV WHYDAH_MODULES=all \
    WHYDAH_SEED_DEFAULTS=1
RUN mkdir -p /storage/Anime && chown -R 1000:1000 /storage/Anime
EXPOSE 6881 6881/udp
# The container starts as root so the VPN supervisor can manage wg0 and the
# firewall; the app, qBittorrent and SABnzbd are spawned as unprivileged uids.
CMD ["node", "/app/supervisor.mjs"]
