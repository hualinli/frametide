package middleware

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/text/unicode/norm"

	"frametide/internal/apperr"
	"frametide/internal/httpapi/response"
	"frametide/internal/platform/admission"
	"frametide/internal/platform/ratelimit"
)

type Guard struct {
	IPFactor int
	limits   *ratelimit.Limiter
	memory   *admission.Memory
	ordinary chan struct{}
	classes  map[string]chan struct{}
	rejected *prometheus.CounterVec
}

func NewGuard(l *ratelimit.Limiter, m *admission.Memory, reg prometheus.Registerer, total, heavy, sse int) *Guard {
	g := &Guard{limits: l, memory: m, ordinary: make(chan struct{}, total), classes: map[string]chan struct{}{}, rejected: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "frametide_admission_rejections_total", Help: "Requests rejected by admission stage."}, []string{"stage", "rule"})}
	for k, n := range map[string]int{"heavy": heavy, "sse": sse, "image": 8, "auth": 8, "upload": 16, "logout": 8} {
		g.classes[k] = make(chan struct{}, n)
	}
	reg.MustRegister(g.rejected)
	return g
}
func (g *Guard) deny(c *app.RequestContext, stage, rule string, err error) {
	g.rejected.WithLabelValues(stage, rule).Inc()
	c.Header("Cache-Control", "no-store")
	response.Fail(c, err)
}
func (g *Guard) allow(ctx context.Context, c *app.RequestContext, name, id string, r, burst int, shared bool) bool {
	if g.IPFactor > 1 && (name == "ip" || name == "report" || name == "login" || name == "register") {
		r *= g.IPFactor
		burst *= g.IPFactor
	}
	wait, err := g.limits.Allow(ctx, ratelimit.Rule{Name: name, PerSecond: r, Burst: burst, Shared: shared}, id)
	if err != nil {
		g.deny(c, "dependency", name, apperr.Unavailable)
		return false
	}
	if wait > 0 {
		c.Header("Retry-After", strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		g.deny(c, "rate", name, apperr.Busy)
		return false
	}
	return true
}
func classify(method, path string) string {
	switch {
	case path == "/auth/logout":
		return "logout"
	case path == "/auth/register" || path == "/auth/login":
		return "auth"
	case path == "/media/:id/events":
		return "sse"
	case method == "PUT" && (path == "/videos/:id/cover" || path == "/me/avatar"):
		return "image"
	case method == "POST" && strings.HasPrefix(path, "/media/"):
		return "upload"
	case strings.HasPrefix(path, "/feed/") || path == "/interactions" || method == "GET" && strings.Contains(path, "/comments"):
		return "heavy"
	}
	return "ordinary"
}
func take(ch chan struct{}) bool {
	select {
	case ch <- struct{}{}:
		return true
	default:
		return false
	}
}

const guardKey = "admission.guard"

// Enter runs before authentication. Use the peer address, never an untrusted forwarded header.
func (g *Guard) Enter(ctx context.Context, c *app.RequestContext) {
	method, path := requestMeta(c)
	path = strings.TrimPrefix(path, "/api/v1")
	class := classify(method, path)
	if class != "logout" && class != "sse" {
		if !take(g.ordinary) {
			g.deny(c, "concurrency", "ordinary", apperr.Overloaded)
			return
		}
		defer func() { <-g.ordinary }()
	}
	if ch := g.classes[class]; ch != nil {
		if !take(ch) {
			g.deny(c, "concurrency", class, apperr.Overloaded)
			return
		}
		defer func() { <-ch }()
	}
	if class == "logout" {
		c.Next(ctx)
		return
	}
	ip, _, err := net.SplitHostPort(c.RemoteAddr().String())
	if err != nil {
		ip = "unknown"
	}
	if !g.allow(ctx, c, "ip", ip, 300, 600, false) {
		return
	}
	if (class == "auth" || strings.HasSuffix(path, "/like") || path == "/users/:id/follow" || method == "POST" && (path == "/media/uploads" || strings.HasSuffix(path, "/publish") || strings.HasSuffix(path, "/comments"))) && !g.memory.Allow() {
		g.deny(c, "memory", "state", apperr.Overloaded)
		return
	}
	switch path {
	case "/auth/register":
		if !g.allow(ctx, c, "register", ip, 1, 24, true) {
			return
		}
	case "/auth/login":
		if !g.allow(ctx, c, "login", ip, 5, 30, true) {
			return
		}
	case "/playback/events":
		if !g.allow(ctx, c, "report", ip, 50, 100, false) {
			return
		}
	}
	c.Set(guardKey, g)
	c.Next(ctx)
}
func (g *Guard) Account(ctx context.Context, c *app.RequestContext, name string) bool {
	name = strings.TrimSpace(name)
	if len(name) > 512 {
		response.Fail(c, apperr.InvalidCredentials)
		return false
	}
	digest := sha256.Sum256([]byte(strings.ToLower(norm.NFC.String(strings.TrimSpace(name)))))
	return g.allow(ctx, c, "account", fmt.Sprintf("%x", digest), 1, 10, true)
}

func allowActor(ctx context.Context, c *app.RequestContext, actor int64) bool {
	v, ok := c.Get(guardKey)
	if !ok {
		return true
	}
	g := v.(*Guard)
	id := strconv.FormatInt(actor, 10)
	method, path := requestMeta(c)
	path = strings.TrimPrefix(path, "/api/v1")
	if !g.allow(ctx, c, "user", id, 80, 160, false) {
		return false
	}
	switch {
	case strings.HasSuffix(path, "/like"):
		return g.allow(ctx, c, "like", id, 15, 30, false)
	case path == "/users/:id/follow":
		return g.allow(ctx, c, "follow", id, 3, 16, true)
	case method == "POST" && path == "/videos/:id/comments":
		return g.allow(ctx, c, "comment", id, 2, 12, true)
	case method == "POST" && path == "/media/uploads":
		return g.allow(ctx, c, "upload", id, 1, 12, true)
	case method == "POST" && path == "/videos/:id/publish":
		return g.allow(ctx, c, "publish", id, 1, 8, true)
	case path == "/playback/events":
		return g.allow(ctx, c, "watch", id, 10, 20, false)
	case strings.HasPrefix(path, "/feed/"):
		return g.allow(ctx, c, "feed", id, 12, 24, false)
	}
	return true
}
