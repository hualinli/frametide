package response

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/ut"

	"frametide/internal/apperr"
)

func TestErrorContract(t *testing.T) {
	seen := map[int]bool{}
	for public, status := range statuses {
		if public.Code == 0 || seen[public.Code] || public.Message == "" {
			t.Fatalf("bad public error: %+v", public)
		}
		seen[public.Code] = true
		t.Run(fmt.Sprint(public.Code), func(t *testing.T) {
			assertFailure(t, fmt.Errorf("private cause: %w", public), status, public.Code)
		})
	}
	assertFailure(t, errors.New("private cause"), 500, 10000)
	assertFailure(t, &apperr.Error{Code: 11001, Message: "private cause"}, 500, 10000)
	assertFailure(t, context.DeadlineExceeded, 504, 10007)
}

func assertFailure(t *testing.T, err error, status, code int) {
	t.Helper()
	h := server.New()
	h.GET("/", func(_ context.Context, c *app.RequestContext) {
		Fail(c, err)
		if !c.IsAborted() || Code(c) != code {
			t.Errorf("expected aborted request with code %d", code)
		}
	})
	w := ut.PerformRequest(h.Engine, "GET", "/", nil)
	var got Envelope
	if json.Unmarshal(w.Body.Bytes(), &got) != nil || w.Code != status || got.Code != code || got.Data != nil ||
		!strings.Contains(w.Body.String(), `"data":null`) || strings.Contains(w.Body.String(), "private cause") {
		t.Errorf("unexpected response: %d %s", w.Code, w.Body.String())
	}
	if code == 11006 && w.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Error("missing bearer challenge")
	}
	if code == 10003 && w.Header().Get("Retry-After") != "1" {
		t.Error("missing retry hint")
	}
}
