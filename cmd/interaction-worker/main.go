package main

import (
	"context"
	"flag"
	"frametide/internal/platform/tracing"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"frametide/internal/bootstrap"
)

func main() {
	stopTrace, err := tracing.Setup("interaction-worker")
	if err != nil {
		slog.Error("trace setup failed", "error", err)
		os.Exit(1)
	}
	defer stopTrace()
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	target := flag.String("target", "video", "video or comment")
	flag.Parse()
	if err := bootstrap.RunInteractionWorker(ctx, *target); err != nil {
		slog.Error("worker startup failed", "error", err)
		os.Exit(1)
	}
}
