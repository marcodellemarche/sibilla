# The backup image (decision 0024): WAL-G, checked against its pinned SHA-256,
# and our sibilla-backup binary, on a distroless base with glibc for WAL-G.
# syntax=docker/dockerfile:1

ARG SIBILLA_API_BUILD_IMAGE
ARG SIBILLA_BACKUP_RUNTIME_IMAGE
FROM --platform=$BUILDPLATFORM ${SIBILLA_API_BUILD_IMAGE} AS build
ARG TARGETARCH
ARG WALG_VERSION
ARG WALG_SHA256_AMD64
ARG WALG_SHA256_ARM64
WORKDIR /src
# WAL-G names its arm64 build aarch64.
RUN set -eu; \
	case "$TARGETARCH" in \
	amd64) asset=amd64; sum=$WALG_SHA256_AMD64 ;; \
	arm64) asset=aarch64; sum=$WALG_SHA256_ARM64 ;; \
	*) echo "no WAL-G for $TARGETARCH" >&2; exit 1 ;; \
	esac; \
	curl -fsSL --retry 3 -o /walg.tar.gz "https://github.com/wal-g/wal-g/releases/download/$WALG_VERSION/wal-g-pg-22.04-$asset.tar.gz"; \
	echo "$sum  /walg.tar.gz" | sha256sum -c -; \
	mkdir /walg && tar -xzf /walg.tar.gz -C /walg && mv "/walg/wal-g-pg-22.04-$asset" /out-wal-g
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOARCH=$TARGETARCH go build -C cmd/sibilla-backup -trimpath -buildvcs=false -ldflags=-buildid= -o /out/sibilla-backup .

# What the image adds to its base: scripts/image-tag.sh digests it into the
# image's tag, so the same files never restart a project's Postgres.
FROM scratch AS content
# WAL-G looks its user up, and the sidecar runs as the stock image's postgres.
COPY deploy/backup/passwd /etc/passwd
COPY --from=build /out-wal-g /usr/local/bin/wal-g
COPY --from=build /out/sibilla-backup /usr/local/bin/sibilla-backup

FROM ${SIBILLA_BACKUP_RUNTIME_IMAGE}
COPY --from=content / /
USER 100:101
ENTRYPOINT ["/usr/local/bin/sibilla-backup"]
