package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"porv/internal/checkout"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	os.Exit(checkout.Command(ctx, os.Args[1:]))
}
