# grpc-action-generator — Design

**Status:** Approved — all §8 decisions resolved; ready to implement (milestone 1)
**Last updated:** 2026-06-19

## 1. Summary

A proto-first toolkit for building gRPC services in Go. It has two halves that
ship together:

1. **A code generator** (`protoc-gen-go-action`) — a `protoc`/`buf` plugin that,
   for every RPC in your `.proto` files, emits a typed **Action** interface plus
   all the server wiring (registration, dispatch, completeness checks).
2. **A thin runtime framework** — small library packages that the generated code
   and your `main()` depend on: server bootstrap, graceful shutdown, typed
   errors, request validation, and context helpers.

The central abstraction is the **Action**: one RPC maps to one self-contained,
dependency-injected, unit-testable handler with the idiomatic signature
`Execute(ctx, *Req) (*Resp, error)`. Cross-cutting concerns live in the runtime,
not in your handler, so an Action stays a pure function of its inputs.

### Non-goals (for v1)
- REST/JSON gateway, OpenAPI, or any non-gRPC transport. (Possible later;
  explicitly out of scope now.)
- A new IDL. `.proto` + `buf` is the source of truth, full stop.
- A batteries-included observability stack. Logging/metrics/tracing are
  **opt-in modules**, never wired in by default.

## 2. Goals & value proposition

We are not replacing `protoc-gen-go` / `protoc-gen-go-grpc`; we sit on top of
them. The two pains we eliminate:

**Boilerplate reduction.** You never again hand-write: the `XxxServer` struct,
the per-method dispatch, server construction, listener setup, health service,
reflection registration, graceful shutdown, or `main()`. The generator + runtime
own all of it.

**Business-logic ergonomics.** Writing the actual handler is pleasant:
- Each Action is its own type with constructor-injected dependencies.
- Requests are validated (protovalidate/CEL) *before* your code runs.
- You return typed domain errors; the runtime maps them to gRPC status codes
  and `google.rpc` error details.
- `ctx` carries a logger, deadline, and (optionally) an authenticated principal,
  fetched via typed helpers — no `context.Value` string keys in your code.
- Actions are testable with plain Go: construct, call `Execute`, assert. No
  server, no network, no mocks of gRPC internals.

## 3. Developer experience (the target)

What a developer writes and runs, end to end.

**a) Define the service** — `proto/user/v1/user.proto`:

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

**b) Generate** — `buf generate`. Produces `user.pb.go` (messages),
`user_grpc.pb.go` (stubs), and our `user_action.pb.go`:

```go
// generated — user_action.pb.go (sketch)
package userv1

type CreateUserAction interface {
    Execute(ctx context.Context, req *CreateUserRequest) (*CreateUserResponse, error)
}
type GetUserAction interface {
    Execute(ctx context.Context, req *GetUserRequest) (*GetUserResponse, error)
}

// Builder: incrementally bind actions onto the service. Any RPC left unbound
// falls back to codes.Unimplemented at runtime (never a compile error), so
// adding a new RPC to the .proto is always safe — existing wiring keeps
// compiling, and the new method returns Unimplemented until you bind it.
func NewUserServiceBuilder() *UserServiceBuilder { /* ... */ }

func (b *UserServiceBuilder) WithCreateUser(a CreateUserAction) *UserServiceBuilder { /* ... */ }
func (b *UserServiceBuilder) WithGetUser(a GetUserAction) *UserServiceBuilder       { /* ... */ }

// Register attaches the dispatcher to a grpc.ServiceRegistrar. MustBindAll is
// an optional startup assertion for teams that *want* completeness enforced
// (see §4.2).
func (b *UserServiceBuilder) Register(reg grpc.ServiceRegistrar) { /* ... */ }
func (b *UserServiceBuilder) MustBindAll() *UserServiceBuilder    { /* ... */ }

// Registry layer (closure-free / bulk registration; see §4.2): one binding
// constructor per RPC, plus a generic registry keyed by service name.
func BindCreateUser(a CreateUserAction) grpcaction.Binding { /* ... */ }
func BindGetUser(a GetUserAction) grpcaction.Binding       { /* ... */ }
```

**c) Implement an Action** — handwritten, the only code you actually own:

