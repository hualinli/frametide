package probe

import (
	"bytes"
	"context"
	"frametide/internal/media"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestContainerFastStart(t *testing.T) {
	if os.Getenv("FT_TEST_UPLOADS") != "1" {
		t.Skip("uses the pinned offline media image")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	input, err := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "none", "--pull=never", "--read-only", "--user", "65534:65534", "--cap-drop=ALL", "--tmpfs", "/tmp:mode=1777,size=32m", "--entrypoint", "sh", strings.TrimSpace(image), "-ec",
		"ffmpeg -v error -f lavfi -i testsrc2=size=320x180:rate=24 -f lavfi -i sine=frequency=330 -t 2 -c:v libx264 -threads 1 -c:a aac /tmp/input.mp4 && cat /tmp/input.mp4").Output()
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(data []byte) media.Prepared {
		a := media.Asset{Metadata: media.Metadata{Bytes: int64(len(data)), ETag: "test"}}
		got, e := (FFprobe{Limits: media.Defaults()}).Prepare(ctx, bytes.NewReader(data), a)
		if e != nil || !got.Original.ValidSource() || len(got.Frame) == 0 {
			t.Fatalf("preparation failed: %v %+v", e, got.Original)
		}
		return got
	}
	optimized := prepare(input)
	if optimized.Output == nil {
		t.Fatal("tail moov not relocated")
	}
	defer optimized.Output.Close()
	result, e := io.ReadAll(optimized.Output)
	if e != nil || int64(len(result)) != optimized.Optimized.Bytes || optimized.Optimized.Bitrate() <= 0 {
		t.Fatal(len(result), e)
	}
	if prepare(result).Output != nil {
		t.Fatal("already optimized input remuxed")
	}
}
