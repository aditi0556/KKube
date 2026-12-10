# KairoKube kind node image: Kubernetes v1.30 + CRI-O v1.30 + CRIU 4.3.1.
#
# Replaces kind's default containerd runtime with CRI-O + CRIU, as required by
# requirements.md K-5 / D-4 (paper §IV.A uses CRI-O with CRIU enabled).
#
# Build: make node-image

# kind v0.29.0's prebuilt Kubernetes v1.30.13 node image (Debian 12 bookworm).
ARG BASE_IMAGE=kindest/node:v1.30.13@sha256:397209b3d947d154f6641f2d0ce8d473732bd91c87d9575ade99049aa33cd648

# ---------------------------------------------------------------------------
# Stage 1: compile CRIU from source.
# Debian bookworm only packages CRIU 3.17.1, too old for recent kernels.
# Built on the same base image so the binary links against the same libraries.
# ---------------------------------------------------------------------------
FROM ${BASE_IMAGE} AS criu-build

ARG CRIU_VERSION=4.3.1
ARG CRIU_SHA256=76656dc287aa2e101141052e746cb3816314d9640b973e210505fce85fb42de2

RUN apt-get update && apt-get install -y --no-install-recommends \
        build-essential pkg-config curl ca-certificates \
        protobuf-c-compiler protobuf-compiler python3-protobuf \
        libprotobuf-dev libprotobuf-c-dev \
        libcap-dev libnl-3-dev libnl-route-3-dev libnet1-dev \
        libaio-dev libbsd-dev libgnutls28-dev liblz4-dev libnftables-dev \
        libselinux1-dev uuid-dev

RUN curl -fsSL -o /tmp/criu.tar.gz \
        "https://github.com/checkpoint-restore/criu/archive/refs/tags/v${CRIU_VERSION}.tar.gz" \
    && echo "${CRIU_SHA256}  /tmp/criu.tar.gz" | sha256sum -c - \
    && mkdir /src && tar -xzf /tmp/criu.tar.gz -C /src --strip-components=1

WORKDIR /src
RUN make -j"$(nproc)" criu \
    && make install-criu DESTDIR=/out PREFIX=/usr/local

# ---------------------------------------------------------------------------
# Stage 2: the node image.
# ---------------------------------------------------------------------------
FROM ${BASE_IMAGE}

ARG CRIO_VERSION=v1.30.14
ARG CRIO_SHA256=8bc31d90849ca058be4c3b9da86d8f49a5ae367294f0bce2032251680c627c61

# Runtime libraries CRIU links against (the -dev packages above, minus headers),
# plus dbus: crun (CRI-O's default runtime) creates container cgroups through
# systemd over D-Bus. kind's base image has no D-Bus, which fails every
# container with "cannot open sd-bus: No such file or directory".
RUN apt-get update && apt-get install -y --no-install-recommends \
        curl ca-certificates dbus \
        libprotobuf-c1 libnl-3-200 libnl-route-3-200 libnet1 libaio1 uuid-runtime libuuid1 \
    && rm -rf /var/lib/apt/lists/*

COPY --from=criu-build /out/usr/local/sbin/criu /usr/local/sbin/criu

# CRI-O official static bundle (includes crio, conmon, crun built with +CRIU, runc, crictl, CNI plugins).
RUN curl -fsSL -o /tmp/crio.tar.gz \
        "https://storage.googleapis.com/cri-o/artifacts/cri-o.amd64.${CRIO_VERSION}.tar.gz" \
    && echo "${CRIO_SHA256}  /tmp/crio.tar.gz" | sha256sum -c - \
    && tar -xzf /tmp/crio.tar.gz -C /tmp \
    && cd /tmp/cri-o && bash ./install \
    && cd / && rm -rf /tmp/cri-o /tmp/crio.tar.gz

COPY crio.conf.d/ /etc/crio/crio.conf.d/
COPY registries.conf.d/ /etc/containers/registries.conf.d/

# Boot CRI-O instead of containerd, and drop containerd's preloaded images
# (unused by CRI-O; /var is copied into a volume for every node).
RUN rm -f /etc/systemd/system/multi-user.target.wants/containerd.service \
    && ln -s /usr/local/lib/systemd/system/crio.service \
             /etc/systemd/system/multi-user.target.wants/crio.service \
    && rm -rf /var/lib/containerd

# Sanity checks at build time.
RUN criu --version && crio --version && crictl --version \
    && test -e /etc/systemd/system/sockets.target.wants/dbus.socket -o -e /lib/systemd/system/sockets.target.wants/dbus.socket -o -e /usr/lib/systemd/system/sockets.target.wants/dbus.socket