```go
package user

type CreateUser struct {
    store Store // injected dependency
}

func NewCreateUser(store Store) *CreateUser { return &CreateUser{store: store} }

func (a *CreateUser) Execute(ctx context.Context, req *userv1.CreateUserRequest) (*userv1.CreateUserResponse, error) {
    log := actionctx.Logger(ctx) // typed helper, populated by the runtime

    id, err := a.store.Insert(ctx, req.GetEmail(), req.GetName())
    if errors.Is(err, ErrDuplicate) {
        // typed error → runtime maps to codes.AlreadyExists + ErrorInfo detail
        return nil, apperr.AlreadyExists("user_exists", "email already registered").
            WithField("email", req.GetEmail())
    }
    if err != nil {
        return nil, apperr.Internal("insert_failed", err) // never leaks err to client
    }
    log.Info("user created", "id", id)
    return &userv1.CreateUserResponse{Id: id}, nil
}
```

**d) Wire `main()`** — minimal, mostly dependency construction:

```go
func main() {
    store := newStore(...)

    srv := runtime.New(
        runtime.WithAddr(":8080"),
        runtime.WithValidation(),          // protovalidate interceptor
        runtime.WithErrorMapping(),        // apperr -> status
        runtime.WithReflection(),
        runtime.WithHealth(),
        // logging/metrics/tracing modules are opt-in here, off by default
    )

    userv1.NewUserServiceBuilder().
        WithCreateUser(user.NewCreateUser(store)).
        WithGetUser(user.NewGetUser(store)).
        Register(srv.Registrar())

    log.Fatal(srv.Serve(context.Background())) // handles signals + graceful drain
}
```

## 4. Architecture

### 4.1 Generation pipeline

```
.proto ──buf──▶ protoc-gen-go        ──▶ *.pb.go        (messages)
            ├─▶ protoc-gen-go-grpc   ──▶ *_grpc.pb.go   (client/server stubs)
            └─▶ protoc-gen-go-action ──▶ *_action.pb.go (Action ifaces + wiring)   ← we build this
```

`protoc-gen-go-action` is a standard `CodeGeneratorRequest`→`CodeGeneratorResponse`
plugin (built on `google.golang.org/protobuf/compiler/protogen`). It reads the
same descriptors as the other plugins and emits code that *depends on* their
output (same package, references the generated message + `XxxServer` types).

Per service it generates two complementary registration surfaces (§4.2):
- one Action interface per RPC (signature depends on streaming kind, see §4.5);
- a fluent `XxxServiceBuilder` with one `WithRpc(action)` binder per RPC — the
  primary, type-safe path;
- an unexported dispatcher that embeds `UnimplementedXxxServer` and routes each
  bound method to its action (falling back to Unimplemented when unbound);
- one `BindRpc(action) grpcaction.Binding` constructor per RPC plus a generated
  `init()` that registers the service's `ServiceDesc` + dispatcher factory into
  the global registry — the closure-free / bulk path used by `grpcfx`.

### 4.2 Server builder & forward-compatibility

The generator emits **two complementary registration surfaces** over the same
dispatcher: a fluent **builder** (primary, type-safe) and a **registry layer**
(closure-free, for bulk/fx wiring). Both share one design goal: **adding an RPC
to a `.proto` must never break an existing server.** Old wiring keeps compiling;
the new method simply answers `Unimplemented` until someone binds an action.

#### Builder (primary, type-safe)

This leans on a guarantee gRPC already gives us. `protoc-gen-go-grpc` emits
`UnimplementedXxxServer` whose methods return `codes.Unimplemented`. Our
dispatcher embeds it, so any method we don't override (or any bound slot left
nil) degrades to the standard Unimplemented response — no special-casing.

