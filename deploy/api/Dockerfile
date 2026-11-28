# The platform API image. Both images come from deploy/versions.env as build
# arguments, and CGO_ENABLED=0 makes the binary static for the distroless base.
# syntax=docker/dockerfile:1

ARG SIBILLA_API_BUILD_IMAGE
ARG SIBILLA_API_RUNTIME_IMAGE
FROM --platform=$BUILDPLATFORM ${SIBILLA_API_BUILD_IMAGE} AS build
# The binary is built for the bundle's architecture, not the builder's, so one
# host builds both bundles and no emulation is involved.
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOARCH=$TARGETARCH go build -C cmd/sibilla-api -trimpath -buildvcs=false -ldflags=-buildid= -o /out/sibilla-api .

# What the image adds to its base: scripts/image-tag.sh digests it into the tag
# a project's functions-sync sidecar runs.
FROM scratch AS content
COPY --from=build /out/sibilla-api /sibilla-api

FROM ${SIBILLA_API_RUNTIME_IMAGE}
COPY --from=content --chown=65532:65532 /sibilla-api /sibilla-api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/sibilla-api"]
