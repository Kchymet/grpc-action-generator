# grpc-action-generator

A proto-first toolkit for building gRPC services in Go. It has two halves that
ship together:

1. **A code generator** — `protoc-gen-go-action`, a `buf`/`protoc` plugin that,
   for every RPC in your `.proto` files, emits a typed **Action** interface plus
   all the server wiring (registration, dispatch, forward-compat fallbacks).
2. **A thin runtime framework** — small library packages that the generated code
   and your `main()` depend on: server bootstrap, graceful shutdown, typed
   errors, request validation, panic recovery, and context helpers.

The authoritative design lives in [`docs/DESIGN.md`](docs/DESIGN.md). This README
is a quick start; defer to the design doc on any conflict.

## The Action concept

The central abstraction is the **Action**: one RPC maps to one self-contained,
dependency-injected, unit-testable handler with the idiomatic signature:

```go
Execute(ctx context.Context, req *Req) (*Resp, error)
```

Cross-cutting concerns (validation, error mapping, recovery, logging) live in the
runtime interceptor chain, **not** in your handler — so an Action stays a pure
function of its inputs. An Action depends only on the generated message types,
`pkg/apperr`, and `pkg/actionctx` — never on `pkg/runtime`. That keeps handlers
unit-testable with plain Go: construct, call `Execute`, assert. No server, no
network, no gRPC mocks.

## Quick start

### 1. Define the service — `proto/user/v1/user.proto`

```proto
syntax = "proto3";
package user.v1;

import "buf/validate/validate.proto";

service UserService {
  rpc CreateUser(CreateUserRequest) returns (CreateUserResponse);
  rpc GetUser(GetUserRequest) returns (GetUserResponse);
}

message CreateUserRequest {
  string email = 1 [(buf.validate.field).string.email = true];
  string name  = 2 [(buf.validate.field).string.min_len = 1];
}
message CreateUserResponse { string id = 1; }
message GetUserRequest  { string id = 1 [(buf.validate.field).string.min_len = 1]; }
message GetUserResponse { string id = 1; string email = 2; string name = 3; }
```

### 2. Generate — `buf generate`

`buf.gen.yaml` runs three plugins into `gen/`:

```yaml
version: v2
plugins:
  - remote: buf.build/protocolbuffers/go        # user.pb.go      (messages)
    out: gen
    opt: [paths=source_relative]
  - remote: buf.build/grpc/go                    # user_grpc.pb.go (client/server stubs)
    out: gen
    opt: [paths=source_relative, require_unimplemented_servers=true]
  - local: ./bin/protoc-gen-go-action            # user_action.pb.go (Action ifaces + wiring)
    out: gen
    opt: [paths=source_relative]
```

Build the plugin first, then generate:

```sh
go build -o ./bin/protoc-gen-go-action ./cmd/protoc-gen-go-action
buf generate
```

This emits, per service: one `XxxAction` interface per RPC, a fluent
`XxxServiceBuilder` with one `WithRpc(action)` binder per RPC, an unexported
dispatcher that embeds `UnimplementedXxxServer`, and the registry surface
(`BindRpc(action)` constructors + an `init()` that registers the service into the
global `grpcaction` registry).

### 3. Implement an Action — the only code you own

```go
func (a *CreateUser) Execute(ctx context.Context, req *userv1.CreateUserRequest) (*userv1.CreateUserResponse, error) {
    log := actionctx.Logger(ctx) // typed helper, populated by the runtime
    id, err := a.store.Insert(ctx, req.GetEmail(), req.GetName())
    if errors.Is(err, ErrDuplicate) {
        return nil, apperr.AlreadyExists("user_exists", "email already registered").
            WithField("email", req.GetEmail()) // -> codes.AlreadyExists + ErrorInfo
    }
    if err != nil {
        return nil, apperr.Internal("insert_failed", err) // never leaks err to client
    }
    log.Info("user created", "id", id)
    return &userv1.CreateUserResponse{Id: id}, nil
}
```

### 4. Register — pick a surface

