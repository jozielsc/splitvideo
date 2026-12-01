package probe

import (
	"math"
	"strings"
	"testing"
)

func TestParsePackets(t *testing.T) {
	in := `stream_index=0|pts=0|pts_time=0.000000|dts=-1024|dts_time=-0.066667|size=21734|flags=K__
stream_index=1|pts=0|pts_time=0.000000|dts=0|dts_time=0.000000|size=371|flags=K__

stream_index=0|pts=2048|pts_time=0.133333|dts=-512|dts_time=-0.033333|size=903|flags=___
flags=__D|size=12|dts=N/A|pts=N/A|stream_index=2|pts_time=N/A|dts_time=N/A
`
	var got []Packet
	if err := ParsePackets(strings.NewReader(in), func(p Packet) error { got = append(got, p); return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("got %d packets", len(got))
	}
	if g := got[0]; g.Stream != 0 || g.PTS != 0 || g.DTS != -1024 || g.Size != 21734 || !g.Key || g.DTSTime != -0.066667 {
		t.Fatalf("packet 0: %+v", g)
	}
	if g := got[2]; g.Key || g.PTS != 2048 || g.PTSTime != 0.133333 {
		t.Fatalf("packet 2: %+v", g)
	}
	if g := got[3]; g.Stream != 2 || g.PTS != NoTS || g.DTS != NoTS || !math.IsNaN(g.Time()) || g.Key || g.Size != 12 {
		t.Fatalf("packet 3 (field order independent, N/A): %+v", g)
	}
}

func TestParsePacketsErrors(t *testing.T) {
	if err := ParsePackets(strings.NewReader("pts=1|size=2\n"), func(Packet) error { return nil }); err == nil {
		t.Fatal("expected error for packet without stream_index")
	}
	if err := ParsePackets(strings.NewReader("stream_index=0|size=abc\n"), func(Packet) error { return nil }); err == nil {
		t.Fatal("expected error for bad size")
	}
}

func TestParseInfo(t *testing.T) {
	data := []byte(`{"streams":[
	 {"index":0,"codec_name":"h264","codec_type":"video","width":1920,"height":1080,"time_base":"1/15360","disposition":{"attached_pic":0}},
	 {"index":1,"codec_name":"aac","codec_type":"audio","time_base":"1/48000","disposition":{"attached_pic":0}},
	 {"index":2,"codec_name":"mjpeg","codec_type":"video","disposition":{"attached_pic":1}},
	 {"index":3,"codec_type":"data","disposition":{}}],
	 "format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","start_time":"0.000000","duration":"3601.512000","size":"2147483648"}}`)
	in, err := ParseInfo(data, "/x.mp4")
	if err != nil {
		t.Fatal(err)
	}
	if in.Duration != 3601.512 || in.Size != 2147483648 || len(in.Streams) != 4 {
		t.Fatalf("%+v", in)
	}
	if ref, ok := in.RefStream(); !ok || ref != 0 {
		t.Fatalf("ref %d %v", ref, ok)
	}
	if in.Streams[2].IsVideo() || in.Streams[2].Copied() || in.Streams[3].Copied() || !in.Streams[1].Copied() {
		t.Fatal("copied/video classification wrong")
	}
}

func TestRefStreamAudioOnlyAndCoverArt(t *testing.T) {
	in := Info{Streams: []Stream{{Index: 0, CodecType: "video", AttachedPic: true}, {Index: 1, CodecType: "audio"}}}
	if ref, ok := in.RefStream(); !ok || ref != 1 {
		t.Fatalf("ref %d %v", ref, ok)
	}
	if _, ok := (Info{}).RefStream(); ok {
		t.Fatal("empty info must have no reference")
	}
}

func TestParseCounts(t *testing.T) {
	data := []byte(`{"streams":[{"index":0,"codec_type":"video","nb_read_packets":"9000"},{"index":1,"codec_type":"audio","nb_read_packets":"14063"}],"format":{"duration":"300.010000"}}`)
	c, d, err := ParseCounts(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(c) != 2 || c[0].Packets != 9000 || c[1].Packets != 14063 || d != 300.01 {
		t.Fatalf("%+v %v", c, d)
	}
}
