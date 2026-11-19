# The platform API image. Both images come from deploy/versions.env as build
# arguments. The static-build tags keep the binary fit for the distroless image.
# syntax=docker/dockerfile:1

ARG SIBILLA_API_BUILD_IMAGE
ARG SIBILLA_API_RUNTIME_IMAGE
FROM ${SIBILLA_API_BUILD_IMAGE} AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build CGO_ENABLED=0 go build -C cmd/sibilla-api -trimpath -tags fakensobuf,nonboringcrypto,nofips140 -o /out/sibilla-api .

FROM ${SIBILLA_API_RUNTIME_IMAGE}
COPY --from=build --chown=nonroot:nonroot /out/sibilla-api /sibilla-api
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/sibilla-api"]
