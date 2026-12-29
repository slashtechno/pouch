# The pouch server in a container. Boxes run inside this container as small
# virtual machines, so it must be started with access to /dev/kvm (see
# deploy/compose.yaml).

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO off gives one self-contained file with no system libraries to match.
RUN CGO_ENABLED=0 go build -trimpath -o /pouch ./cmd/pouch

FROM debian:13-slim
# microsandbox is beta and changes quickly, so the version is pinned. Raise
# it on purpose, and try creating a box afterwards.
ARG MSB_VERSION=v0.8.7
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates curl \
 && curl -fsSL https://install.microsandbox.dev | MSB_HOME=/opt/microsandbox sh -s -- --version "$MSB_VERSION" \
 && chmod -R a+rX /opt/microsandbox \
 && ln -s /opt/microsandbox/bin/msb /usr/local/bin/msb \
 && rm -rf /var/lib/apt/lists/*
COPY --from=build /pouch /usr/local/bin/pouch

# Everything worth keeping is in /data: the database, keys and box disks.
ENV POUCH_DATA=/data \
    POUCH_ADDR=0.0.0.0:8080
VOLUME /data
EXPOSE 8080
ENTRYPOINT ["pouch", "server", "run"]
