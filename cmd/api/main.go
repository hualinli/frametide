package main

import (
	"log/slog"
	"os"

	"frametide/internal/bootstrap"
)

func main() {
	if err := bootstrap.Run(); err != nil {
		slog.Error("API startup failed", "error", err)
		os.Exit(1)
	}
}
