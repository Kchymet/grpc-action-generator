// Package grpctest is the shared bufconn testing harness. It lets the toolkit's
// own packages and downstream user apps exercise the full server stack
// in-memory — no TCP ports, no flakes, parallel-safe — and assert on service
// registration without even making a call.
//
// New spins up a runtime.Server over an in-memory bufconn listener, registers
// services via the supplied closure, starts it, and dials a *grpc.ClientConn
// back over the same bufconn. Everything is torn down via t.Cleanup.
//
// Recording returns a fake grpc.ServiceRegistrar that captures RegisterService
// calls so wiring can be asserted with AssertRegistered without a live server.
package grpctest

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/kchymet/grpc-action-generator/pkg/runtime"
)

// bufSize is the in-memory bufconn buffer size. 1 MiB comfortably covers test
// payloads without forcing flow-control round-trips.
const bufSize = 1024 * 1024

// Harness owns an in-memory runtime.Server and a client connection dialed to it
// over bufconn. Obtain one with New; it cleans itself up via t.Cleanup, and
// Close may be called early.
type Harness struct {
	tb     testing.TB
	srv    *runtime.Server
	lis    *bufconn.Listener
	conn   *grpc.ClientConn
	closed bool
}

// New spins up a runtime.Server over a bufconn listener, registers services via
// register, starts serving, and dials a client connection back over the same
// bufconn. The returned Harness is cleaned up automatically when the test ends;
// it may also be closed early with Close.
//
// No TCP port is ever bound: the runtime is constructed with
// runtime.WithListener(bufconnListener), and the client dials through the
// listener's in-memory dialer.
func New(t testing.TB, register func(reg grpc.ServiceRegistrar), opts ...runtime.Option) *Harness {
	t.Helper()

	lis := bufconn.Listen(bufSize)
	srv := runtime.New(append(opts, runtime.WithListener(lis))...)

	if register != nil {
		register(srv.Registrar())
	}

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("grpctest: start server: %v", err)
	}

	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		_ = srv.Stop(context.Background())
		t.Fatalf("grpctest: dial bufconn: %v", err)
	}

	h := &Harness{tb: t, srv: srv, lis: lis, conn: conn}
	t.Cleanup(h.Close)
	return h
}

// ClientConn returns a *grpc.ClientConn connected to the harness server over
// bufconn. Construct a generated client (e.g. userv1.NewUserServiceClient) with
// it and call RPCs directly.
func (h *Harness) ClientConn() *grpc.ClientConn {
	return h.conn
}

// Close tears down the client connection and gracefully stops the server. It is
// idempotent and is registered as a t.Cleanup by New.
func (h *Harness) Close() {
	if h == nil || h.closed {
		return
	}
	h.closed = true
	if h.conn != nil {
		_ = h.conn.Close()
	}
	if h.srv != nil {
		_ = h.srv.Stop(context.Background())
	}
	if h.lis != nil {
		_ = h.lis.Close()
	}
}