**Builder (primary, type-safe):**

```go
userv1.NewUserServiceBuilder().
    WithCreateUser(user.NewCreateUser(store)).
    WithGetUser(user.NewGetUser(store)).
    Register(srv.Registrar())          // .MustBindAll() to panic on unbound RPCs
```

**Registry (closure-free / bulk, used by fx):**

```go
grpcaction.RegisterAll(srv.Registrar(),
    userv1.BindCreateUser(user.NewCreateUser(store)),
    userv1.BindGetUser(user.NewGetUser(store)),
)
```

Both terminate in the **same dispatcher**. Any RPC left unbound returns
`codes.Unimplemented` at runtime — **never** a compile error — so adding an RPC
to the `.proto` is always safe for existing wiring.

### 5. Serve

```go
srv := runtime.New(
    runtime.WithAddr(":8080"),
    runtime.WithValidation(),   // protovalidate interceptor (validate before your code)
    runtime.WithErrorMapping(), // apperr -> status + google.rpc details
    runtime.WithReflection(),
    runtime.WithHealth(),
)
userv1.NewUserServiceBuilder(). /* ... */ .Register(srv.Registrar())
log.Fatal(srv.Serve(context.Background())) // signals + graceful drain
```

Panic recovery is always installed; `Serve(ctx)` blocks, while `Start(ctx)` /
`Stop(ctx)` split the lifecycle for managers like fx.

A complete worked example lives in [`examples/user/`](examples/user/).

## Optional: Uber FX integration (`grpcfx`)

FX is supported but never required. The helpers live in a **separate module**
(`./fx`, package `grpcfx`) so `go.uber.org/fx` never enters a non-fx user's
dependency graph. `grpcfx.Provide[T]`, `Register`, `Bind`, `RegisterAll`, and
`Server` wire actions through the same builder/registry and bind serve/drain to
the fx lifecycle. See `docs/DESIGN.md` §4.6 and `fx/grpcfx_test.go`.

## Hermetic testing (no ports, ever)

Testability is a first-class constraint. **Tests must never bind a TCP port** —
no `net.Listen("tcp", ...)`, no `:0`, no fixed ports. The full server stack runs
in-memory over `google.golang.org/grpc/test/bufconn`. The runtime accepts an
injected listener via `runtime.WithListener(net.Listener)`, and the shared
`pkg/grpctest` package wraps that into a one-line harness:

```go
h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
    user.Register(reg, store)            // builder or RegisterAll
}, runtime.WithErrorMapping())
client := userv1.NewUserServiceClient(h.ClientConn())
resp, err := client.CreateUser(ctx, &userv1.CreateUserRequest{Email: "a@b.co", Name: "A"})
// unbound RPCs return codes.Unimplemented; cleanup is automatic via t.Cleanup
```

`grpctest` also offers `Recording()` + `AssertRegistered(...)` for
registration assertions that don't need a live call. Run the whole suite with:

```sh
go test ./...            # core module
cd fx && go test ./...   # fx module
```

Everything is parallel-safe (`-count=1`, `-race` clean) and needs no external
services.

## What works vs deferred

**Works today (unary):** Action codegen (builder + registry surfaces over one
dispatcher with `Unimplemented` fallback), `runtime` server bootstrap with
functional options + graceful drain, `apperr` typed errors mapped to status +
`ErrorInfo`/`BadRequest` details, `protovalidate` validation interceptor, panic
recovery, error mapping, `actionctx` (logger / principal / request-id), the
`grpcaction` registry + `RegisterAll`, `grpctest` bufconn harness, and the
`grpcfx` fx helpers.

**Deferred:** streaming Actions (the three kinds — `docs/DESIGN.md` §4.5,
unary-first by decision Q4) and the opt-in observability modules
(logging/metrics/tracing interceptors — milestone 8). These are additive and do
not change the Action signature or generated code already shipped.

See [`docs/DESIGN.md`](docs/DESIGN.md) for the full architecture, decisions, and
milestones.
