#!/bin/sh
# Baixa um build estático (GPL) do ffmpeg/ffprobe, confere o SHA-256 e o
# empacota em internal/ffbin/assets para ser embutido no binário.
#
# Para atualizar o ffmpeg: escolha um release "autobuild-*" em
# https://github.com/BtbN/FFmpeg-Builds/releases, copie o nome do arquivo
# linux64-gpl-<versão>.tar.xz e o SHA-256 do checksums.sha256 do release.
set -eu

FFMPEG_TAG=${FFMPEG_TAG:-autobuild-2026-11-30-12-45}
FFMPEG_VERSION=${FFMPEG_VERSION:-n8.1.3-1018-g945159fc5b}
FFMPEG_FILE=${FFMPEG_FILE:-ffmpeg-${FFMPEG_VERSION}-linux64-gpl-8.1.tar.xz}
FFMPEG_SHA256=${FFMPEG_SHA256:-3bd3f0fbc19de29dc1ab395ca8539cd4f202d6a95be6a7ff7a8e2ddb966f92da}
FFMPEG_URL=${FFMPEG_URL:-https://github.com/FFmpeg-Builds/FFmpeg-Builds/releases/download/${FFMPEG_TAG}/${FFMPEG_FILE}}

ROOT=$(cd "$(dirname "$0")/.." && pwd)
CACHE=${SPLITVIDEO_BUILD_CACHE:-${XDG_CACHE_HOME:-$HOME/.cache}/splitvideo-build}
ASSETS="$ROOT/internal/ffbin/assets"
mkdir -p "$CACHE"

ARCHIVE="$CACHE/$FFMPEG_FILE"
if [ ! -f "$ARCHIVE" ]; then
	echo ">> baixando $FFMPEG_URL"
	curl -fL --retry 3 -o "$ARCHIVE.part" "$FFMPEG_URL"
	mv "$ARCHIVE.part" "$ARCHIVE"
fi

echo ">> conferindo SHA-256"
echo "$FFMPEG_SHA256  $ARCHIVE" | sha256sum -c -

WORK=$(mktemp -d "$CACHE/extract.XXXXXX")
trap 'rm -rf "$WORK"' EXIT
tar -xJf "$ARCHIVE" -C "$WORK" --wildcards '*/bin/ffmpeg' '*/bin/ffprobe' '*/LICENSE.txt'
DIR=$(find "$WORK" -mindepth 1 -maxdepth 1 -type d | head -n1)

echo ">> empacotando (xz) em $ASSETS — pode levar alguns minutos"
cd "$ROOT"
go run ./tools/packffmpeg -out "$ASSETS" -version "$FFMPEG_VERSION" -source "$FFMPEG_URL" \
	-license "$DIR/LICENSE.txt" "$DIR/bin/ffmpeg" "$DIR/bin/ffprobe"

# Cópia descompactada para testes de integração (SPLITVIDEO_FFMPEG_DIR).
mkdir -p "$CACHE/bin"
cp "$DIR/bin/ffmpeg" "$DIR/bin/ffprobe" "$CACHE/bin/"
echo ">> binários de teste em $CACHE/bin"
