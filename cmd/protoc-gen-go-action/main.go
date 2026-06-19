// Command protoc-gen-go-action is the protoc/buf plugin that, for every RPC in
// the input .proto files, emits typed Action interfaces plus server wiring
// (builder, dispatcher, registry bindings) alongside the standard *.pb.go /
// *_grpc.pb.go output.
//
// At this milestone it is a compiling no-op: it reads the CodeGeneratorRequest
// and emits nothing. Code emission lands in a later milestone via internal/gen.
package main

import (
	"google.golang.org/protobuf/compiler/protogen"

	"github.com/kchymet/grpc-action-generator/internal/gen"
)

func main() {
	protogen.Options{}.Run(func(plugin *protogen.Plugin) error {
		return gen.Generate(plugin)
	})
}