```go
// generated
type userServiceDispatcher struct {
    userv1.UnimplementedUserServiceServer        // forward-compat fallback
    createUser CreateUserAction
    getUser    GetUserAction
}

func (d *userServiceDispatcher) CreateUser(ctx context.Context, req *CreateUserRequest) (*CreateUserResponse, error) {
    if d.createUser == nil {
        return d.UnimplementedUserServiceServer.CreateUser(ctx, req) // codes.Unimplemented
    }
    return d.createUser.Execute(ctx, req)
}
// GetUser analogous.

type UserServiceBuilder struct {
    d        userServiceDispatcher
    required bool
}

func NewUserServiceBuilder() *UserServiceBuilder { return &UserServiceBuilder{} }

func (b *UserServiceBuilder) WithCreateUser(a CreateUserAction) *UserServiceBuilder { b.d.createUser = a; return b }
func (b *UserServiceBuilder) WithGetUser(a GetUserAction) *UserServiceBuilder       { b.d.getUser = a; return b }

func (b *UserServiceBuilder) Register(reg grpc.ServiceRegistrar) {
    if b.required {
        if missing := b.unbound(); len(missing) > 0 {
            panic(fmt.Sprintf("UserService: unbound actions: %v", missing))
        }
    }
    userv1.RegisterUserServiceServer(reg, &b.d)
}
```

**Properties this buys us**

- *Safe proto evolution.* Regenerate after adding `rpc DeleteUser(...)`: the
  builder gains a `WithDeleteUser(...)` method and the dispatcher a new field.
  Code that never calls it is unaffected and still compiles. Default runtime
  behavior for the new method is a clean `Unimplemented`, which is exactly what a
  rolling deploy / older client expects.
- *Incremental bring-up.* Stand a service up with one action bound and fill in
  the rest over time — useful for scaffolding and for splitting work.
- *Opt-in strictness.* `MustBindAll()` flips `required`, turning unbound methods
  into a **startup panic** at `Register` time. Teams that prefer
  fail-fast-on-incomplete get it without sacrificing the forward-compatible
  default. (We deliberately make this a runtime assertion, not a compile error,
  so it never blocks proto evolution — you choose when to enforce.)

This replaces the earlier "all actions required as struct fields" idea outright;
forward-compatibility was judged more valuable than compile-time completeness,
and `MustBindAll()` recovers the latter for those who want it.

#### Registry layer (closure-free / bulk)

The builder is great when you bind a known set of actions in one place. For
DI-driven wiring — especially fx value groups — naming every action in a
per-service closure is boilerplate. So the generator *also* emits a registry
layer over the **same dispatcher**, decoupling "make a binding" from "register":

```go
// pkg/grpcaction (framework) — DI-agnostic, no fx dependency
type Binding struct {
    Service string                 // fully-qualified service name
    Apply   func(dispatcher any)   // sets one action slot on its dispatcher
}

// generated init() per service: register ServiceDesc + a dispatcher factory
func init() {
    grpcaction.Register("user.v1.UserService",
        &userv1.UserService_ServiceDesc,
        func() any { return &userServiceDispatcher{} })
}

// generated per RPC: a binding constructor (deps come via the action it takes)
func BindCreateUser(a CreateUserAction) grpcaction.Binding {
    return grpcaction.Binding{
        Service: "user.v1.UserService",
        Apply:   func(d any) { d.(*userServiceDispatcher).createUser = a },
    }
}

// framework: group bindings by service, build each dispatcher, register once
func grpcaction.RegisterAll(reg grpc.ServiceRegistrar, bindings ...Binding) error
```

`RegisterAll` groups the bindings by `Service`, calls the registered factory to
make each dispatcher, applies each binding's `Apply`, and `reg.RegisterService`s
it. Unbound methods still embed `Unimplemented`, so **forward-compatibility is
identical to the builder path** — a new RPC just means one more optional
`BindRpc` you may or may not supply.

The cost is the honest tradeoff from the registration decision: `Apply` uses a
type assertion and the factory lives in a global registry, so this path trades a
little compile-time safety for closure-free, uniform registration. The builder
remains the type-safe default; the registry exists for bulk/DI callers.

**fx uses Provide for bindings, Invoke for registration.** A binding is a value
others collect, so it is `fx.Provide`d into a value group; `RegisterAll` is the
single terminal `fx.Invoke` that consumes the whole group. (An `fx.Invoke`
cannot contribute to a value group — only `Provide`d results can — so the
direction is forced.) Wiring details in §4.6.

### 4.3 Runtime packages (the framework)

