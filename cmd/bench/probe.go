package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

type response struct {
	ID, State string
	Upload    string `json:"upload_url"`
	Video     string `json:"video_id"`
	Asset     struct{ ID string }
	Version   int64
	Items     []struct{ ID string }
}

func call(actor int, method, path string, in any) response {
	var data []byte
	if in != nil {
		var err error
		data, err = json.Marshal(in)
		check(err)
	}
	req, err := http.NewRequest(method, "http://127.0.0.1:28080/api/v1"+path, bytes.NewReader(data))
	check(err)
	req.Header.Set("Authorization", "Bearer "+tokens[actor])
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", uuid.NewString())
	res, err := client.Do(req)
	check(err)
	defer res.Body.Close()
	var body struct {
		Code int
		Data response
	}
	check(json.NewDecoder(res.Body).Decode(&body))
	if res.StatusCode >= 300 || body.Code != 0 {
		panic(fmt.Sprintf("%s %d code %d", path, res.StatusCode, body.Code))
	}
	return body.Data
}
func probe() {
	sessions()
	fmt.Println("probe,iteration,ms")
	for i := range 100 {
		u := id(500 + i)
		v := id(500 + i)
		var before, cur bool
		read := func() bool {
			check(db.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM video_likes WHERE user_id=$1 AND video_id=$2)", u, v).Scan(&cur))
			return cur
		}
		before = read()
		method := "PUT"
		if before {
			method = "DELETE"
		}
		t := time.Now()
		call(500+i, method, fmt.Sprintf("/videos/%d/like", v), nil)
		for read() == before {
			if time.Since(t) > 5*time.Second {
				panic("projection timeout")
			}
			time.Sleep(10 * time.Millisecond)
		}
		fmt.Printf("like,%d,%.2f\n", i, time.Since(t).Seconds()*1000)
	}
	data, err := os.ReadFile(".bench/" + scale + "/clip.mp4")
	check(err)
	for j, owner := range []int{80, 0} {
		viewer := 20 + j
		call(viewer, "PUT", fmt.Sprintf("/users/%d/follow", id(owner)), nil)
		feed := func() response { return call(viewer, "GET", "/feed/following?limit=20", nil) }
		feed()
		t := time.Now()
		grant := call(owner, "POST", "/media/uploads", map[string]any{"request_id": uuid.NewString(), "size": len(data)})
		if !strings.HasPrefix(grant.Upload, "http://127.0.0.1:29000/") {
			panic("unexpected upload host")
		}
		put, err := http.NewRequest("PUT", grant.Upload, bytes.NewReader(data))
		check(err)
		put.Header.Set("If-None-Match", "*")
		put.Header.Set("Content-Type", "video/mp4")
		res, err := client.Do(put)
		check(err)
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != 200 {
			panic(res.StatusCode)
		}
		path := "/media/" + grant.Asset.ID
		call(owner, "POST", path+"/confirm", nil)
		var target string
		for {
			state := call(owner, "GET", path, nil)
			if state.State == "ready" {
				target = state.Video
				break
			}
			if state.State == "failed" || time.Since(t) > time.Minute {
				panic(state.State)
			}
			time.Sleep(200 * time.Millisecond)
		}
		fmt.Printf("upload_ready,%d,%.2f\n", owner, time.Since(t).Seconds()*1000)
		video := "/videos/" + target
		draft := call(owner, "GET", video, nil)
		start := time.Now()
		call(owner, "POST", video+"/publish", map[string]any{"version": draft.Version, "title": "bench publish", "visibility": "public", "description": "probe"})
		for {
			rows := feed().Items
			if len(rows) > 0 && rows[0].ID == target {
				break
			}
			if time.Since(start) > 10*time.Second {
				panic("visibility timeout")
			}
			time.Sleep(100 * time.Millisecond)
		}
		fmt.Printf("publish_visible,%d,%.2f\n", owner, time.Since(start).Seconds()*1000)
	}
}
