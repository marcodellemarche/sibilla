# The console image, built like the API's: the same pinned images from
# deploy/versions.env, a static binary, the distroless base.
# syntax=docker/dockerfile:1

ARG SIBILLA_API_BUILD_IMAGE
ARG SIBILLA_API_RUNTIME_IMAGE
FROM ${SIBILLA_API_BUILD_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -C cmd/sibilla-console -trimpath -o /out/sibilla-console .

FROM ${SIBILLA_API_RUNTIME_IMAGE}
COPY --from=build --chown=65532:65532 /out/sibilla-console /sibilla-console
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/sibilla-console"]
