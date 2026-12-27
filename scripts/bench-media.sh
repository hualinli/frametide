#!/bin/bash
set -eu
image=$(cat internal/platform/probe/image.txt)
# Generate a silent 15-second synthetic clip and its cover in a disposable sandbox.
ffmpeg(){
 docker run --rm --network none --cpus 1 --memory 512m --entrypoint ffmpeg "$image" -v error -f lavfi -i "color=c=teal:s=720x1280:r=24" "$@"
}
ffmpeg -t 15 -an -c:v libx264 -preset ultrafast -movflags frag_keyframe+empty_moov -f mp4 pipe:1 > "$dir/clip.mp4"
ffmpeg -frames:v 1 -c:v mjpeg -f image2pipe pipe:1 > "$dir/frame.jpg"
go run ./cmd/bench media