| Package            | Responsibility |
|--------------------|----------------|
| `pkg/runtime`      | Server bootstrap: listener, `grpc.Server`, interceptor chain assembly, health, reflection, signal handling, graceful drain. Functional-options API. Exposes both a blocking `Serve(ctx)` (for plain `main`) and split `Start(ctx)`/`Stop(ctx)` (for lifecycle managers like fx). |
| `pkg/apperr`       | Typed error model: constructors per code class (`NotFound`, `Invalid`, `Internal`, …), structured fields, mapping to `*status.Status` + `google.rpc.ErrorInfo`/`BadRequest` details. Hides internal errors from clients. |
| `pkg/actionctx`    | Typed context accessors: `Logger`, `Deadline`, `PrincipalFromContext` (auth — named so to avoid colliding with the `Principal` type), request id. Set by interceptors, read by actions. |
| `pkg/interceptor`  | Reusable unary/stream interceptors: validation, error mapping, recovery, and opt-in logging/metrics/tracing modules. |
| `grpcfx` (`./fx`, separate module) | **Optional** Uber FX helpers: generic `Provide[T]` / `Register` / `Bind` / `RegisterAll` / `Server` convenience functions to provide and register action structs via fx. Own `go.mod`; `go.uber.org/fx` never reaches the core path. See §4.6. |
| `pkg/grpcaction`   | DI-agnostic registry behind the closure-free path: `Binding`, the service registry (`ServiceDesc` + dispatcher factory), and `RegisterAll`. Used by `grpcfx` but fx-free itself. |

The split matters: an **Action depends only on the generated types + `apperr` +
`actionctx`** — never on `runtime`. That keeps handlers unit-testable without
spinning up a server.

### 4.4 Error model

Actions return ordinary `error`. The error-mapping interceptor:
- `*apperr.Error` → its declared `codes.Code` + attaches `ErrorInfo{reason, metadata}`
  (and `BadRequest` field violations when present);
- validation failures → `InvalidArgument` + `BadRequest` details (from protovalidate);
- anything else → `Internal`, logged server-side, generic message to the client.

`apperr` constructors map roughly: `Invalid→InvalidArgument`,
`NotFound→NotFound`, `AlreadyExists→AlreadyExists`, `Permission→PermissionDenied`,
`Unauthenticated→Unauthenticated`, `Conflict→Aborted`, `Internal→Internal`,
`Unavailable→Unavailable`, `DeadlineExceeded` passthrough.

### 4.5 Streaming (open design point)

Unary is the simple case above. The three streaming kinds need distinct
generated interfaces. Proposed signatures:

```go
// server streaming
Execute(ctx context.Context, req *Req, stream runtime.ServerStream[*Resp]) error
// client streaming
Execute(ctx context.Context, stream runtime.ClientStream[*Req]) (*Resp, error)
// bidi
Execute(ctx context.Context, stream runtime.BiStream[*Req, *Resp]) error
```

`runtime.ServerStream[T]` etc. are thin generic wrappers over the grpc stream so
actions stay decoupled from `grpc.ServerStream`. Validation on streamed messages
and error mapping mid-stream are the tricky bits — deferred to milestone 6 (Q4,
resolved unary-first).

### 4.6 Optional: Uber FX integration (`grpcfx`)

**FX is supported but never required.** The core path — builder + `runtime`
(§3) — has zero dependency on `go.uber.org/fx`. There is **no generated fx
code**. Instead, the toolkit ships a small library of generic convenience
functions, package **`grpcfx`**, that let users *provide* their action structs
and *register* them onto a service through fx. The helpers are reusable and work
with any action; nothing about them is service-specific.

`grpcfx` lives in its **own Go module** (`github.com/kchymet/grpc-action-generator/fx`,
a separate `go.mod` in `./fx/`), so `go.uber.org/fx` only enters the dependency
graph of teams that import it — never the core toolkit's users (Q7). It imports
uber fx under its natural name; app code needs no import aliases.

**The library** (module `…/fx`, package `grpcfx`):

