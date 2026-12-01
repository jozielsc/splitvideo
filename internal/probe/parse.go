package probe

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// PacketEntries is the -show_entries value used to list packets.
const PacketEntries = "packet=stream_index,pts,pts_time,dts,dts_time,size,flags"

// ParsePackets reads ffprobe packet output produced with
// "-show_entries <PacketEntries> -of compact=p=0:nk=0" (one packet per line,
// "key=value" fields separated by '|'). Keys make the parser independent of
// ffprobe's field order. onPacket is called for every packet in order;
// returning an error stops parsing.
func ParsePackets(r io.Reader, onPacket func(Packet) error) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	line := 0
	for sc.Scan() {
		line++
		text := strings.TrimSpace(sc.Text())
		if text == "" {
			continue
		}
		p := Packet{PTS: NoTS, DTS: NoTS, PTSTime: math.NaN(), DTSTime: math.NaN(), Stream: -1}
		for field := range strings.SplitSeq(text, "|") {
			k, v, ok := strings.Cut(field, "=")
			if !ok {
				continue
			}
			var err error
			switch k {
			case "stream_index":
				p.Stream, err = strconv.Atoi(v)
			case "pts":
				p.PTS, err = parseTS(v)
			case "dts":
				p.DTS, err = parseTS(v)
			case "pts_time":
				p.PTSTime, err = parseTime(v)
			case "dts_time":
				p.DTSTime, err = parseTime(v)
			case "size":
				p.Size, err = strconv.ParseInt(v, 10, 64)
			case "flags":
				p.Key = strings.Contains(v, "K")
			}
			if err != nil {
				return fmt.Errorf("ffprobe linha %d: campo %s=%q: %w", line, k, v, err)
			}
		}
		if p.Stream < 0 {
			return fmt.Errorf("ffprobe linha %d: pacote sem stream_index: %q", line, text)
		}
		if err := onPacket(p); err != nil {
			return err
		}
	}
	return sc.Err()
}

func parseTS(v string) (int64, error) {
	if v == "N/A" || v == "" {
		return NoTS, nil
	}
	return strconv.ParseInt(v, 10, 64)
}

func parseTime(v string) (float64, error) {
	if v == "N/A" || v == "" {
		return math.NaN(), nil
	}
	return strconv.ParseFloat(v, 64)
}

// ffprobe -show_format -show_streams -of json
type jsonInfo struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
		StartTime  string `json:"start_time"`
		Size       string `json:"size"`
	} `json:"format"`
	Streams []struct {
		Index       int    `json:"index"`
		CodecType   string `json:"codec_type"`
		CodecName   string `json:"codec_name"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
		TimeBase    string `json:"time_base"`
		Disposition struct {
			AttachedPic int `json:"attached_pic"`
		} `json:"disposition"`
	} `json:"streams"`
}

// ParseInfo parses "ffprobe -show_format -show_streams -of json" output.
func ParseInfo(data []byte, path string) (*Info, error) {
	var j jsonInfo
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, fmt.Errorf("saída do ffprobe inválida: %w", err)
	}
	in := &Info{Path: path, FormatName: j.Format.FormatName}
	if d, err := parseTime(j.Format.Duration); err == nil && !math.IsNaN(d) {
		in.Duration = d
	}
	if s, err := parseTime(j.Format.StartTime); err == nil && !math.IsNaN(s) {
		in.StartTime = s
	}
	if s, err := strconv.ParseInt(j.Format.Size, 10, 64); err == nil {
		in.Size = s
	}
	for _, s := range j.Streams {
		in.Streams = append(in.Streams, Stream{
			Index:       s.Index,
			CodecType:   s.CodecType,
			CodecName:   s.CodecName,
			AttachedPic: s.Disposition.AttachedPic != 0,
			Width:       s.Width,
			Height:      s.Height,
			TimeBase:    s.TimeBase,
		})
	}
	return in, nil
}

// ffprobe -count_packets -show_entries stream=index,codec_type,nb_read_packets -of json
type jsonCount struct {
	Streams []struct {
		Index         int    `json:"index"`
		CodecType     string `json:"codec_type"`
		NbReadPackets string `json:"nb_read_packets"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

// StreamCount is the packet count of one stream of a file.
type StreamCount struct {
	Index     int
	CodecType string
	Packets   int64
}

// ParseCounts parses the packet-count probe output. It also returns the
// container duration when present (NaN otherwise).
func ParseCounts(data []byte) ([]StreamCount, float64, error) {
	var j jsonCount
	if err := json.Unmarshal(data, &j); err != nil {
		return nil, math.NaN(), fmt.Errorf("saída do ffprobe inválida: %w", err)
	}
	var out []StreamCount
	for _, s := range j.Streams {
		n, err := strconv.ParseInt(s.NbReadPackets, 10, 64)
		if err != nil {
			return nil, math.NaN(), fmt.Errorf("nb_read_packets inválido no stream %d: %q", s.Index, s.NbReadPackets)
		}
		out = append(out, StreamCount{Index: s.Index, CodecType: s.CodecType, Packets: n})
	}
	d, _ := parseTime(j.Format.Duration)
	return out, d, nil
}
