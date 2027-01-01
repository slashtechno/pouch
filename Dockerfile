# The pouch server in a container. Boxes run inside this container: as containers
# (deploy/compose.yaml), or as virtual machines (deploy/compose.vm.yaml).

# Boxes as containers. On your own computer pouch uses this part alone, and runs
# outside it (internal/vm/docker.go), so it comes first and needs no other file.
FROM debian:13-slim AS podman
# e2fsprogs makes the boxes' disks. Podman needs nftables to connect boxes to the
# internet. docker.go needs procps and socat. The echo gives Podman user IDs to
# hand out; each box takes 65536. The printf moves boxes off Podman's usual network:
# where "docker" is really Podman, this container is on that one itself.
RUN apt-get update \
 && apt-get install -y --no-install-recommends \
      ca-certificates e2fsprogs nftables podman procps socat \
 && rm -rf /var/lib/apt/lists/* \
 && echo "containers:1000000:100000000" > /etc/subuid \
 && cp /etc/subuid /etc/subgid \
 && mkdir -p /etc/containers/containers.conf.d \
 && printf '[network]\ndefault_subnet = "10.213.0.0/16"\n' > /etc/containers/containers.conf.d/pouch.conf

# Runs on the computer that builds, and makes a program for the one that will run
# it. Go does that itself, far faster than by imitating the other processor.
FROM --platform=$BUILDPLATFORM golang:1.27 AS build
ARG TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
# CGO off gives one self-contained file with no system libraries to match.
RUN CGO_ENABLED=0 GOARCH=$TARGETARCH go build -trimpath -o /pouch ./cmd/pouch

# Boxes as virtual machines, for deploy/compose.vm.yaml.
FROM debian:13-slim AS vm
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

# This is last, because Docker builds the last one unless told otherwise.
FROM podman
COPY --from=build /pouch /usr/local/bin/pouch
ENTRYPOINT ["pouch", "server", "run"]