```go
// Provide registers an action constructor in the container, exposed as the
// action interface T. The constructor's own dependencies are injected by fx.
// Generic — one function covers every action interface, no codegen.
func Provide[T any](constructor any) fx.Option {
    return fx.Provide(fx.Annotate(constructor, fx.As(new(T))))
}

// Register binds actions resolved from the container onto a service via the
// type-safe builder. Sugar over fx.Invoke: fx supplies the registrar and the
// action interfaces the closure names, and the closure wires them through the
// generated builder. Use this when you want the builder's compile-time safety.
func Register(buildAndRegister any) fx.Option {
    return fx.Invoke(buildAndRegister)
}

// --- closure-free path (registry layer, §4.2) ---

// Bind PROVIDES a generated BindRpc constructor into the shared value group.
// The binding's action dependency is injected by fx. One line per action, no
// per-service closure.
func Bind(bindConstructor any) fx.Option {
    return fx.Provide(fx.Annotate(bindConstructor,
        fx.ResultTags(`group:"grpcaction.bindings"`)))
}

// RegisterAll is the single terminal INVOKE that collects every provided
// binding and registers all services in one shot (grpcaction.RegisterAll).
func RegisterAll() fx.Option {
    return fx.Invoke(func(reg grpc.ServiceRegistrar, in struct {
        fx.In
        Bindings []grpcaction.Binding `group:"grpcaction.bindings"`
    }) error {
        return grpcaction.RegisterAll(reg, in.Bindings...)
    })
}

// Server provides *runtime.Server + grpc.ServiceRegistrar into the container and
// binds serve/drain to the fx lifecycle (Start in a goroutine, Stop graceful).
func Server(opts ...runtime.Option) fx.Option {
    return fx.Options(
        fx.Provide(func() *runtime.Server { return runtime.New(opts...) }),
        fx.Provide(func(s *runtime.Server) grpc.ServiceRegistrar { return s.Registrar() }),
        fx.Invoke(func(lc fx.Lifecycle, s *runtime.Server) {
            lc.Append(fx.Hook{OnStart: s.Start, OnStop: s.Stop})
        }),
    )
}
```

**App assembly with fx** — the alternative to the plain `main()` in §3d:

```go
import (
    "go.uber.org/fx"                                    // uber fx, natural name
    grpcfx "github.com/kchymet/grpc-action-generator/fx" // this toolkit's helpers
)

func main() {
    fx.New(
        fx.Provide(newStore), // your own dependencies

        // --- Style A: type-safe builder via a Register closure ---
        grpcfx.Provide[userv1.CreateUserAction](user.NewCreateUser),
        grpcfx.Provide[userv1.GetUserAction](user.NewGetUser),
        grpcfx.Register(func(reg grpc.ServiceRegistrar,
            a userv1.CreateUserAction, b userv1.GetUserAction) {
            userv1.NewUserServiceBuilder().WithCreateUser(a).WithGetUser(b).Register(reg)
        }),

        // --- Style B: closure-free registry (pick A *or* B) ---
        //   grpcfx.Provide[userv1.CreateUserAction](user.NewCreateUser),
        //   grpcfx.Provide[userv1.GetUserAction](user.NewGetUser),
        //   grpcfx.Bind(userv1.BindCreateUser),  // Provide binding into the group
        //   grpcfx.Bind(userv1.BindGetUser),
        //   grpcfx.RegisterAll(),                // one Invoke registers everything

        grpcfx.Server(
            runtime.WithAddr(":8080"),
            runtime.WithValidation(),
            runtime.WithErrorMapping(),
        ),
    ).Run()
}
```

Adding an RPC under Style B is a single new `grpcfx.Bind(...)` line — no closure
to touch. Under Style A you add one `With…` call. Either way, omitting it leaves
the method at `Unimplemented`, never a compile break.

Why this shape:

- **Generic, not generated.** `Provide[T]` replaces the per-service
  `AsXxxAction` helper from earlier drafts — one library function for every
  action interface. The generated core (`*_action.pb.go`) stays entirely
  fx-free; `go.uber.org/fx` enters the build only through the separate `grpcfx`
  module.
- **Forward-compat is automatic.** Both styles terminate in the same dispatcher
  (§4.2). Add an RPC and you add one `With…`/`Bind` line — or don't, leaving the
  method at `Unimplemented`. No optional-field structs or container trickery:
  *not binding a method is already safe*.
- **Same endpoints as plain `main`.** Both styles end in the identical
  dispatcher + `runtime.Server` as §3d. fx is purely a wiring choice — it
  changes neither your Actions nor the generated code.
- **Isolation.** `grpcfx` is its own module (`…/fx`), so non-fx users never pull
  `go.uber.org/fx` transitively (Q7).

### 4.7 Testability (first-class requirement)

Testability is a primary design constraint, not an afterthought. Three rules:

