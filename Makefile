# SplitVideo — alvos principais:
#   make ffmpeg            baixa e embute o ffmpeg (necessário antes do build)
#   make test              testes unitários
#   make test-integration  testes com ffmpeg real (vídeos sintéticos)
#   make build             binário com GUI (requer headers X11/GL no host)
#   make build-docker      binário portátil compilado em container (glibc antiga)
#   make release           build-docker + pacote .tar.gz em dist/

VERSION     ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS     := -s -w -X main.version=$(VERSION)
BUILD_CACHE ?= $(or $(XDG_CACHE_HOME),$(HOME)/.cache)/splitvideo-build
DIST        := dist
BIN         := $(DIST)/splitvideo
IMAGE       := splitvideo-build:1

UNIT_PKGS := ./internal/planner ./internal/probe ./internal/report ./internal/splitter ./internal/ffbin

.PHONY: all ffmpeg test test-integration build build-cli build-docker run release deps-void clean

all: test build

internal/ffbin/assets/manifest.json:
	./scripts/fetch-ffmpeg.sh

ffmpeg: internal/ffbin/assets/manifest.json

test:
	go vet $(UNIT_PKGS) ./tools/...
	go test $(UNIT_PKGS)
	CGO_ENABLED=0 go test -tags ci ./internal/ui

test-integration: ffmpeg
	SPLITVIDEO_FFMPEG_DIR=$(BUILD_CACHE)/bin go test -tags integration -count=1 -v -timeout 30m ./internal/splitter

# --as-needed: o GLFW carrega X11/Xrandr/Xi/Xcursor/Xinerama/Xxf86vm/Wayland via
# dlopen; sem isso o binário exigiria todas essas bibliotecas só para iniciar.
build: ffmpeg
	CGO_ENABLED=1 CGO_LDFLAGS="-Wl,--as-needed" go build -trimpath -ldflags '$(LDFLAGS)' -o $(BIN) ./cmd/splitvideo
	@ls -lh $(BIN)

# Só modo --cli (não precisa de X11/cgo); útil em servidores e para testes.
build-cli: ffmpeg
	CGO_ENABLED=0 go build -trimpath -tags nogui -ldflags '$(LDFLAGS)' -o $(DIST)/splitvideo-cli ./cmd/splitvideo

build-docker: ffmpeg
	docker build -t $(IMAGE) build/
	mkdir -p $(BUILD_CACHE)/go $(DIST)
	docker run --rm -u $$(id -u):$$(id -g) \
		-e HOME=/tmp -e GOPATH=/cache/go -e GOCACHE=/cache/go/build-cache -e GOFLAGS=-buildvcs=false \
		-v $(BUILD_CACHE)/go:/cache/go -v $(CURDIR):/src -w /src \
		$(IMAGE) make build VERSION=$(VERSION)

run: ffmpeg
	go run ./cmd/splitvideo

release: build-docker
	cp THIRD_PARTY.md README.md $(DIST)/
	cp internal/ffbin/assets/FFMPEG_LICENSE.txt $(DIST)/
	tar -C $(DIST) -czf $(DIST)/splitvideo-$(VERSION)-linux-amd64.tar.gz splitvideo README.md THIRD_PARTY.md FFMPEG_LICENSE.txt
	@ls -lh $(DIST)/*.tar.gz

# Dependências para compilar a GUI direto no Void Linux (não executa nada).
deps-void:
	@echo "sudo xbps-install -S gcc pkg-config xz libX11-devel libXcursor-devel libXrandr-devel libXinerama-devel libXi-devel libXxf86vm-devel libglvnd-devel wayland-devel wayland-protocols libxkbcommon-devel"

clean:
	rm -rf $(DIST)
