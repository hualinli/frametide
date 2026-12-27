package main

import (
	"context"
	"frametide/internal/platform/tracing"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"frametide/internal/bootstrap"
)

func main() {
	stopTrace, err := tracing.Setup("relay")
	if err != nil {
		slog.Error("trace setup failed", "error", err)
		os.Exit(1)
	}
	defer stopTrace()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := bootstrap.RunRelay(ctx); err != nil {
		slog.Error("relay startup failed", "error", err)
		os.Exit(1)
	}
}