**1. Hermetic — no port binding in tests, ever.** Tests must not `net.Listen` on
a TCP port (no `:0`, no fixed ports → no flakes, no parallelism collisions, no
sandbox failures). The full server stack is exercised in-memory over
`google.golang.org/grpc/test/bufconn`. To make that possible the runtime accepts
an injected listener:

```go
// pkg/runtime
func WithListener(l net.Listener) Option   // inject any net.Listener (e.g. bufconn)
// New(WithListener(lis)) makes Serve/Start use lis instead of dialing a TCP addr.
```

**2. Every component is fully tested in isolation.** Each package ships its own
hermetic tests: `apperr` (code/detail mapping), `actionctx` (accessors),
`grpcaction` (registry + `RegisterAll`), `interceptor` (validation/error/recovery
via a unary chain, no network), and the generated dispatcher/builder (bind →
dispatch → Unimplemented fallback). Actions themselves are plain
`(ctx, req)→(resp, err)` funcs, unit-test with no harness at all.

The **generator** is covered by *compatibility tests*, not golden-file tests
(`internal/gen/*_test.go`). They compile fixture protos fully in-process
(`bufbuild/protocompile` — no `protoc`, no network), run the plugin, and assert
behavioral/structural guarantees rather than diffing exact bytes: the output is
valid Go, exposes the expected Action/builder/registry surface, skips streaming
RPCs cleanly, emits the Unimplemented fallback, and — the load-bearing one —
that adding an RPC or a service to a `.proto` is a **backward-compatible
superset** of the previously generated API (no exported declaration is dropped
or altered). Byte-exact goldens are deliberately avoided: they pin formatting,
not the compatibility contract we actually care about.

**3. Ship testing packages so *user apps* can test wiring & registration.** The
toolkit provides reusable helpers — a `pkg/grpctest` package — so downstream
services test their own wiring hermetically without rebuilding bufconn plumbing:

```go
// pkg/grpctest
// Harness spins up a runtime.Server over bufconn and hands back a connected
// client — no ports. Register services via the builder or RegisterAll, call
// real RPCs, assert. Cleanup closes everything.
func New(t testing.TB, register func(reg grpc.ServiceRegistrar), opts ...runtime.Option) *Harness
func (h *Harness) ClientConn() *grpc.ClientConn
func (h *Harness) Close()

// Wiring/registration assertions that don't even need a call:
func AssertRegistered(t testing.TB, reg Recorder, service string, methods ...string)
func Recording() (grpc.ServiceRegistrar, Recorder) // capture what got registered
```

This lets a user app write, e.g.:

```go
func TestUserServiceWiring(t *testing.T) {
    h := grpctest.New(t, func(reg grpc.ServiceRegistrar) {
        userv1.NewUserServiceBuilder().
            WithCreateUser(user.NewCreateUser(fakeStore)).
            Register(reg)
    })
    defer h.Close()
    client := userv1.NewUserServiceClient(h.ClientConn())
    resp, err := client.CreateUser(ctx, &userv1.CreateUserRequest{Email: "a@b.co", Name: "A"})
    // ... assert; GetUser (unbound here) returns codes.Unimplemented
}
```

`grpctest` lives in the core module (it only needs `runtime` + grpc test deps,
no fx). An analogous tiny `fxtest`-based helper can live in the `grpcfx` module
for fx-wired apps, but the bufconn harness is the primary surface.

## 5. Repo layout

```
grpc-action-generator/
├── go.mod                         # module github.com/kchymet/grpc-action-generator (confirm path)
├── buf.yaml  buf.gen.yaml         # buf config + plugin wiring
├── cmd/
│   └── protoc-gen-go-action/      # the plugin entrypoint (main)
├── internal/
│   └── gen/                       # codegen: descriptor walking + templates
├── pkg/
│   ├── runtime/                   # server bootstrap (WithListener for hermetic tests)
│   ├── grpcaction/                # Binding + RegisterAll registry (DI-agnostic, §4.2)
│   ├── grpctest/                  # bufconn test harness + wiring assertions (§4.7)
│   ├── apperr/                    # typed errors
│   ├── actionctx/                 # context helpers
│   └── interceptor/               # interceptors + opt-in modules
├── fx/                            # SEPARATE MODULE: grpcfx helpers (own go.mod, Q7)
│   └── go.mod                     #   module …/fx → depends on go.uber.org/fx
├── proto/                         # test/example protos
├── examples/
│   └── user/                      # full worked example service
└── docs/
    └── DESIGN.md                  # this file
```

