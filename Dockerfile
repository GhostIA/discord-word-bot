# syntax=docker/dockerfile:1

# Build on the host's platform and cross-compile, which is much faster than
# emulating the target.
FROM --platform=$BUILDPLATFORM golang:1.27.5 AS build
WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY cmd ./cmd
COPY internal ./internal
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags="-s -w" -o /out/discord-counter ./cmd/discord-counter \
    && mkdir /out/data

# Assemble the image files for Incus and Proxmox without running any of the
# target's programs, so that it needs no emulation.
FROM --platform=$BUILDPLATFORM alpine:3.23 AS lxc-build
COPY incus /incus
COPY --from=build /out/discord-counter /discord-counter
ARG TARGETARCH
RUN /incus/build-image.sh $TARGETARCH /discord-counter /out

# Build one of these targets to get the image files.
FROM scratch AS incus
COPY --from=lxc-build /out/incus/ /

FROM scratch AS proxmox
COPY --from=lxc-build /out/proxmox/ /

# The default target is the Docker image.
#
# The bot is a static binary, so it needs no base image. This also allows
# platforms that common minimal images lack, such as loong64.
FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/discord-counter /usr/local/bin/discord-counter
# A new volume copies this directory's owner, so the bot can write to it.
COPY --from=build --chown=65532:65532 /out/data /data

USER 65532:65532
ENV DISCORD_COUNTER_DATA_FILE=/data/counts.db
VOLUME /data
ENTRYPOINT ["/usr/local/bin/discord-counter"]
