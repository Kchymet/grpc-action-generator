// Package grpcaction is the DI-agnostic registry behind the closure-free
// registration path. Generated code registers a service's ServiceDesc and a
// dispatcher factory via Register, emits one Binding per RPC, and callers wire
// everything up in one shot with RegisterAll. It has no dependency on any DI
// framework.
package grpcaction

import (
	"fmt"
	"sync"

	"google.golang.org/grpc"
)

// Binding sets a single action slot on its service's dispatcher. Generated
// BindRpc constructors return one; RegisterAll consumes them.
type Binding struct {
	// Service is the fully-qualified gRPC service name (e.g. "user.v1.UserService").
	Service string
	// Apply sets one action slot on the dispatcher created for Service.
	Apply func(dispatcher any)
}

type serviceEntry struct {
	desc    *grpc.ServiceDesc
	factory func() any
}

var (
	mu       sync.RWMutex
	registry = map[string]serviceEntry{}
)

// Register records a service's ServiceDesc and a factory that builds a fresh
// dispatcher for it. Generated init() functions call this exactly once per
// service.
func Register(service string, desc *grpc.ServiceDesc, factory func() any) {
	mu.Lock()
	defer mu.Unlock()
	registry[service] = serviceEntry{desc: desc, factory: factory}
}

// RegisterAll groups bindings by service, constructs each dispatcher from its
// registered factory, applies every binding, and registers each service onto
// reg. Services with a registered binding are wired with their bound actions;
// unbound methods fall back to codes.Unimplemented via the embedded
// UnimplementedXxxServer.
func RegisterAll(reg grpc.ServiceRegistrar, bindings ...Binding) error {
	mu.RLock()
	defer mu.RUnlock()

	dispatchers := make(map[string]any)
	for _, b := range bindings {
		entry, ok := registry[b.Service]
		if !ok {
			return fmt.Errorf("grpcaction: service %q not registered", b.Service)
		}
		d, ok := dispatchers[b.Service]
		if !ok {
			d = entry.factory()
			dispatchers[b.Service] = d
		}
		if b.Apply != nil {
			b.Apply(d)
		}
	}

	for service, d := range dispatchers {
		reg.RegisterService(registry[service].desc, d)
	}
	return nil
}
