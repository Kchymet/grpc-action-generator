package grpctest

import (
	"sort"
	"testing"

	"google.golang.org/grpc"
)

// Recorder captures the services registered against a fake
// grpc.ServiceRegistrar so wiring can be asserted without standing up a server
// or making a call. Obtain a paired registrar+recorder from Recording.
type Recorder struct {
	// services maps a fully-qualified service name to the set of method names
	// declared on its ServiceDesc.
	services map[string]map[string]struct{}
}

// recordingRegistrar is a grpc.ServiceRegistrar that records RegisterService
// calls into a Recorder instead of wiring a real server.
type recordingRegistrar struct {
	rec *Recorder
}

// Recording returns a fake grpc.ServiceRegistrar paired with the Recorder that
// captures everything registered against it. Pass the registrar to generated
// registration code (e.g. builder.Register(reg)) and then assert with
// AssertRegistered — no server, no client, no call.
func Recording() (grpc.ServiceRegistrar, *Recorder) {
	rec := &Recorder{services: make(map[string]map[string]struct{})}
	return &recordingRegistrar{rec: rec}, rec
}

// RegisterService records the service name and its method set.
func (r *recordingRegistrar) RegisterService(desc *grpc.ServiceDesc, _ any) {
	methods := make(map[string]struct{}, len(desc.Methods)+len(desc.Streams))
	for _, m := range desc.Methods {
		methods[m.MethodName] = struct{}{}
	}
	for _, s := range desc.Streams {
		methods[s.StreamName] = struct{}{}
	}
	r.rec.services[desc.ServiceName] = methods
}

// Services returns the fully-qualified names of all recorded services, sorted.
func (rec *Recorder) Services() []string {
	out := make([]string, 0, len(rec.services))
	for name := range rec.services {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// AssertRegistered fails the test unless service was registered against the
// recorder and every named method appears on its ServiceDesc.
func AssertRegistered(t testing.TB, rec *Recorder, service string, methods ...string) {
	t.Helper()
	got, ok := rec.services[service]
	if !ok {
		t.Fatalf("grpctest: service %q not registered; registered services: %v", service, rec.Services())
		return
	}
	for _, m := range methods {
		if _, ok := got[m]; !ok {
			t.Errorf("grpctest: service %q missing method %q", service, m)
		}
	}
}
