package gen_test

import (
	"strings"
	"testing"
)

// These are COMPATIBILITY tests for protoc-gen-go-action, not golden-file tests.
// They assert behavioral/structural guarantees of the generated code — that it
// is valid Go, exposes the expected Action/builder/registry surface, handles
// proto shapes correctly, and (the key guarantee) that evolving a .proto by
// adding RPCs or services is a BACKWARD-COMPATIBLE change to the generated API.

const goPkg = `option go_package = "example.com/gen/compat/v1;compatv1";`

// orderService is the baseline: a two-RPC unary service.
const orderService = `syntax = "proto3";
package compat.v1;
` + goPkg + `
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse);
  rpc GetOrder(GetOrderRequest) returns (GetOrderResponse);
}
message CreateOrderRequest { string sku = 1; }
message CreateOrderResponse { string id = 1; }
message GetOrderRequest { string id = 1; }
message GetOrderResponse { string id = 1; string sku = 2; }
`

func TestGenerate_BasicValidGo(t *testing.T) {
	files := runGenerator(t, map[string]string{"compat/v1/order.proto": orderService}, "compat/v1/order.proto")
	src := onlyFile(t, files)
	parseGo(t, "order_action.pb.go", src) // fails if not valid Go

	api := exportedAPI(t, src)
	want := []string{
		"iface CreateOrderAction.Execute func(ctx context.Context, req *CreateOrderRequest) (*CreateOrderResponse, error)",
		"func func NewOrderServiceBuilder() *OrderServiceBuilder",
		"method (*OrderServiceBuilder) func WithCreateOrder(a CreateOrderAction) *OrderServiceBuilder",
		"method (*OrderServiceBuilder) func WithGetOrder(a GetOrderAction) *OrderServiceBuilder",
		"method (*OrderServiceBuilder) func MustBindAll() *OrderServiceBuilder",
		"method (*OrderServiceBuilder) func Register(reg grpc.ServiceRegistrar)",
		"func func BindCreateOrder(a CreateOrderAction) grpcaction.Binding",
		"func func BindGetOrder(a GetOrderAction) grpcaction.Binding",
	}
	for _, w := range want {
		if !api[w] {
			t.Errorf("missing expected exported declaration:\n  %s", w)
		}
	}
	if t.Failed() {
		t.Logf("actual API surface:\n%s", strings.Join(keys(api), "\n"))
	}
}

func TestGenerate_ForwardCompatFallbackEmitted(t *testing.T) {
	files := runGenerator(t, map[string]string{"compat/v1/order.proto": orderService}, "compat/v1/order.proto")
	src := onlyFile(t, files)

	// The dispatcher must embed the Unimplemented server and every method must
	// fall back to it when its slot is nil — this is the forward-compat guarantee
	// (unbound RPC -> codes.Unimplemented) expressed in the generated source.
	mustContain(t, src,
		"UnimplementedOrderServiceServer", // embedded fallback
		"if d.createOrder == nil {",
		"return d.UnimplementedOrderServiceServer.CreateOrder(ctx, req)",
		"if d.getOrder == nil {",
		"return d.UnimplementedOrderServiceServer.GetOrder(ctx, req)",
	)
}

func TestGenerate_MultiService(t *testing.T) {
	const twoServices = `syntax = "proto3";
package compat.v1;
` + goPkg + `
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse);
}
service InventoryService {
  rpc CheckStock(CheckStockRequest) returns (CheckStockResponse);
}
message CreateOrderRequest { string sku = 1; }
message CreateOrderResponse { string id = 1; }
message CheckStockRequest { string sku = 1; }
message CheckStockResponse { int32 quantity = 1; }
`
	files := runGenerator(t, map[string]string{"compat/v1/two.proto": twoServices}, "compat/v1/two.proto")
	src := onlyFile(t, files)
	parseGo(t, "two_action.pb.go", src)

	api := exportedAPI(t, src)
	for _, w := range []string{
		"func func NewOrderServiceBuilder() *OrderServiceBuilder",
		"func func NewInventoryServiceBuilder() *InventoryServiceBuilder",
		"func func BindCreateOrder(a CreateOrderAction) grpcaction.Binding",
		"func func BindCheckStock(a CheckStockAction) grpcaction.Binding",
	} {
		if !api[w] {
			t.Errorf("multi-service: missing %s", w)
		}
	}
	// Each service registers its own dispatcher+ServiceDesc with the registry.
	mustContain(t, src,
		"grpcaction.Register(\"compat.v1.OrderService\"",
		"grpcaction.Register(\"compat.v1.InventoryService\"",
	)
}

