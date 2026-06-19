package grpcaction

import (
	"sync"
	"testing"

	"google.golang.org/grpc"
)

// fakeRegistrar is a test double for grpc.ServiceRegistrar that records every
// RegisterService call instead of touching a real gRPC server.
type fakeRegistrar struct {
	mu    sync.Mutex
	calls []registration
}

type registration struct {
	desc *grpc.ServiceDesc
	impl any
}

func (f *fakeRegistrar) RegisterService(desc *grpc.ServiceDesc, impl any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, registration{desc: desc, impl: impl})
}

// dispatcher is a minimal stand-in for a generated service dispatcher.
type dispatcher struct {
	id    int
	slots []string
}

// resetRegistry clears process-wide state so tests don't leak into each other.
func resetRegistry(t *testing.T) {
	t.Helper()
	mu.Lock()
	registry = map[string]serviceEntry{}
	mu.Unlock()
}

func TestRegisterAll_BindsActionsAndRegistersOnce(t *testing.T) {
	resetRegistry(t)

	const svc = "user.v1.UserService"
	desc := &grpc.ServiceDesc{ServiceName: svc}

	var built int
	Register(svc, desc, func() any {
		built++
		return &dispatcher{id: built}
	})

	bindings := []Binding{
		{Service: svc, Apply: func(d any) {
			disp := d.(*dispatcher)
			disp.slots = append(disp.slots, "CreateUser")
		}},
		{Service: svc, Apply: func(d any) {
			disp := d.(*dispatcher)
			disp.slots = append(disp.slots, "GetUser")
		}},
	}

	reg := &fakeRegistrar{}
	if err := RegisterAll(reg, bindings...); err != nil {
		t.Fatalf("RegisterAll: unexpected error: %v", err)
	}

	if built != 1 {
		t.Fatalf("factory called %d times, want exactly 1 per service", built)
	}
	if len(reg.calls) != 1 {
		t.Fatalf("RegisterService called %d times, want 1", len(reg.calls))
	}

	call := reg.calls[0]
	if call.desc != desc {
		t.Errorf("registered desc = %v, want %v", call.desc, desc)
	}
	disp, ok := call.impl.(*dispatcher)
	if !ok {
		t.Fatalf("registered impl is %T, want *dispatcher", call.impl)
	}
	if got, want := len(disp.slots), 2; got != want {
		t.Fatalf("dispatcher has %d bound slots, want %d", got, want)
	}
	if disp.slots[0] != "CreateUser" || disp.slots[1] != "GetUser" {
		t.Errorf("bound slots = %v, want [CreateUser GetUser]", disp.slots)
	}
}

func TestRegisterAll_MultipleServices(t *testing.T) {
	resetRegistry(t)

	descA := &grpc.ServiceDesc{ServiceName: "a.v1.A"}
	descB := &grpc.ServiceDesc{ServiceName: "b.v1.B"}
	Register("a.v1.A", descA, func() any { return &dispatcher{} })
	Register("b.v1.B", descB, func() any { return &dispatcher{} })

	reg := &fakeRegistrar{}
	err := RegisterAll(reg,
		Binding{Service: "a.v1.A", Apply: func(any) {}},
		Binding{Service: "b.v1.B", Apply: func(any) {}},
	)
	if err != nil {
		t.Fatalf("RegisterAll: unexpected error: %v", err)
	}
	if len(reg.calls) != 2 {
		t.Fatalf("RegisterService called %d times, want 2", len(reg.calls))
	}

	seen := map[string]bool{}
	for _, c := range reg.calls {
		seen[c.desc.ServiceName] = true
	}
	if !seen["a.v1.A"] || !seen["b.v1.B"] {
		t.Errorf("registered services = %v, want both a.v1.A and b.v1.B", seen)
	}
}

func TestRegisterAll_UnregisteredServiceErrors(t *testing.T) {
	resetRegistry(t)

	reg := &fakeRegistrar{}
	err := RegisterAll(reg, Binding{Service: "missing.v1.Svc", Apply: func(any) {}})
	if err == nil {
		t.Fatal("RegisterAll: expected error for unregistered service, got nil")
	}
	if len(reg.calls) != 0 {
		t.Errorf("RegisterService called %d times on error, want 0", len(reg.calls))
	}
}

func TestRegisterAll_NilApplyIsSkipped(t *testing.T) {
	resetRegistry(t)

	const svc = "user.v1.UserService"
	Register(svc, &grpc.ServiceDesc{ServiceName: svc}, func() any { return &dispatcher{} })

	reg := &fakeRegistrar{}
	// A binding with nil Apply still pulls the service into the wiring (so an
	// otherwise-unbound service is registered) but must not panic.
	if err := RegisterAll(reg, Binding{Service: svc}); err != nil {
		t.Fatalf("RegisterAll: unexpected error: %v", err)
	}
	if len(reg.calls) != 1 {
		t.Fatalf("RegisterService called %d times, want 1", len(reg.calls))
	}
	if disp := reg.calls[0].impl.(*dispatcher); len(disp.slots) != 0 {
		t.Errorf("nil Apply bound %d slots, want 0", len(disp.slots))
	}
}

func TestRegisterAll_NoBindings(t *testing.T) {
	resetRegistry(t)

	reg := &fakeRegistrar{}
	if err := RegisterAll(reg); err != nil {
		t.Fatalf("RegisterAll with no bindings: unexpected error: %v", err)
	}
	if len(reg.calls) != 0 {
		t.Errorf("RegisterService called %d times, want 0", len(reg.calls))
	}
}

func TestRegister_Concurrent(t *testing.T) {
	resetRegistry(t)

	var wg sync.WaitGroup
	names := []string{"x.v1.A", "x.v1.B", "x.v1.C", "x.v1.D"}
	for _, n := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			Register(name, &grpc.ServiceDesc{ServiceName: name}, func() any { return &dispatcher{} })
		}(n)
	}
	wg.Wait()

	mu.RLock()
	defer mu.RUnlock()
	for _, n := range names {
		if _, ok := registry[n]; !ok {
			t.Errorf("service %q missing from registry after concurrent Register", n)
		}
	}
}
