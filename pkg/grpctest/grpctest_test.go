package grpctest_test

import (
	"context"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	userv1 "github.com/kchymet/grpc-action-generator/gen/user/v1"
	"github.com/kchymet/grpc-action-generator/pkg/grpctest"
)

// createUser is a minimal inline Action used to prove the harness routes a real
// client call through the generated dispatcher to a bound action.
type createUser struct{}

func (createUser) Execute(_ context.Context, req *userv1.CreateUserRequest) (*userv1.CreateUserResponse, error) {
	return &userv1.CreateUserResponse{Id: "id-for-" + req.GetEmail()}, nil
}

func TestNew_RoutesCallToBoundAction(t *testing.T) {
	t.Parallel()

	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		userv1.NewUserServiceBuilder().
			WithCreateUser(createUser{}).
			Register(reg)
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	resp, err := client.CreateUser(context.Background(), &userv1.CreateUserRequest{
		Email: "a@b.co",
		Name:  "A",
	})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if got, want := resp.GetId(), "id-for-a@b.co"; got != want {
		t.Fatalf("id = %q, want %q", got, want)
	}
}

func TestNew_UnboundMethodReturnsUnimplemented(t *testing.T) {
	t.Parallel()

	// Bind only CreateUser; GetUser is left unbound and must degrade to
	// codes.Unimplemented via the embedded UnimplementedUserServiceServer.
	h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
		userv1.NewUserServiceBuilder().
			WithCreateUser(createUser{}).
			Register(reg)
	})

	client := userv1.NewUserServiceClient(h.ClientConn())
	_, err := client.GetUser(context.Background(), &userv1.GetUserRequest{Id: "x"})
	if status.Code(err) != codes.Unimplemented {
		t.Fatalf("GetUser code = %v, want Unimplemented (err=%v)", status.Code(err), err)
	}
}

func TestRecording_AssertRegistered(t *testing.T) {
	t.Parallel()

	reg, rec := grpctest.Recording()
	userv1.NewUserServiceBuilder().
		WithCreateUser(createUser{}).
		Register(reg)

	grpctest.AssertRegistered(t, rec, "user.v1.UserService", "CreateUser", "GetUser")

	if got := rec.Services(); len(got) != 1 || got[0] != "user.v1.UserService" {
		t.Fatalf("Services() = %v, want [user.v1.UserService]", got)
	}
}
