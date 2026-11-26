// Command server serves the dashboard with the published results. It needs
// no arguments and listens on $PORT, which is how a hosting platform starts
// a web service. Run by hand it listens on localhost:8080, or on -addr.
//
// 'support-qa serve' is the same dashboard over your own judge runs.
package main

import (
	"context"
	"flag"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/nikolaiht/support-qa/internal/demo"
	"github.com/nikolaiht/support-qa/internal/web"
)

func main() {
	addr := flag.String("addr", listenAddress(os.Getenv("PORT")), "listen address")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, *addr, os.Stderr)
	stop()
	os.Exit(code)
}

// listenAddress is every interface on the port a host assigned, or this
// machine only when no port was assigned.
func listenAddress(port string) string {
	if port == "" {
		return "localhost:8080"
	}
	return ":" + port
}

func run(ctx context.Context, addr string, logs io.Writer) int {
	log := slog.New(slog.NewTextHandler(logs, nil))
	h, err := demo.Handler(log)
	if err != nil {
		log.Error("load the published results", "err", err)
		return 1
	}
	var lc net.ListenConfig
	ln, err := lc.Listen(ctx, "tcp", addr)
	if err != nil {
		log.Error("listen", "err", err)
		return 1
	}
	log.Info("serving the dashboard with the published results", "addr", ln.Addr().String())
	if err := web.Serve(ctx, ln, h, log); err != nil {
		log.Error("serve", "err", err)
		return 1
	}
	return 0
}
