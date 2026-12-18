package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"frametide/internal/bootstrap"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := bootstrap.RunInteractionWorker(ctx); err != nil {
		slog.Error("worker startup failed", "error", err)
		os.Exit(1)
	}
}