The `./fx/` subtree carries its own `go.mod`; Go treats it as a distinct module,
so the core module's dependents never see `go.uber.org/fx`.

## 6. Dependencies (proposed)

- `buf` (CLI) + `google.golang.org/protobuf`, `google.golang.org/grpc`
- `google.golang.org/protobuf/compiler/protogen` (plugin framework)
- `buf.build/go/protovalidate` (CEL request validation — note: the old
  `github.com/bufbuild/protovalidate-go` path was renamed; use the new module)
- `google.golang.org/genproto/googleapis/rpc/errdetails` (error details)
- stdlib `log/slog` for logging (no logging framework lock-in)
- `go.uber.org/fx` — **only** in the separate `./fx` module (`grpcfx`); isolated
  so the core toolkit and generated code never force it on users (§4.6, Q7)
- Go 1.23+ toolchain (Q6)

## 7. Milestones

1. **Scaffold** — `go.mod`, `buf.yaml`/`buf.gen.yaml`, repo layout, CI/lint.
2. **Walking skeleton** — plugin emits unary Action ifaces + builder registration
   for the `user` example; `runtime.New(...).Serve()` boots; example server runs
   and responds. Proves the whole pipeline end to end.
3. **Error model** — `apperr` + error-mapping interceptor + details.
4. **Validation** — protovalidate interceptor wired through `WithValidation()`.
5. **actionctx + recovery** — logger/principal helpers, panic recovery.
6. **Streaming** — resolve §4.5, generate the three stream kinds.
7. **Registry layer** — `pkg/grpcaction` (`Binding`, global service registry,
   `RegisterAll`) + generated `BindRpc` constructors and per-service `init()`.
   The closure-free registration path. (§4.2)
8. **Opt-in modules** — logging/metrics/tracing interceptors.
9. **FX helpers** — separate `./fx` module, package `grpcfx` (`Provide[T]`,
   `Register`, `Bind`, `RegisterAll`, `Server`) + an fx example variant. Pure
   library, no codegen; layered late so the core ships and stays usable without
   it. (§4.6)
10. **Docs + compat tests** — generator compatibility tests (in-process
    protocompile, backward-compat superset assertions; not golden files),
    example, README.

## 8. Decisions (resolved)

All resolved 2026-06-19. Recorded here as the baseline the implementation
assumes.

- **Q1 — Module path.** *Resolved:* `github.com/kchymet/grpc-action-generator`
  for the core module.
- **Q2 — Naming.** *Resolved:* literal, descriptive package names (`runtime`,
  `apperr`, `actionctx`, `grpcaction`) — no brand layer.
- **Q3 — Dependency injection.** *Resolved:* plain constructor injection +
  fluent builder is the core (no DI dependency); Uber FX is an **optional**
  additive layer (§4.6), never required.
- **Q4 — Streaming in v1.** *Resolved:* **unary-first.** Ship unary Actions in
  the first cut; streaming (the three kinds, §4.5) lands in milestone 6 once
  mid-stream validation / error-mapping are designed.
- **Q5 — Validation engine.** *Resolved:* **protovalidate** (CEL, buf-native),
  wired via the `WithValidation()` interceptor.
- **Q6 — Go version.** *Resolved:* target **Go 1.23+** in principle — but the
  core module is pinned to **`go 1.25.0`** in practice because grpc v1.81.1 (and
  protovalidate) declare `go 1.25.0`/`1.24` and `go build` refuses a lower
  directive. Toolchain in use is 1.26.4. The `fx` module stays `go 1.23`.
- **Q7 — FX packaging & naming.** *Resolved:* package **`grpcfx`** in its **own
  Go module** (`github.com/kchymet/grpc-action-generator/fx`, separate `go.mod`)
  so `go.uber.org/fx` never enters a non-fx user's dependency graph. No import
  alias needed (`grpcfx` ≠ uber `fx`).
- **Registration pattern.** *Resolved:* generate **both** the type-safe builder
  (`WithRpc(...)`) and the closure-free registry layer (`BindRpc` + `RegisterAll`)
  over a shared dispatcher (§4.2).
```
