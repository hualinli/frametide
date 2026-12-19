package main

import (
	"context"
	"fmt"
	"frametide/internal/media"
	"frametide/internal/platform/probe"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

func main() {
	f, err := os.CreateTemp("", "large-*.mp4")
	if err != nil {
		panic(err)
	}
	defer f.Close()
	os.Remove(f.Name())
	im, err := os.ReadFile("internal/platform/probe/image.txt")
	if err != nil {
		panic(err)
	}
	cmd := exec.Command("docker", "run", "--rm", "--pull=never", "--network", "none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", "65534:65534", "--cpus", "1", "--memory", "768m", "-v", "/tmp", "--entrypoint", "sh", strings.TrimSpace(string(im)), "-ec", `cd /tmp
 ffmpeg -loglevel error -f lavfi -i color=c=navy:size=1280x720:rate=30 -f lavfi -i sine=frequency=440:sample_rate=48000 -t 18 -c:v libx264 -preset ultrafast -threads 1 -pix_fmt yuv420p -g 60 -b:v 218M -maxrate 218M -minrate 218M -bufsize 24M -x264-params nal-hrd=cbr -c:a aac -b:a 96k in.mp4
cat in.mp4`)
	cmd.Stdout = f
	cmd.Stderr = os.Stderr
	if err = cmd.Run(); err != nil {
		panic(err)
	}
	info, _ := f.Stat()
	size := info.Size()
	fmt.Println("input bytes", size)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	start := time.Now()
	got, err := (probe.FFprobe{Limits: media.Defaults()}).Prepare(ctx, io.NewSectionReader(f, 0, size), media.Asset{Metadata: media.Metadata{Bytes: size, ETag: "large"}})
	if err != nil {
		panic(err)
	}
	if got.Output == nil || got.Optimized.Bytes == 0 || len(got.Frame) == 0 {
		panic("incomplete remux")
	}
	defer got.Output.Close()
	fmt.Println("validated output", got.Optimized.Bytes, "frame", len(got.Frame), "elapsed", time.Since(start))
}
