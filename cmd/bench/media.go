package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"frametide/internal/media"
	"frametide/internal/platform/objectstore"
)

// Materialize only the leading 100 synthetic works. Never overwrite an object.
func materialize() {
	store, e := objectstore.New(ctx, media.Defaults(), "http://127.0.0.1:29000", "frametide", "frametide-local", os.Getenv("FT_DEV_PASSWORD"))
	check(e)
	for i := range 200 {
		name, typ := "clip.mp4", media.Source
		if i%2 == 1 {
			name, typ = "frame.jpg", media.Generated
		}
		data, err := os.ReadFile(".bench/" + scale + "/" + name)
		check(err)
		a := media.Asset{Upload: media.Upload{Bucket: "frametide", ObjectKey: fmt.Sprintf("synthetic/%d", i), Kind: typ}, Metadata: media.Metadata{Bytes: int64(len(data))}}
		n, etag, err := store.Head(ctx, a)
		if err != nil {
			if typ == media.Source {
				etag, err = store.WriteSource(ctx, a, bytes.NewReader(data))
			} else {
				etag, err = store.WriteCover(ctx, a, data)
			}
			check(err)
			n, etag, err = store.Head(ctx, a)
			check(err)
		}
		if n != a.Bytes {
			panic("fixture size mismatch")
		}
		tag, err := db.Exec(ctx, "UPDATE media_assets SET actual_bytes=$1,declared_bytes=$1,etag=$2,audio_codec=NULL WHERE id=$3 AND object_key=$4 AND bucket='frametide'", n, etag, id(i), a.ObjectKey)
		check(err)
		if tag.RowsAffected() != 1 {
			panic("asset scope mismatch")
		}
	}
	fmt.Println("100 objects and covers verified")
}
func ranges() {
	fmt.Println("rank,microseconds,bytes")
	for i := range 100 {
		start := time.Now()
		res, e := client.Post(fmt.Sprintf("http://127.0.0.1:28080/api/v1/videos/%d/playback", id(i)), "application/json", nil)
		check(e)
		var v struct{ Data struct{ URL string } }
		check(json.NewDecoder(res.Body).Decode(&v))
		res.Body.Close()
		req, e := http.NewRequest("GET", v.Data.URL, nil)
		check(e)
		if req.URL.Host != "127.0.0.1:29000" {
			panic("unexpected host")
		}
		req.Header.Set("Range", "bytes=0-1023")
		response, e := client.Do(req)
		check(e)
		n, e := io.Copy(io.Discard, response.Body)
		check(e)
		response.Body.Close()
		if response.StatusCode != 206 || n != 1024 {
			panic("invalid range")
		}
		fmt.Printf("%d,%d,%d\n", i, time.Since(start).Microseconds(), n)
	}
}
