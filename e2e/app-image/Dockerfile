# The apps test's app, with the numeric user decision 0027 asks for.
# MODE=crash builds the one that exits at once.
# syntax=docker/dockerfile:1

ARG BUILD_IMAGE
FROM ${BUILD_IMAGE} AS build
WORKDIR /src
COPY go.mod main.go ./
RUN CGO_ENABLED=0 go build -trimpath -o /app .

FROM scratch
ARG MODE=serve
ENV APP_MODE=${MODE}
COPY --from=build /app /app
USER 65532:65532
ENTRYPOINT ["/app"]
