package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"porv/internal/evaluation"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(evaluation.Command(ctx, os.Args[1:]))
}
