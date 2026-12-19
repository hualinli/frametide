// Package probe examines untrusted files in an offline, resource-limited container.
package probe

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"frametide/internal/media"
)

//go:embed image.txt
var image string

type FFprobe struct{ Limits media.Limits }

func (p FFprobe) Inspect(ctx context.Context, body io.Reader, asset media.Asset) (media.Metadata, error) {
	// A zero metadata result is a definitive format failure. I/O failures are retried.
	in := bufio.NewReader(io.LimitReader(body, media.MaxBytes+1))
	header, err := in.Peek(12)
	if err != nil && !errors.Is(err, io.EOF) {
		return media.Metadata{}, err
	}
	if len(header) < 12 || string(header[4:8]) != "ftyp" {
		return media.Metadata{}, nil
	}
	// The MOV demuxer also accepts QuickTime, 3GP and other non-MP4 inputs.
	switch string(header[8:12]) {
	case "isom", "iso2", "iso3", "iso4", "iso5", "iso6", "iso7", "iso8", "iso9", "mp41", "mp42", "avc1", "dash", "M4V ":
	default:
		return media.Metadata{}, nil
	}
	// File input supports MP4s whose moov box follows the video data. No host mounts.
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--pull=never", "--network", "none", "--read-only",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", "65534:65534", "--pids-limit", "64", "--cpus", "1", "--memory", "768m",
		"--tmpfs", "/work:size=512m,mode=0700,uid=65534,gid=65534", "--entrypoint", "sh", strings.TrimSpace(image), "-ec",
		`timeout 75 cat >/work/input.mp4
    timeout 20 ffprobe -v error -protocol_whitelist file -f mov -show_entries format=duration,size:stream=codec_type,codec_name,width,height,avg_frame_rate:stream_side_data=rotation -of json /work/input.mp4 || exit 20`)
	cmd.WaitDelay = 3 * time.Second
	cmd.Stdin = in
	result, err := cmd.Output()
	if err != nil {
		var status *exec.ExitError
		if errors.As(err, &status) && status.ExitCode() == 20 {
			return media.Metadata{}, nil
		}
		return media.Metadata{}, err
	}
	return parse(result, asset, p.Limits)
}

func parse(raw []byte, a media.Asset, limits media.Limits) (media.Metadata, error) {
	var p struct {
		Format  struct{ Duration, Size string }
		Streams []struct {
			Type          string `json:"codec_type"`
			Codec         string `json:"codec_name"`
			Rate          string `json:"avg_frame_rate"`
			Width, Height int
			Side          []struct{ Rotation int } `json:"side_data_list"`
		}
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return media.Metadata{}, err
	}
	size, err := strconv.ParseInt(p.Format.Size, 10, 64)
	if err != nil || size != a.Bytes {
		return media.Metadata{}, nil
	}
	d, err := strconv.ParseFloat(p.Format.Duration, 64)
	if err != nil || math.IsNaN(d) || d < float64(limits.MinSeconds) || d > float64(limits.MaxSeconds) {
		return media.Metadata{}, nil
	}
	m := media.Metadata{Bytes: size, ETag: a.ETag, ContentType: "video/mp4", DurationMS: int(math.Ceil(d * 1000))}
	m.Tracks = len(p.Streams)
	for _, v := range p.Streams {
		switch v.Type {
		case "video":
			num, den, _ := strings.Cut(v.Rate, "/")
			n, e1 := strconv.ParseUint(num, 10, 32)
			r, e2 := strconv.ParseUint(den, 10, 32)
			if e1 != nil || e2 != nil || n == 0 || r == 0 || n > uint64(limits.FPS)*r || max(v.Width, v.Height) > limits.LongEdge || min(v.Width, v.Height) > limits.ShortEdge || m.VideoCodec != "" || v.Codec != "h264" {
				return media.Metadata{}, nil
			}
			m.VideoCodec, m.Width, m.Height = v.Codec, v.Width, v.Height
			for _, side := range v.Side {
				if side.Rotation != 0 {
					m.Rotation = side.Rotation
				}
			}
		case "audio":
			if v.Codec != "aac" {
				return media.Metadata{}, nil
			}
			m.AudioCodec = v.Codec
		}
	}
	return m, nil
}

// Frame uses a seekable input for files with a trailing moov box.
func (p FFprobe) Frame(ctx context.Context, body io.Reader, durationMS int) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--pull=never", "--network", "none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", "65534:65534", "--pids-limit", "64", "--cpus", "1", "--memory", "768m", "--tmpfs", "/work:size=512m,mode=0700,uid=65534,gid=65534", "--entrypoint", "sh", strings.TrimSpace(image), "-ec",
		`timeout 75 cat >/work/in.mp4
 timeout 20 ffmpeg -v error -protocol_whitelist file -ss "$1" -f mov -i /work/in.mp4 -map 0:v:0 -frames:v 1 -vf "scale=960:960:force_original_aspect_ratio=decrease" -threads 1 -c:v mjpeg -q:v 3 -f image2pipe pipe:1`, "frame", fmt.Sprintf("%.3f", float64(durationMS)*float64(p.Limits.FramePercent)/100000))
	cmd.Stdin = io.LimitReader(body, media.MaxBytes+1)
	cmd.WaitDelay = 3 * time.Second
	return cmd.Output()
}
