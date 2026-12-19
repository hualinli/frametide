package probe

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"frametide/internal/media"
)

// fastStart walks only top-level boxes. Bound both the number of boxes and
// offsets, including ISO BMFF extended-length and final size-zero boxes.
func fastStart(r io.ReaderAt, size int64) (bool, error) {
	var header [16]byte
	var moov, data int64 = -1, -1
	pos := int64(0)
	for n := 0; pos < size; n++ {
		if n >= 65536 || size-pos < 8 {
			return false, media.ErrAsset
		}
		if _, err := r.ReadAt(header[:8], pos); err != nil {
			return false, err
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		minLen := int64(8)
		switch length {
		case 0:
			length = size - pos
		case 1:
			minLen = 16
			if size-pos < minLen {
				return false, media.ErrAsset
			}
			if _, err := r.ReadAt(header[8:], pos+8); err != nil {
				return false, err
			}
			length = int64(binary.BigEndian.Uint64(header[8:]))
		}
		if length < minLen || length > size-pos {
			return false, media.ErrAsset
		}
		switch string(header[4:8]) {
		case "moov":
			if moov >= 0 {
				return false, media.ErrAsset
			}
			moov = pos
		case "mdat":
			if data < 0 {
				data = pos
			}
		}
		pos += length
	}
	if moov < 0 || data < 0 {
		return false, media.ErrAsset
	}
	return moov < data, nil
}

// On Unix an unlinked spool survives only while this worker holds the fd.
// It cannot be reached by the sandbox, even if processing is interrupted.
func spool() (*os.File, error) {
	f, err := os.CreateTemp("", "frametide-*.mp4")
	if err != nil {
		return nil, err
	}
	if err = os.Remove(f.Name()); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// Each command gets a private Docker volume. File size limits, the worker
// lease and one-at-a-time consumption bound normal resource usage.
func remux(ctx context.Context, input io.Reader, out *os.File) error {
	const script = `cd /tmp
test "$(df -Pk /tmp | awk 'END {print $4}')" -ge "$1"
timeout 90 cat >source.mp4
timeout 90 ffmpeg -nostdin -v error -xerror -protocol_whitelist file -f mov -i source.mp4 -map 0 -c copy -movflags +faststart fast.mp4
timeout 90 cat fast.mp4`
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "-i", "--pull=never", "--network", "none", "--read-only",
		"--cap-drop=ALL", "--security-opt=no-new-privileges", "--user", "65534:65534", "--pids-limit", "64", "--cpus", "1", "--memory", "768m",
		"--ulimit", "fsize=520000000:520000000", "-v", "/tmp", "--entrypoint", "sh", strings.TrimSpace(image), "-ec", script, "faststart", fmt.Sprint((2*media.MaxBytes+64*1024*1024)/1024))
	cmd.Stdin = input
	cmd.Stdout = out
	cmd.WaitDelay = 3 * time.Second
	return cmd.Run()
}

func (p FFprobe) Prepare(ctx context.Context, body io.Reader, a media.Asset) (media.Prepared, error) {
	var result media.Prepared
	source, err := spool()
	if err != nil {
		return result, err
	}
	defer source.Close()
	n, err := io.Copy(source, io.LimitReader(body, media.MaxBytes+1))
	if err != nil {
		return result, err
	}
	if n != a.Bytes || n > media.MaxBytes {
		return result, io.ErrUnexpectedEOF
	}
	fast, err := fastStart(source, n)
	if errors.Is(err, media.ErrAsset) {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	metadata, err := p.Inspect(ctx, io.NewSectionReader(source, 0, n), a)
	if err != nil || !metadata.ValidSource() {
		return result, err
	}
	result.Original = metadata
	final := source
	if !fast {
		out, err := spool()
		if err != nil {
			return result, err
		}
		defer func() {
			if result.Output == nil {
				out.Close()
			}
		}()
		if err = remux(ctx, io.NewSectionReader(source, 0, n), out); err != nil {
			return result, err
		}
		info, err := out.Stat()
		if err != nil {
			return result, err
		}
		n = info.Size()
		if n <= 0 || n > int64(p.Limits.MaxMB)*1_000_000 {
			return media.Prepared{}, nil
		}
		optimized, err := fastStart(out, n)
		if err != nil && !errors.Is(err, media.ErrAsset) {
			return result, err
		}
		if !optimized {
			return media.Prepared{}, nil
		}
		a.Bytes = n
		after, err := p.Inspect(ctx, io.NewSectionReader(out, 0, n), a)
		if err != nil {
			return result, err
		}
		if !equivalent(metadata, after) {
			return media.Prepared{}, nil
		}
		if _, err = out.Seek(0, io.SeekStart); err != nil {
			return result, err
		}
		result.Output = out
		result.Optimized = after
		final = out
	}
	// Cover decoding is best effort. An independent worker retries missing covers.
	result.Frame, _ = p.Frame(ctx, io.NewSectionReader(final, 0, n), metadata.DurationMS)
	return result, nil
}

func equivalent(a, b media.Metadata) bool {
	return b.ValidSource() && a.VideoCodec == b.VideoCodec && a.AudioCodec == b.AudioCodec &&
		a.Width == b.Width && a.Height == b.Height && a.Rotation == b.Rotation && a.Tracks == b.Tracks &&
		a.DurationMS-b.DurationMS <= 100 && b.DurationMS-a.DurationMS <= 100
}
