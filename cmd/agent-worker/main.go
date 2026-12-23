package main

import (
	"context"
	"devpool/internal/runner"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if e := runner.Share(ctx, os.Args[1:]); e != nil {
		log.Fatal(e)
	}
}
