# Multi-stage build for kyyard-server

# Stage 1: Go binaries. The frontend is the committed web/dist that CI rebuilds and checks
# against source, embedded as is, so the image ships exactly the checked bytes. The tag must
# match go.mod's toolchain line (CI checks); only what the build reads enters this stage.
# Builders run on the build host and cross-compile, so an arm64 image needs no emulation.
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS backend-builder
ARG TARGETOS=linux TARGETARCH
ENV GOOS=$TARGETOS GOARCH=$TARGETARCH
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY cmd/ cmd/
COPY internal/ internal/
COPY web/embed.go web/
COPY web/dist/ web/dist/
# Release builds pass the tag's version (X.Y.Z or X.Y.Z.N); other builds report internal/appversion/VERSION.
# Both binaries carry it: the server in capsule manifests and MCP, the agent in its hello frame.
# -trimpath keeps the build directory out of both binaries, so the same commit, Go version and
# VERSION give the same bytes wherever they are built (docs/VERIFYING-RELEASES.md).
ARG VERSION=
RUN CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/Busnes-app/kyyard-server/internal/appversion.release=${VERSION}" -o kyyard-server ./cmd/server \
 && CGO_ENABLED=0 go build -trimpath \
    -ldflags="-s -w -X github.com/Busnes-app/kyyard-server/internal/appversion.release=${VERSION}" -o kyyard-agent ./cmd/agent \
 && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o docker-entrypoint ./cmd/entrypoint

# What the runtime image needs and has no shell to make: /data/backups and a kyyard entry in
# the base image's passwd and group files (docker exec --user kyyard, su-exec's HOME).
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:373193bcdbf03ded14f4fce730caddd5fd877bebf719d7829c50a75589e45c8d AS dirs
COPY --from=gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab /etc/passwd /etc/group /out/etc/
RUN mkdir -p /out/data/backups \
 && echo 'kyyard:x:10001:10001::/nonexistent:/sbin/nologin' >> /out/etc/passwd \
 && echo 'kyyard:x:10001:kyyard' >> /out/etc/group

# Stage 2: Minimal Production Container. Distroless static: CA certificates, tzdata, no shell.
# The server runs no external program.
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
# Before WORKDIR, which would otherwise make /app as the base image's nonroot user.
USER 0:0
COPY --from=dirs /out/etc/passwd /out/etc/group /etc/
# /data/backups holds sealed local capsules inside the data volume; KY_BACKUP_DIR is set by the
# operator (compose does), so an image run bare keeps no local copies.
COPY --from=dirs --chown=10001:10001 /out/data /data
WORKDIR /app
COPY --from=backend-builder /app/kyyard-server /app/kyyard-agent /app/
# The entrypoint (cmd/entrypoint) keeps the script's path. It starts as root only to hand /data
# and the Docker socket's group to kyyard (uid 10001), then runs the server as kyyard. /app
# stays root-owned. USER 0:0 above is the old image's default user: the agent and docker exec
# run as root, as before.
COPY --from=backend-builder /app/docker-entrypoint /app/docker-entrypoint.sh

ENV KY_PORT=9273
ENV KY_HOST=0.0.0.0
ENV KY_DATA_DIR=/data

EXPOSE 9273
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 CMD ["/app/kyyard-server", "healthcheck"]

ENTRYPOINT ["/app/docker-entrypoint.sh"]
