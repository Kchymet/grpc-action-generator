package user_test

import (
	"context"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/kchymet/grpc-action-generator/examples/user"
	userv1 "github.com/kchymet/grpc-action-generator/gen/user/v1"
	"github.com/kchymet/grpc-action-generator/pkg/grpcaction"
	"github.com/kchymet/grpc-action-generator/pkg/grpctest"
	"github.com/kchymet/grpc-action-generator/pkg/runtime"
)

// TestUserService_EndToEnd proves the full pipeline hermetically: a real gRPC
// client call travels over an in-memory bufconn into the GENERATED dispatcher,
// runs a hand-written Action against the Store, and returns the expected
// response. No net.Listen, no TCP port.
func TestUserService_EndToEnd(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		user.Register(reg, store)
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	ctx := context.Background()

	created, err := client.CreateUser(ctx, &userv1.CreateUserRequest{
		Email: "ada@example.com",
		Name:  "Ada",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if created.GetId() == "" {
		t.Fatalf("CreateUser returned empty id")
	}
	t.Logf("CreateUser response: id=%q", created.GetId())

	got, err := client.GetUser(ctx, &userv1.GetUserRequest{Id: created.GetId()})
	if err != nil {
		t.Fatalf("GetUser: %v", err)
	}
	if got.GetId() != created.GetId() || got.GetEmail() != "ada@example.com" || got.GetName() != "Ada" {
		t.Fatalf("GetUser response = %+v, want id=%s email=ada@example.com name=Ada", got, created.GetId())
	}
	t.Logf("GetUser response: id=%q email=%q name=%q", got.GetId(), got.GetEmail(), got.GetName())
}

// TestUserService_UnboundReturnsUnimplemented proves forward-compatibility: a
// harness that binds only CreateUser answers Unimplemented for the unbound
// GetUser, with no compile-time break and no special-casing.
func TestUserService_UnboundReturnsUnimplemented(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		userv1.NewUserServiceBuilder().
			WithCreateUser(user.NewCreateUser(store)).
			Register(reg)
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	_, err := client.GetUser(context.Background(), &userv1.GetUserRequest{Id: "user-1"})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("unbound GetUser code = %v, want Unimplemented (err=%v)", status.Code(err), err)
	}
}

// TestUserService_RegistryPath proves the closure-free registry surface (§4.2)
// end to end and hermetically: generated BindCreateUser/BindGetUser bindings are
// fed to grpcaction.RegisterAll, which uses the registered ServiceDesc +
// dispatcher factory to wire the SAME dispatcher as the builder. A real client
// call over bufconn reaches the dispatcher and the hand-written Action.
func TestUserService_RegistryPath(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		if err := grpcaction.RegisterAll(reg,
			userv1.BindCreateUser(user.NewCreateUser(store)),
			userv1.BindGetUser(user.NewGetUser(store)),
		); err != nil {
			t.Fatalf("RegisterAll: %v", err)
		}
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	ctx := context.Background()

	created, err := client.CreateUser(ctx, &userv1.CreateUserRequest{
		Email: "lin@example.com",
		Name:  "Lin",
	})
	if err != nil {
		t.Fatalf("CreateUser via RegisterAll: %v", err)
	}
	got, err := client.GetUser(ctx, &userv1.GetUserRequest{Id: created.GetId()})
	if err != nil {
		t.Fatalf("GetUser via RegisterAll: %v", err)
	}
	if got.GetEmail() != "lin@example.com" || got.GetName() != "Lin" {
		t.Fatalf("GetUser response = %+v, want email=lin@example.com name=Lin", got)
	}
	t.Logf("RegisterAll path: CreateUser id=%q, GetUser email=%q name=%q",
		created.GetId(), got.GetEmail(), got.GetName())
}

// TestUserService_RegistryUnbound proves forward-compatibility on the registry
// path too: registering only the CreateUser binding leaves GetUser at
// Unimplemented via the embedded UnimplementedUserServiceServer.
func TestUserService_RegistryUnbound(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		if err := grpcaction.RegisterAll(reg,
			userv1.BindCreateUser(user.NewCreateUser(store)),
		); err != nil {
			t.Fatalf("RegisterAll: %v", err)
		}
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	_, err := client.GetUser(context.Background(), &userv1.GetUserRequest{Id: "x"})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("unbound GetUser code = %v, want Unimplemented (err=%v)", status.Code(err), err)
	}
}

// TestUserService_ErrorMapping proves the error-mapping interceptor turns an
// Action's typed apperr.Error into the right gRPC status code + ErrorInfo detail
// on the wire, hermetically. GetUser on an unknown id returns apperr.NotFound,
// which must surface as codes.NotFound with reason "user_not_found".
func TestUserService_ErrorMapping(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		user.Register(reg, store)
	}, runtime.WithErrorMapping())

	client := userv1.NewUserServiceClient(h.ClientConn())
	_, err := client.GetUser(context.Background(), &userv1.GetUserRequest{Id: "ghost"})

	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.NotFound {
		t.Fatalf("GetUser unknown id code = %v, want NotFound (err=%v)", status.Code(err), err)
	}
	var foundReason string
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			foundReason = info.GetReason()
		}
	}
	if foundReason != "user_not_found" {
		t.Fatalf("ErrorInfo reason = %q, want user_not_found (status=%v)", foundReason, st)
	}
	t.Logf("error-mapping: GetUser(ghost) -> code=%v reason=%q", st.Code(), foundReason)
}

// TestActions_Unit shows Actions are plain (ctx, req) -> (resp, err) funcs,
// unit-testable with no server or network at all.
func TestActions_Unit(t *testing.T) {
	t.Parallel()

	store := user.NewStore()
	resp, err := user.NewCreateUser(store).Execute(context.Background(), &userv1.CreateUserRequest{
		Email: "grace@example.com",
		Name:  "Grace",
	})
	if err != nil {
		t.Fatalf("CreateUser.Execute: %v", err)
	}
	if resp.GetId() == "" {
		t.Fatalf("empty id")
	}
}
