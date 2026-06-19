package runtime

import (
	"context"
	"net"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

// dialBufconn returns a *grpc.ClientConn wired to the given bufconn listener.
func dialBufconn(t *testing.T, lis *bufconn.Listener) *grpc.ClientConn {
	t.Helper()
	cc, err := grpc.NewClient(
		"passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithInsecure(),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return cc
}

// TestStartServesOverBufconn proves that New(WithListener(lis)).Start serves and
// that a client dialed over the same in-memory listener reaches a registered
// service — entirely hermetic, no TCP port bound.
func TestStartServesOverBufconn(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)
	srv := New(WithListener(lis), WithHealth())

	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t.Cleanup(func() {
		stopCtx, stopCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer stopCancel()
		if err := srv.Stop(stopCtx); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})

	client := healthpb.NewHealthClient(dialBufconn(t, lis))
	resp, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("health check: %v", err)
	}
	if got := resp.GetStatus(); got != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("status = %v, want SERVING", got)
	}
}

// TestUnregisteredServiceUnimplemented confirms the server is fully wired: calling
// a service that was never registered yields codes.Unimplemented rather than a
// transport error.
func TestUnregisteredServiceUnimplemented(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)
	srv := New(WithListener(lis))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Health was not enabled, so the Health service is unregistered.
	client := healthpb.NewHealthClient(dialBufconn(t, lis))
	_, err := client.Check(ctx, &healthpb.HealthCheckRequest{})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("code = %v, want Unimplemented", status.Code(err))
	}
}

// TestRegistrarReturnsServer verifies the Registrar hook hands back the live
// *grpc.Server that generated registration code attaches to.
func TestRegistrarReturnsServer(t *testing.T) {
	t.Parallel()

	srv := New()
	if srv.Registrar() == nil {
		t.Fatal("Registrar returned nil")
	}
	if _, ok := srv.Registrar().(*grpc.Server); !ok {
		t.Fatalf("Registrar is %T, want *grpc.Server", srv.Registrar())
	}
}

// TestStartTwiceFails ensures Start is not silently re-entrant.
func TestStartTwiceFails(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)
	srv := New(WithListener(lis))
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Stop(context.Background()) })

	if err := srv.Start(context.Background()); err == nil {
		t.Fatal("second Start: want error, got nil")
	}
}

// TestServeReturnsOnContextCancel exercises the blocking Serve path and its
// graceful drain on context cancellation.
func TestServeReturnsOnContextCancel(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)
	srv := New(WithListener(lis), WithReflection())

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ctx) }()

	// Give Serve a moment to start, then cancel.
	cancel()

	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancel")
	}
}
