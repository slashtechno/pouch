# What a new box starts as. GitHub builds this and publishes it under the name
# in internal/server/image.go (see .github/workflows/box-image.yml).
FROM debian:13
COPY . /opt/pouch-image
RUN bash /opt/pouch-image/setup.sh
