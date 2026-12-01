# Ambiente de build da GUI com glibc 2.28 (AlmaLinux 8): o binário resultante
# roda em qualquer distro com glibc >= 2.28 (mesmo requisito do ffmpeg embutido).
FROM almalinux:8

ARG GO_VERSION=1.27.4
RUN dnf -y install dnf-plugins-core && dnf config-manager --set-enabled powertools && \
    dnf -y install gcc make git xz tar pkgconf-pkg-config \
        mesa-libGL-devel libX11-devel libXcursor-devel libXrandr-devel \
        libXinerama-devel libXi-devel libXxf86vm-devel \
        wayland-devel wayland-protocols-devel libxkbcommon-devel && \
    dnf clean all
RUN curl -fsSL https://go.dev/dl/go${GO_VERSION}.linux-amd64.tar.gz | tar -C /usr/local -xz
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=1
