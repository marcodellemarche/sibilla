# The console image, built like the API's: the same pinned images from
# deploy/versions.env, a static binary, the distroless base.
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
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 GOARCH=$TARGETARCH go build -C cmd/sibilla-console -trimpath -o /out/sibilla-console .

FROM ${SIBILLA_API_RUNTIME_IMAGE}
COPY --from=build --chown=65532:65532 /out/sibilla-console /sibilla-console
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/sibilla-console"]
