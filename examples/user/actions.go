package user

import (
	"context"
	"errors"

	"google.golang.org/grpc"

	userv1 "github.com/kchymet/grpc-action-generator/gen/user/v1"
	"github.com/kchymet/grpc-action-generator/pkg/actionctx"
	"github.com/kchymet/grpc-action-generator/pkg/apperr"
)

// CreateUser implements the generated userv1.CreateUserAction. It depends only
// on its injected Store — no server, no gRPC internals — so it unit-tests as a
// plain function.
type CreateUser struct {
	store *Store
}

// NewCreateUser constructs a CreateUser action.
func NewCreateUser(store *Store) *CreateUser { return &CreateUser{store: store} }

// Execute creates a user and returns its id.
func (a *CreateUser) Execute(ctx context.Context, req *userv1.CreateUserRequest) (*userv1.CreateUserResponse, error) {
	log := actionctx.Logger(ctx)

	id, err := a.store.Insert(ctx, req.GetEmail(), req.GetName())
	if errors.Is(err, ErrDuplicate) {
		return nil, apperr.AlreadyExists("user_exists", "email already registered").
			WithField("email", req.GetEmail())
	}
	if err != nil {
		return nil, apperr.Internal("insert_failed", err)
	}
	log.Info("user created", "id", id)
	return &userv1.CreateUserResponse{Id: id}, nil
}

// GetUser implements the generated userv1.GetUserAction.
type GetUser struct {
	store *Store
}

// NewGetUser constructs a GetUser action.
func NewGetUser(store *Store) *GetUser { return &GetUser{store: store} }

// Execute fetches a user by id.
func (a *GetUser) Execute(ctx context.Context, req *userv1.GetUserRequest) (*userv1.GetUserResponse, error) {
	r, err := a.store.Get(ctx, req.GetId())
	if errors.Is(err, ErrNotFound) {
		return nil, apperr.NotFound("user_not_found", "no such user").
			WithField("id", req.GetId())
	}
	if err != nil {
		return nil, apperr.Internal("get_failed", err)
	}
	return &userv1.GetUserResponse{Id: r.ID, Email: r.Email, Name: r.Name}, nil
}

// Register wires both actions onto the generated UserService dispatcher via the
// type-safe builder. Shared by main() and the hermetic e2e test so they
// register identically.
func Register(reg grpc.ServiceRegistrar, store *Store) {
	userv1.NewUserServiceBuilder().
		WithCreateUser(NewCreateUser(store)).
		WithGetUser(NewGetUser(store)).
		Register(reg)
}
