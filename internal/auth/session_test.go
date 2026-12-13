package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestSessionErrors(t *testing.T) {
	ctx := t.Context()
	client := redis.NewClient(&redis.Options{})
	client.Close() // No network. Valid tokens should surface the client error.
	s := NewSessions(client, time.Minute, time.Hour)
	token := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	for _, invalid := range []string{"", "short", token + "=", strings.Repeat("!", len(token))} {
		if _, err := s.Resolve(ctx, invalid); !errors.Is(err, ErrInvalidSession) {
			t.Fatalf("malformed token returned %v", err)
		}
	}
	if _, err := s.Resolve(ctx, token); err == nil || errors.Is(err, ErrInvalidSession) {
		t.Fatalf("Redis failure misclassified as %v", err)
	}
	if err := s.Revoke(ctx, token); err == nil {
		t.Fatal("logout reported success with Redis unavailable")
	}
	if got, err := s.Create(ctx, 1); err == nil || got != "" {
		t.Fatal("login returned a token with Redis unavailable")
	}
}

func TestRedisSessions(t *testing.T) {
	url := os.Getenv("FT_TEST_REDIS_URL")
	if url == "" {
		t.Skip("set FT_TEST_REDIS_URL to run Redis session tests")
	}
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatal(err)
	}
	client := redis.NewClient(opts)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()

	const uid int64 = 9007199254740993 // Loses precision when converted to a Lua number.
	const idle, maxAge = 5 * time.Minute, 10 * time.Minute
	s := NewSessions(client, idle, maxAge)
	phone, err := s.Create(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Revoke(ctx, phone)
	laptop, err := s.Create(ctx, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Revoke(ctx, laptop)
	if phone == laptop || !validToken(phone) || !validToken(laptop) {
		t.Fatal("expected two independent 32-byte tokens")
	}

	// Simulate an almost idle session without sleeping through a full lifetime.
	key := sessionKey(phone)
	if err := client.PExpire(ctx, key, time.Minute).Err(); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Resolve(ctx, phone); err != nil || got != uid {
		t.Fatalf("resolve returned (%d, %v), want (%d, nil)", got, err, uid)
	}
	if ttl, err := client.PTTL(ctx, key).Result(); err != nil || ttl <= idle-time.Minute || ttl > idle {
		t.Fatalf("expected renewed idle TTL, got %v, %v", ttl, err)
	}
	// A later instance with longer configured lifetimes must honor the original cap.
	longer := NewSessions(client, time.Hour, 24*time.Hour)
	if _, err := longer.Resolve(ctx, phone); err != nil {
		t.Fatal(err)
	}
	if ttl, err := client.PTTL(ctx, key).Result(); err != nil || ttl <= idle || ttl > maxAge {
		t.Fatalf("expected original absolute deadline, got TTL %v, %v", ttl, err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := s.Resolve(ctx, laptop); err != nil && !errors.Is(err, ErrInvalidSession) {
				t.Errorf("concurrent session lookup: %v", err)
			}
		})
	}
	err = s.Revoke(ctx, laptop)
	wg.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, laptop); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("revoked session returned %v", err)
	}
	if err := s.Revoke(ctx, laptop); err != nil {
		t.Fatalf("repeat logout: %v", err)
	}
	if got, err := s.Resolve(ctx, phone); err != nil || got != uid {
		t.Fatalf("other device was affected: %d, %v", got, err)
	}
	if err := client.PExpire(ctx, key, 0).Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Resolve(ctx, phone); !errors.Is(err, ErrInvalidSession) {
		t.Fatalf("expired session returned %v", err)
	}
}
