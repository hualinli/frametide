package main

import (
	"frametide/internal/platform/tracing"
	"log/slog"
	"os"

	"frametide/internal/bootstrap"
)

func main() {
	stopTrace, err := tracing.Setup("api")
	if err != nil {
		slog.Error("trace setup failed", "error", err)
		os.Exit(1)
	}
	defer stopTrace()
	if err := bootstrap.Run(); err != nil {
		slog.Error("API startup failed", "error", err)
		os.Exit(1)
	}
}