func TestGenerate_StreamingSkipped(t *testing.T) {
	const withStream = `syntax = "proto3";
package compat.v1;
` + goPkg + `
service FeedService {
  rpc Publish(PublishRequest) returns (PublishResponse);
  rpc Watch(WatchRequest) returns (stream WatchEvent);
  rpc Upload(stream Chunk) returns (UploadResponse);
}
message PublishRequest { string topic = 1; }
message PublishResponse { string id = 1; }
message WatchRequest { string topic = 1; }
message WatchEvent { string data = 1; }
message Chunk { bytes data = 1; }
message UploadResponse { int64 size = 1; }
`
	files := runGenerator(t, map[string]string{"compat/v1/feed.proto": withStream}, "compat/v1/feed.proto")
	src := onlyFile(t, files)
	parseGo(t, "feed_action.pb.go", src)

	api := exportedAPI(t, src)
	// The unary RPC is generated.
	if !api["func func BindPublish(a PublishAction) grpcaction.Binding"] {
		t.Error("streaming-mixed: expected unary Publish to be generated")
	}
	// Streaming RPCs are skipped — no Action/With/Bind for them, with a note.
	for _, banned := range []string{"WatchAction", "WithWatch", "BindWatch", "UploadAction", "WithUpload", "BindUpload"} {
		if strings.Contains(src, banned) {
			t.Errorf("streaming RPC leaked into output: found %q", banned)
		}
	}
	mustContain(t, src, "Skipping streaming RPC")
}

func TestGenerate_NoServicesNoOutput(t *testing.T) {
	const messagesOnly = `syntax = "proto3";
package compat.v1;
` + goPkg + `
message Lonely { string field = 1; }
`
	files := runGenerator(t, map[string]string{"compat/v1/msg.proto": messagesOnly}, "compat/v1/msg.proto")
	if len(files) != 0 {
		t.Fatalf("expected no generated files for a service-less proto, got %d", len(files))
	}
}

// --- The core compatibility guarantee: safe proto evolution ---

func TestGenerate_BackwardCompatible_AddRPC(t *testing.T) {
	const orderServiceV2 = `syntax = "proto3";
package compat.v1;
` + goPkg + `
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse);
  rpc GetOrder(GetOrderRequest) returns (GetOrderResponse);
  rpc CancelOrder(CancelOrderRequest) returns (CancelOrderResponse);
}
message CreateOrderRequest { string sku = 1; }
message CreateOrderResponse { string id = 1; }
message GetOrderRequest { string id = 1; }
message GetOrderResponse { string id = 1; string sku = 2; }
message CancelOrderRequest { string id = 1; }
message CancelOrderResponse { bool cancelled = 1; }
`
	v1 := exportedAPI(t, onlyFile(t, runGenerator(t,
		map[string]string{"compat/v1/order.proto": orderService}, "compat/v1/order.proto")))
	v2 := exportedAPI(t, onlyFile(t, runGenerator(t,
		map[string]string{"compat/v1/order.proto": orderServiceV2}, "compat/v1/order.proto")))

	// Every v1 declaration must survive unchanged in v2: adding an RPC must not
	// remove or alter any existing generated symbol.
	assertSubset(t, v1, v2, "adding an RPC")

	// And the new RPC's surface must appear (the addition is purely additive).
	for _, added := range []string{
		"iface CancelOrderAction.Execute func(ctx context.Context, req *CancelOrderRequest) (*CancelOrderResponse, error)",
		"method (*OrderServiceBuilder) func WithCancelOrder(a CancelOrderAction) *OrderServiceBuilder",
		"func func BindCancelOrder(a CancelOrderAction) grpcaction.Binding",
	} {
		if !v2[added] {
			t.Errorf("adding an RPC: expected new declaration %s", added)
		}
		if v1[added] {
			t.Errorf("test fixture bug: %s should not exist in v1", added)
		}
	}
}

func TestGenerate_BackwardCompatible_AddService(t *testing.T) {
	const addService = `syntax = "proto3";
package compat.v1;
` + goPkg + `
service OrderService {
  rpc CreateOrder(CreateOrderRequest) returns (CreateOrderResponse);
  rpc GetOrder(GetOrderRequest) returns (GetOrderResponse);
}
service ShipService {
  rpc Ship(ShipRequest) returns (ShipResponse);
}
message CreateOrderRequest { string sku = 1; }
message CreateOrderResponse { string id = 1; }
message GetOrderRequest { string id = 1; }
message GetOrderResponse { string id = 1; string sku = 2; }
message ShipRequest { string order_id = 1; }
message ShipResponse { string tracking = 1; }
`
	v1 := exportedAPI(t, onlyFile(t, runGenerator(t,
		map[string]string{"compat/v1/order.proto": orderService}, "compat/v1/order.proto")))
	v2 := exportedAPI(t, onlyFile(t, runGenerator(t,
		map[string]string{"compat/v1/order.proto": addService}, "compat/v1/order.proto")))

	assertSubset(t, v1, v2, "adding a service")

	if !v2["func func NewShipServiceBuilder() *ShipServiceBuilder"] {
		t.Error("adding a service: expected NewShipServiceBuilder in v2")
	}
}

// --- small assertion helpers ---

func mustContain(t *testing.T, src string, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if !strings.Contains(src, s) {
			t.Errorf("generated source missing expected fragment:\n  %s", s)
		}
	}
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
