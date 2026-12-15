package monitor

import (
	"context"
	"errors"
	"testing"

	"github.com/redis/go-redis/v9"
)

type serverError string

func (e serverError) Error() string { return string(e) }
func (serverError) RedisError()     {}

func TestRedisResults(t *testing.T) {
	ctx := t.Context()
	m := New()
	for _, tc := range []struct {
		command string
		err     error
	}{
		{"hello", nil}, {"client", errors.New("capability probe")}, {"get", redis.Nil},
		{"evalsha", serverError("NOSCRIPT script not cached")},
		{"del", nil}, {"unknown_private_key", errors.New("network unavailable")},
	} {
		hook := m.ProcessHook(func(context.Context, redis.Cmder) error { return tc.err })
		if err := hook(ctx, redis.NewCmd(ctx, tc.command, "secret")); err != tc.err {
			t.Fatal("changed command result")
		}
	}
	metrics, err := m.Registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	expected := map[string]bool{"get/miss": true, "evalsha/script_miss": true, "del/ok": true, "other/error": true}
	for _, family := range metrics {
		if family.GetName() != "frametide_redis_command_duration_seconds" {
			continue
		}
		for _, metric := range family.Metric {
			key := metric.Label[0].GetValue() + "/" + metric.Label[1].GetValue()
			if !expected[key] || metric.Histogram.GetSampleCount() != 1 {
				t.Errorf("unexpected metric %s", key)
			}
			delete(expected, key)
		}
	}
	if len(expected) != 0 {
		t.Errorf("missing series: %v", expected)
	}
}
