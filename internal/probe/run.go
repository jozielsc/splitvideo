package probe

import (
	"context"
	"io"
	"math"

	"splitvideo/internal/ffbin"
)

// Probe reads container and stream information. path must be absolute.
func Probe(ctx context.Context, t ffbin.Tools, path string) (*Info, error) {
	out, err := ffbin.Output(ctx, t.FFprobe, "-v", "error", "-show_format", "-show_streams", "-of", "json", path)
	if err != nil {
		return nil, err
	}
	return ParseInfo(out, path)
}

// ScanPackets lists the packets of the streams accepted by keep, in demux
// order. onProgress receives the fraction read (by timestamp) when duration > 0.
func ScanPackets(ctx context.Context, t ffbin.Tools, path string, keep func(stream int) bool, duration float64, onProgress func(float64)) ([]Packet, error) {
	args := []string{"-v", "error", "-show_entries", PacketEntries, "-of", "compact=p=0:nk=0", path}
	var pkts []Packet
	last := -1.0
	err := ffbin.Stream(ctx, t.FFprobe, args, func(r io.Reader) error {
		return ParsePackets(r, func(p Packet) error {
			if !keep(p.Stream) {
				return nil
			}
			pkts = append(pkts, p)
			if onProgress != nil && duration > 0 {
				if tm := p.Time(); !math.IsNaN(tm) && tm-last >= 1 {
					last = tm
					onProgress(math.Min(tm/duration, 1))
				}
			}
			return ctx.Err()
		})
	})
	if err != nil {
		return nil, err
	}
	return pkts, nil
}

// CountPackets counts the packets of every stream of a file (demux only) and
// returns the container duration.
func CountPackets(ctx context.Context, t ffbin.Tools, path string) ([]StreamCount, float64, error) {
	out, err := ffbin.Output(ctx, t.FFprobe, "-v", "error", "-count_packets",
		"-show_entries", "stream=index,codec_type,nb_read_packets:format=duration", "-of", "json", path)
	if err != nil {
		return nil, math.NaN(), err
	}
	return ParseCounts(out)
}
