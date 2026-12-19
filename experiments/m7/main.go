package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"frametide/internal/media"
	"frametide/internal/platform/objectstore"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"net/http"
	"os"
	"time"
)

var ctx = context.Background()
var objects *objectstore.RustFS

func must(err error) {
	if err != nil {
		panic(err)
	}
}
func ensure(ok bool) {
	if !ok {
		panic("unexpected result")
	}
}
func main() {
	var e error
	end, pw := os.Getenv("FT_S3_ENDPOINT"), os.Getenv("FT_DEV_PASSWORD")
	ensure(len(pw) == 32)
	limits := media.Defaults()
	objects, e = objectstore.New(ctx, limits, end, "frametide", "frametide-local", pw)
	must(e)
	if os.Args[1] == "server" {
		client := s3.New(s3.Options{BaseEndpoint: &end, Region: "us-east-1", UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider("frametide-local", pw, ""), RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired})
		var files []string
		for _, name := range []string{"tail", "fast"} {
			data, e := os.ReadFile(".lab/" + name + ".mp4")
			must(e)
			for i := 0; i < 12; i++ {
				key := fmt.Sprintf("media/%s/%d.mp4", name, i)
				_, e = client.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String("frametide"), Key: &key, Body: bytes.NewReader(data), ContentType: aws.String("video/mp4")})
				must(e)
				files = append(files, key)
			}
		}
		http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<body style='margin:0;background:black'></body>")
		})
		http.HandleFunc("/urls", func(w http.ResponseWriter, r *http.Request) {
			urls := []string{}
			for _, k := range files {
				url, e := objects.GetURL(ctx, media.Asset{Upload: media.Upload{Kind: media.Source, Bucket: "frametide", ObjectKey: k}})
				must(e)
				urls = append(urls, url)
			}
			w.Header().Set("Cache-Control", "no-store")
			json.NewEncoder(w).Encode(urls)
		})
		srv := http.Server{Addr: os.Getenv("ADDR"), ReadHeaderTimeout: 5 * time.Second}
		fmt.Println("media ready")
		must(srv.ListenAndServe())
	} else {
		benchmark()
	}
}
