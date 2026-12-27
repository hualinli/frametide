package monitor

import (
	"context"
	"errors"
	"frametide/internal/platform/tracing"
	"go.opentelemetry.io/otel/trace"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
)

type queryStart struct{}

// TraceQueryStart and TraceQueryEnd implement pgx.QueryTracer. Never retain SQL or arguments.
func (m *Metrics) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if trace.SpanFromContext(ctx).IsRecording() {
		ctx, _ = tracing.Start(ctx, "postgres.query")
	}
	return context.WithValue(ctx, queryStart{}, time.Now())
}

func (m *Metrics) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	start, ok := ctx.Value(queryStart{}).(time.Time)
	if !ok {
		return
	}
	result := "ok"
	if data.Err != nil {
		result = "error"
	}
	if s := trace.SpanFromContext(ctx); s.IsRecording() {
		s.End()
	}
	m.sqlDuration.WithLabelValues(result).Observe(time.Since(start).Seconds())
}

func (m *Metrics) DialHook(next redis.DialHook) redis.DialHook { return next }

func (m *Metrics) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		start := time.Now()
		if trace.SpanFromContext(ctx).IsRecording() {
			var s trace.Span
			ctx, s = tracing.Start(ctx, "redis."+cmd.Name())
			defer s.End()
		}
		err := next(ctx, cmd)
		// Restrict labels even when callers use Do with an arbitrary command.
		command := cmd.Name()
		switch command {
		case "hello", "client", "auth":
			// Exclude connection setup, including optional capability probes.
			return err
		case "evalsha", "eval", "del", "ping", "get", "set":
		default:
			command = "other"
		}
		m.recordRedis(command, start, err)
		return err
	}
}

func (m *Metrics) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		start := time.Now()
		if trace.SpanFromContext(ctx).IsRecording() {
			var s trace.Span
			ctx, s = tracing.Start(ctx, "redis.pipeline")
			defer s.End()
		}
		err := next(ctx, cmds)
		if len(cmds) > 0 && cmds[0].Name() == "client" {
			return err
		}
		m.recordRedis("pipeline", start, err)
		return err
	}
}

func (m *Metrics) recordRedis(command string, start time.Time, err error) {
	result := "ok"
	switch {
	case errors.Is(err, redis.Nil):
		result = "miss"
	case redis.HasErrorPrefix(err, "NOSCRIPT"):
		result = "script_miss"
	case err != nil:
		result = "error"
	}
	m.redisDuration.WithLabelValues(command, result).Observe(time.Since(start).Seconds())
}
