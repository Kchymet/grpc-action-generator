// Package runtime provides the gRPC server bootstrap: listener setup, grpc.Server
// construction, interceptor chain assembly, health and reflection registration,
// signal handling, and graceful drain. It exposes a blocking Serve(ctx) for
// plain main() plus split Start(ctx)/Stop(ctx) for lifecycle managers like fx.
//
// The exported surface here is the shared contract other packages build on.
package runtime

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"os/signal"
	"sync"
	"syscall"

	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"

	"github.com/kchymet/grpc-action-generator/pkg/interceptor"
)

// defaultAddr is the TCP listen address used when neither WithAddr nor
// WithListener is supplied.
const defaultAddr = ":8080"

// Server wraps a grpc.Server together with its listener and assembled options.
type Server struct {
	addr         string
	listener     net.Listener
	validation   bool
	errorMapping bool
	reflection   bool
	health       bool

	logger     *slog.Logger
	unaryInts  []grpc.UnaryServerInterceptor
	streamInts []grpc.StreamServerInterceptor
	grpcServer *grpc.Server
	healthSrv  *health.Server

	mu       sync.Mutex
	serveErr chan error // receives the result of the background Serve
	started  bool
}

// Option configures a Server via the functional-options pattern.
type Option func(*Server)

// WithAddr sets the TCP listen address (e.g. ":8080"). Ignored when a listener
// is injected via WithListener.
func WithAddr(addr string) Option {
	return func(s *Server) { s.addr = addr }
}

// WithListener injects a pre-built net.Listener (e.g. a bufconn listener) for the
// server to serve on instead of dialing a TCP address. This is the hook that lets
// pkg/grpctest exercise the full stack in-memory with no port binding.
func WithListener(l net.Listener) Option {
	return func(s *Server) { s.listener = l }
}

// WithValidation enables the protovalidate request-validation interceptor.
//
// The interceptor itself lives in pkg/interceptor and is wired here during the
// Iterate phase; for now this records intent and is otherwise harmless.
func WithValidation() Option {
	return func(s *Server) { s.validation = true }
}

// WithErrorMapping enables the apperr -> gRPC status mapping interceptor.
//
// The interceptor itself lives in pkg/interceptor and is wired here during the
// Iterate phase; for now this records intent and is otherwise harmless.
func WithErrorMapping() Option {
	return func(s *Server) { s.errorMapping = true }
}

// WithReflection enables the gRPC server reflection service.
func WithReflection() Option {
	return func(s *Server) { s.reflection = true }
}

// WithHealth enables the gRPC health-checking service.
func WithHealth() Option {
	return func(s *Server) { s.health = true }
}

// WithLogger sets the slog.Logger used for lifecycle logging. Defaults to
// slog.Default().
func WithLogger(l *slog.Logger) Option {
	return func(s *Server) { s.logger = l }
}

// New constructs a Server and its underlying grpc.Server, assembling the
// interceptor chain and registering optional reflection/health services.
func New(opts ...Option) *Server {
	s := &Server{addr: defaultAddr}
	for _, opt := range opts {
		opt(s)
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}

	// Assemble the unary interceptor chain, outermost first. Recovery always
	// guards the chain; error mapping and validation are gated by their options.
	// Any interceptors registered directly on the Server run innermost.
	chain := []grpc.UnaryServerInterceptor{interceptor.Recovery()}
	if s.errorMapping {
		chain = append(chain, interceptor.ErrorMapping())
	}
	if s.validation {
		chain = append(chain, interceptor.Validation())
	}
	chain = append(chain, s.unaryInts...)

	var serverOpts []grpc.ServerOption
	if len(chain) > 0 {
		serverOpts = append(serverOpts, grpc.ChainUnaryInterceptor(chain...))
	}
	if len(s.streamInts) > 0 {
		serverOpts = append(serverOpts, grpc.ChainStreamInterceptor(s.streamInts...))
	}

	s.grpcServer = grpc.NewServer(serverOpts...)

	if s.health {
		s.healthSrv = health.NewServer()
		healthpb.RegisterHealthServer(s.grpcServer, s.healthSrv)
		s.healthSrv.SetServingStatus("", healthpb.HealthCheckResponse_SERVING)
	}
	if s.reflection {
		reflection.Register(s.grpcServer)
	}

	return s
}

// Registrar returns the grpc.ServiceRegistrar that generated registration code
// attaches services to. It is the underlying *grpc.Server.
func (s *Server) Registrar() grpc.ServiceRegistrar {
	return s.grpcServer
}

// resolveListener returns the injected listener if present, otherwise binds a
// fresh TCP listener on the configured address.
func (s *Server) resolveListener() (net.Listener, error) {
	if s.listener != nil {
		return s.listener, nil
	}
	return net.Listen("tcp", s.addr)
}

// Serve binds the listener and blocks, serving until ctx is cancelled or a
// SIGINT/SIGTERM arrives, then performs a graceful drain. It returns the first
// non-nil of the serve error or the drain error.
func (s *Server) Serve(ctx context.Context) error {
	lis, err := s.resolveListener()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	serveErr := make(chan error, 1)
	go func() {
		s.logger.Info("grpc server serving", "addr", lis.Addr().String())
		serveErr <- s.grpcServer.Serve(lis)
	}()

	select {
	case err := <-serveErr:
		// Serve returned on its own (listener closed / fatal error).
		return ignoreServerStopped(err)
	case <-ctx.Done():
		s.logger.Info("grpc server shutting down", "reason", ctx.Err())
		s.gracefulStop(context.Background())
		// Drain the serve goroutine.
		return ignoreServerStopped(<-serveErr)
	}
}

// Start binds the listener and begins serving in the background, returning once
// the listener is bound (so bind failures surface synchronously). Pair with Stop.
func (s *Server) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return errors.New("runtime: server already started")
	}

	lis, err := s.resolveListener()
	if err != nil {
		return err
	}
	s.serveErr = make(chan error, 1)
	s.started = true

	go func() {
		s.logger.Info("grpc server serving", "addr", lis.Addr().String())
		s.serveErr <- s.grpcServer.Serve(lis)
	}()

	return nil
}

// Stop gracefully drains in-flight RPCs and shuts the server down. If ctx
// expires first the drain is escalated to a hard stop.
func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	serveErr := s.serveErr
	started := s.started
	s.mu.Unlock()

	s.gracefulStop(ctx)

	if !started || serveErr == nil {
		return nil
	}
	return ignoreServerStopped(<-serveErr)
}

// gracefulStop attempts a GracefulStop bounded by ctx; if ctx is done before the
// drain completes it forces a hard Stop. Safe to call once per server.
func (s *Server) gracefulStop(ctx context.Context) {
	if s.healthSrv != nil {
		s.healthSrv.Shutdown()
	}

	done := make(chan struct{})
	go func() {
		s.grpcServer.GracefulStop()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Warn("graceful drain timed out, forcing stop", "reason", ctx.Err())
		s.grpcServer.Stop()
		<-done
	}
}

// ignoreServerStopped normalises grpc.ErrServerStopped (the expected result of a
// GracefulStop) to nil.
func ignoreServerStopped(err error) error {
	if errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}
