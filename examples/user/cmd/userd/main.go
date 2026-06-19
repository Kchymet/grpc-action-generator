// Command userd runs the example UserService over a real TCP listener. It is the
// non-test counterpart to e2e_test.go: identical wiring (user.Register onto the
// generated builder), but bound to an address and driven by runtime.Serve with
// signal-based graceful drain.
package main

import (
	"context"
	"log"

	"github.com/kchymet/grpc-action-generator/examples/user"
	"github.com/kchymet/grpc-action-generator/pkg/runtime"
)

func main() {
	store := user.NewStore()

	srv := runtime.New(
		runtime.WithAddr(":8080"),
		runtime.WithValidation(),
		runtime.WithErrorMapping(),
		runtime.WithReflection(),
		runtime.WithHealth(),
	)

	user.Register(srv.Registrar(), store)

	if err := srv.Serve(context.Background()); err != nil {
		log.Fatal(err)
	}
}
