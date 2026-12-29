package main

import (
	"context"
	"github.com/RinoPaw/Reinor/internal/upgrade"
	"log"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	if len(os.Args) < 2 {
		log.Fatal("usage: supervisor ABSOLUTE_DIR [child arguments...]")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := upgrade.Run(ctx, os.Args[1], os.Args[2:]); err != nil {
		log.Fatal(err)
	}
}
