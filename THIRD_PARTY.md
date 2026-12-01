# Componentes de terceiros

## FFmpeg

O SplitVideo embute os executáveis `ffmpeg` e `ffprobe` e os executa como processos separados.

- Projeto: https://ffmpeg.org
- Build: BtbN/FFmpeg-Builds, variante `linux64-gpl`. A versão exata e a URL estão em
  `internal/ffbin/assets/manifest.json` e na tela **Sobre** do app.
- Licença: GNU General Public License v3 (o build inclui libx264 e outras bibliotecas GPL).
  O texto completo acompanha a distribuição em `FFMPEG_LICENSE.txt`.
- Código-fonte correspondente: https://github.com/BtbN/FFmpeg-Builds, no release indicado no manifest, e
  https://git.ffmpeg.org/ffmpeg.git.

## Bibliotecas Go

- Fyne (BSD-3-Clause): https://fyne.io
- ulikunitz/xz (BSD-3-Clause): https://github.com/ulikunitz/xz
