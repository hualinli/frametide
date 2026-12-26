package main

import (
	"context"
	"flag"
	"fmt"
	"frametide/internal/bootstrap"
	"os"
	"time"
)

func main() {
	if len(os.Args) < 3 || os.Args[1] != "dlq" {
		fmt.Fprintln(os.Stderr, "frametide-admin dlq list|inspect|replay|ignore|reset --source kafka|outbox [--id ID]")
		os.Exit(2)
	}
	flags := flag.NewFlagSet("dlq", flag.ExitOnError)
	source := flags.String("source", "", "kafka or outbox")
	id := flags.String("id", "", "dead letter ID")
	flags.Parse(os.Args[3:])
	if flags.NArg() != 0 {
		flags.Usage()
		os.Exit(2)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := bootstrap.RunAdmin(ctx, *source, os.Args[2], *id, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
