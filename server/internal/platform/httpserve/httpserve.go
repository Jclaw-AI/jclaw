package httpserve

import (
	"context"
	"errors"
	"github.com/Jclaw-AI/jclaw/server/internal/platform/etagjson"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	ReadHeaderTimeout = 10 * time.Second
	IdleTimeout       = 120 * time.Second

	ShutdownGrace = 15 * time.Second

	LongLivedDrain = 3 * time.Second
)

func NewServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           etagjson.InvalidateSharedOnWrite(handler),
		ReadHeaderTimeout: ReadHeaderTimeout,
		IdleTimeout:       IdleTimeout,
	}
}

func ListenAndServe(name, addr string, handler http.Handler) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return Serve(ctx, name, listener, NewServer(addr, handler), ShutdownGrace)
}

func Serve(ctx context.Context, name string, listener net.Listener, server *http.Server, grace time.Duration) error {
	baseCtx, cancelBase := context.WithCancel(context.Background())
	defer cancelBase()
	server.BaseContext = func(net.Listener) context.Context { return baseCtx }

	serveErr := make(chan error, 1)
	go func() { serveErr <- server.Serve(listener) }()
	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}
	log.Printf("%s: shutting down, waiting up to %s for in-flight requests", name, grace)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	drain := time.AfterFunc(min(LongLivedDrain, grace), cancelBase)
	defer drain.Stop()
	if err := server.Shutdown(shutdownCtx); err != nil {

		_ = server.Close()
		return err
	}
	return nil
}
