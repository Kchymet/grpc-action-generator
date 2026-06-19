package grpcfx_test

import (
	"context"
	"net"
	"testing"

	"go.uber.org/fx"
	"go.uber.org/fx/fxtest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	grpcfx "github.com/kchymet/grpc-action-generator/fx"
	userv1 "github.com/kchymet/grpc-action-generator/gen/user/v1"
	"github.com/kchymet/grpc-action-generator/pkg/runtime"
)

// fakeCreateUser is a plain action: construct, call Execute, assert. It needs no
// server or mocks, which is exactly the property grpcfx wiring must preserve.
type fakeCreateUser struct{ id string }

func newFakeCreateUser() *fakeCreateUser { return &fakeCreateUser{id: "user-123"} }

func (a *fakeCreateUser) Execute(_ context.Context, req *userv1.CreateUserRequest) (*userv1.CreateUserResponse, error) {
	return &userv1.CreateUserResponse{Id: a.id}, nil
}

// dial returns a client connection that rides the in-memory bufconn listener —
// no TCP port is ever bound.
func dial(t *testing.T, lis *bufconn.Listener) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(
		"passthrough:///bufconn",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return lis.DialContext(ctx)
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("dial bufconn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// TestStyleA_BuilderRegister proves Provide + Register + Server wire a working
// in-memory call through the fx graph using the type-safe builder closure.
func TestStyleA_BuilderRegister(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)

	app := fxtest.New(t,
		grpcfx.Provide[userv1.CreateUserAction](newFakeCreateUser),
		grpcfx.Register(func(reg grpc.ServiceRegistrar, a userv1.CreateUserAction) {
			userv1.NewUserServiceBuilder().WithCreateUser(a).Register(reg)
		}),
		grpcfx.Server(runtime.WithListener(lis)),
	)

	app.RequireStart()
	defer app.RequireStop()

	client := userv1.NewUserServiceClient(dial(t, lis))

	resp, err := client.CreateUser(context.Background(), &userv1.CreateUserRequest{
		Email: "a@b.co",
		Name:  "A",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if resp.GetId() != "user-123" {
		t.Fatalf("CreateUser id = %q, want %q", resp.GetId(), "user-123")
	}

	// GetUser was never bound: forward-compat means Unimplemented, not a panic.
	if _, err := client.GetUser(context.Background(), &userv1.GetUserRequest{Id: "x"}); status.Code(err) != codes.Unimplemented {
		t.Fatalf("unbound GetUser: got code %v, want Unimplemented", status.Code(err))
	}
}

// TestStyleB_RegistryRegisterAll proves the closure-free path: Provide + Bind +
// RegisterAll + Server wire a working in-memory call through the fx graph.
func TestStyleB_RegistryRegisterAll(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)

	app := fxtest.New(t,
		grpcfx.Provide[userv1.CreateUserAction](newFakeCreateUser),
		grpcfx.Bind(userv1.BindCreateUser),
		grpcfx.RegisterAll(),
		grpcfx.Server(runtime.WithListener(lis)),
	)

	app.RequireStart()
	defer app.RequireStop()

	client := userv1.NewUserServiceClient(dial(t, lis))

	resp, err := client.CreateUser(context.Background(), &userv1.CreateUserRequest{
		Email: "c@d.co",
		Name:  "C",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if resp.GetId() != "user-123" {
		t.Fatalf("CreateUser id = %q, want %q", resp.GetId(), "user-123")
	}
}

// TestServer_ProvidesRegistrar confirms Server exposes *runtime.Server and a
// grpc.ServiceRegistrar into the container and binds the lifecycle (start/stop
// succeed) without any registered services.
func TestServer_ProvidesRegistrar(t *testing.T) {
	t.Parallel()

	lis := bufconn.Listen(1024 * 1024)

	var (
		srv *runtime.Server
		reg grpc.ServiceRegistrar
	)
	app := fxtest.New(t,
		grpcfx.Server(runtime.WithListener(lis)),
		fx.Populate(&srv, &reg),
	)

	app.RequireStart()
	defer app.RequireStop()

	if srv == nil {
		t.Fatal("Server did not provide a *runtime.Server")
	}
	if reg == nil {
		t.Fatal("Server did not provide a grpc.ServiceRegistrar")
	}
}
