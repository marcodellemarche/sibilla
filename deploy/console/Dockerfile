# The console image: the application built by Node, then the Go binary with the
# application embedded. The same pinned images as the API's, plus a Node stage
# that is thrown away, and the distroless base.
# syntax=docker/dockerfile:1

ARG SIBILLA_API_BUILD_IMAGE
ARG SIBILLA_API_RUNTIME_IMAGE
ARG SIBILLA_CONSOLE_NODE_IMAGE
# The version the CLI binaries in this image carry, which is the one the
# platform says it runs: scripts/env.sh and scripts/dist.sh pass it in.
ARG SIBILLA_VERSION=dev

# The application is the same files on every architecture, so it is built on the
# builder's own.
FROM --platform=$BUILDPLATFORM ${SIBILLA_CONSOLE_NODE_IMAGE} AS web
WORKDIR /web
# The lockfile decides what is installed, so a dependency that is not in it never
# reaches the build.
COPY cmd/sibilla-console/web/package.json cmd/sibilla-console/web/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci --no-fund --no-audit
COPY docs/design/tokens.css /docs/design/tokens.css
COPY cmd/sibilla-console/web/ ./
RUN npm run build

FROM --platform=$BUILDPLATFORM ${SIBILLA_API_BUILD_IMAGE} AS build
# The binary is built for the bundle's architecture, not the builder's, so one
# host builds both bundles and no emulation is involved.
ARG TARGETARCH
# Declared again here because an ARG before the first FROM is visible to the
# FROM lines only, not inside a stage.
ARG SIBILLA_VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=web /web/dist ./cmd/sibilla-console/web/dist
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOARCH=$TARGETARCH \
	go build -C cmd/sibilla-console -trimpath -ldflags "-s -w -X main.version=$SIBILLA_VERSION" -o /out/sibilla-console .
# The CLI binaries /cli/ serves, all four platforms: a runner downloads the one
# for its own machine. The API's image carries none, since it is also the sites
# server and a sidecar in every project's pod.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
	mkdir -p /out/cli && \
	for platform in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
		CGO_ENABLED=0 GOOS=${platform%/*} GOARCH=${platform#*/} \
			go build -trimpath -ldflags "-s -w -X main.version=$SIBILLA_VERSION" \
			-o /out/cli/sibilla-${platform%/*}-${platform#*/} ./cmd/sibilla || exit 1; \
	done && \
	{ printf '# sibilla %s\n' "$SIBILLA_VERSION"; cd /out/cli && sha256sum sibilla-*; } >/out/cli/SHA256SUMS

FROM ${SIBILLA_API_RUNTIME_IMAGE}
COPY --from=build --chown=65532:65532 /out/sibilla-console /sibilla-console
COPY --from=build --chown=65532:65532 /out/cli /cli
ENV SIBILLA_CLI_DIR=/cli
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/sibilla-console"]
