# SplitVideo

App portátil para Linux que **divide vídeos em partes de tamanho máximo** (em MB) para envio a sistemas que
limitam o tamanho dos arquivos, como os portais de tribunais.

- **Nenhum trecho é perdido nem repetido.** O vídeo não é recodificado. Cada parte termina no último
  keyframe que ainda cabe no limite, e a próxima começa exatamente ali.
- **O original nunca é alterado.** As partes são cópias gravadas na pasta de destino.
- **Verificação automática.** O número de pacotes de áudio e vídeo das partes somadas tem de ser igual ao do
  original, e o início de cada parte precisa decodificar sem erro. Se algo não conferir, nada é entregue.
- **Relatório com SHA-256** (`<nome>_relatorio.txt` + `<nome>.sha256`), com o trecho de cada parte na linha do tempo
  do original. Útil para comprovar a integridade.
- Fila com vários vídeos, arrastar e soltar, atalhos de tamanho (10/25/50/100 MB) e memória das últimas
  configurações.
- Opção **Converter para MP4 (H.264/AAC)**, para quando o sistema recusar o formato ou quando o vídeo tiver keyframes
  muito espaçados.

## Uso

1. Baixe `splitvideo`, marque como executável (`chmod +x splitvideo`) e abra.
2. Adicione os vídeos: pelos botões, ou arrastando-os para a janela.
3. Escolha a pasta de destino e o tamanho máximo por parte.
4. Clique em **Dividir**.

As partes saem como `<nome>_parte01de05.mp4`, `<nome>_parte02de05.mp4`… Reproduzidas em ordem, formam o vídeo
completo. Para conferir os hashes, rode na pasta de destino:

```sh
sha256sum -c <nome>.sha256
```

Na primeira execução, o app extrai o ffmpeg embutido para `~/.cache/splitvideo/`. Isso leva cerca de 10 segundos e
acontece só uma vez.

### Linha de comando

```sh
splitvideo --cli -o /destino -s 25 audiencia.mp4 [outro.mp4 ...]
splitvideo --cli -o /destino -s 10 --convert video.avi
```

## Detalhes

- **1 MB = 1.000.000 bytes.** É a interpretação mais conservadora: a parte cabe tanto em limites de MB quanto de MiB.
- **Formatos.** A saída fica no mesmo formato da entrada (MP4, MOV, MKV, AVI, TS, WMV…). Formatos que o ffmpeg não
  sabe gravar (ex.: `.dav`) saem em MKV, sem recodificar.
- **Vídeo que já cabe no limite.** É copiado byte a byte como `_parte01de01`.
- **Streams não copiados.** Somente vídeo e áudio vão para as partes. Legendas, capas e trilhas de dados (timecode,
  GPS) são listadas como aviso no relatório.
- **Trecho entre keyframes maior que o limite.** Não dá para cortar sem recodificar. O app avisa e oferece a
  conversão para MP4, que gera um keyframe a cada 2 s.
- **Keyframes de GOP aberto** (comuns em HEVC) nunca são usados como ponto de corte, porque os primeiros quadros da
  parte seguinte ficariam corrompidos.
- **Limitação conhecida.** Em áudio AAC, os primeiros ~20 ms de cada parte podem soar levemente atenuados. Isso é
  próprio do decodificador; os dados estão íntegros no arquivo.

## Requisitos

- Linux x86-64 com glibc ≥ 2.28 (Debian 10+, Ubuntu 20.04+, Fedora, RHEL/Alma 8+, Arch, Void…).
- Ambiente gráfico X11 ou Wayland, com OpenGL. As únicas bibliotecas exigidas são `libGL.so.1` e
  `libwayland-client.so.0`, já presentes em qualquer desktop. As demais (Xrandr, Xcursor etc.) são carregadas
  sob demanda.

## Desenvolvimento

```sh
make ffmpeg            # baixa o build do ffmpeg, confere o SHA-256 e o embute (~54 MB)
make test              # testes unitários (planner, parsers, relatório, UI)
make test-integration  # gera vídeos sintéticos e prova que as partes == original (framemd5)
make build-docker      # binário portátil, compilado em container AlmaLinux 8
make release           # .tar.gz em dist/
make build             # build local (requer headers X11/GL: veja make deps-void)
```

Estrutura:

| Pacote | Função |
|---|---|
| `internal/planner` | Algoritmo de corte (puro, testado): onde cortar sem perda |
| `internal/probe` | ffprobe: informações e lista de pacotes |
| `internal/splitter` | Orquestração: análise → [conversão] → corte → verificação → hash → relatório → entrega atômica |
| `internal/report` | Relatório e arquivo `.sha256` |
| `internal/ffbin` | ffmpeg/ffprobe embutidos (extração verificada) e execução com progresso |
| `internal/ui` | Interface Fyne (pt-BR) |

Licenças de terceiros: veja [THIRD_PARTY.md](THIRD_PARTY.md).
