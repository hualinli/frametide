package probe

import (
	"strings"
	"testing"

	"frametide/internal/media"
)

func TestMetadata(t *testing.T) {
	const valid = `{"format":{"duration":"4.5","size":"256"},"streams":[{"codec_type":"video","codec_name":"h264","avg_frame_rate":"30/1","width":640,"height":360},{"codec_type":"audio","codec_name":"aac"}]}`
	a := media.Asset{Metadata: media.Metadata{Bytes: 256, ETag: "sample"}}
	m, err := parse([]byte(valid), a, media.Defaults())
	if err != nil || m.Width != 640 || m.DurationMS != 4500 || m.AudioCodec != "aac" {
		t.Fatal("valid mp4 rejected")
	}
	for _, tc := range [][2]string{{"4.5", "301"}, {"4.5", "0.9"}, {"30/1", "61/1"}, {"30/1", "0/0"}, {"4.5", "NaN"}, {"256", "123"}, {"h264", "hevc"}, {"aac", "mp3"}} {
		invalid := strings.Replace(valid, tc[0], tc[1], 1)
		m, err = parse([]byte(invalid), a, media.Defaults())
		if err != nil || m.VideoCodec != "" {
			t.Errorf("not rejected: %s", tc[1])
		}
	}
}
