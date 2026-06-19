// Package grpcfx provides optional Uber FX helpers for wiring Actions onto a
// runtime.Server. The helpers are generic and reusable: a single set of
// functions covers every action interface, so there is no generated fx code.
//
// grpcfx lives in its own Go module so that go.uber.org/fx never enters the
// dependency graph of teams that do not import it. It imports uber fx under its
// natural name; app code needs no import aliases (grpcfx != fx).
//
// Two registration styles are supported, mirroring the generated surfaces:
//
//	// Style A — type-safe builder via a Register closure:
//	grpcfx.Provide[userv1.CreateUserAction](user.NewCreateUser),
//	grpcfx.Register(func(reg grpc.ServiceRegistrar, a userv1.CreateUserAction) {
//	    userv1.NewUserServiceBuilder().WithCreateUser(a).Register(reg)
//	}),
//
//	// Style B — closure-free registry layer:
//	grpcfx.Provide[userv1.CreateUserAction](user.NewCreateUser),
//	grpcfx.Bind(userv1.BindCreateUser),
//	grpcfx.RegisterAll(),
//
// Both styles terminate in the same dispatcher and runtime.Server as a plain
// main(); fx is purely a wiring choice.
package grpcfx

import (
	"go.uber.org/fx"
	"google.golang.org/grpc"

	"github.com/kchymet/grpc-action-generator/pkg/grpcaction"
	"github.com/kchymet/grpc-action-generator/pkg/runtime"
)

// bindingsGroup is the value-group tag that connects Bind (which provides into
// it) with RegisterAll (which collects it). It must match on both ends.
const bindingsGroup = `group:"grpcaction.bindings"`

// Provide registers an action constructor in the fx container, exposed as the
// action interface T. The constructor's own dependencies are injected by fx.
//
// It is generic so one function covers every action interface — no codegen. For
// example, Provide[userv1.CreateUserAction](user.NewCreateUser) makes the
// *user.CreateUser returned by the constructor resolvable as a
// userv1.CreateUserAction wherever fx needs one.
func Provide[T any](constructor any) fx.Option {
	return fx.Provide(fx.Annotate(constructor, fx.As(new(T))))
}

// Register binds actions resolved from the container onto a service via the
// type-safe builder. It is sugar over fx.Invoke: fx supplies the
// grpc.ServiceRegistrar and the action interfaces the closure names, and the
// closure wires them through the generated builder.
//
// Use this when you want the builder's compile-time safety. buildAndRegister is
// any function fx can invoke; conventionally
// func(reg grpc.ServiceRegistrar, a SomeAction, ...).
func Register(buildAndRegister any) fx.Option {
	return fx.Invoke(buildAndRegister)
}

// Bind provides a generated BindRpc constructor into the shared value group that
// RegisterAll collects. The binding's action dependency is injected by fx — one
// line per action, no per-service closure.
//
// bindConstructor is a generated constructor such as userv1.BindCreateUser:
// func(SomeAction) grpcaction.Binding. fx injects the SomeAction argument and
// the resulting grpcaction.Binding joins the "grpcaction.bindings" group.
func Bind(bindConstructor any) fx.Option {
	return fx.Provide(fx.Annotate(bindConstructor, fx.ResultTags(bindingsGroup)))
}

// RegisterAll is the single terminal invoke that collects every binding provided
// via Bind and registers all services in one shot through
// grpcaction.RegisterAll. Include it exactly once when using the closure-free
// (Style B) path.
func RegisterAll() fx.Option {
	return fx.Invoke(func(reg grpc.ServiceRegistrar, in registerAllIn) error {
		return grpcaction.RegisterAll(reg, in.Bindings...)
	})
}

// registerAllIn collects the provided bindings value group for RegisterAll.
type registerAllIn struct {
	fx.In
	Bindings []grpcaction.Binding `group:"grpcaction.bindings"`
}

// Server provides a *runtime.Server and a grpc.ServiceRegistrar into the
// container and binds the server's lifecycle to fx: Start is invoked on fx
// start (it serves in the background) and Stop performs a graceful drain on fx
// stop.
//
// The provided grpc.ServiceRegistrar is the server's registrar, so Register /
// RegisterAll wire onto the same server that fx runs.
func Server(opts ...runtime.Option) fx.Option {
	return fx.Options(
		fx.Provide(func() *runtime.Server { return runtime.New(opts...) }),
		fx.Provide(func(s *runtime.Server) grpc.ServiceRegistrar { return s.Registrar() }),
		fx.Invoke(func(lc fx.Lifecycle, s *runtime.Server) {
			lc.Append(fx.Hook{OnStart: s.Start, OnStop: s.Stop})
		}),
	)
}
