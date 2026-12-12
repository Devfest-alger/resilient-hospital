// Command simulator breaks the running demo hospitals on purpose and shows
// what happens, live (#120). Demo only: it refuses to start unless its
// configuration says demo: true, and it listens on 127.0.0.1 only.
//
//	go run ./cmd/simulator -config demo/simulator/simulator.yaml
//
// See docs/simulator.md for the API.
package main

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/Devfest-alger/resilient-hospital/internal/simulator"
)

func main() {
	path := flag.String("config", "demo/simulator/simulator.yaml", "the simulator's configuration file")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := simulator.Run(ctx, *path, simulator.Podman{}, func(a net.Addr) {
		fmt.Printf("Simulator on http://%s (this computer only). Events: http://%s/api/events\n", a, a)
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "simulator:", err)
		os.Exit(1)
	}
}
