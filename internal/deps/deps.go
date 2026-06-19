//go:build tools

// Package deps pins module dependencies that are part of the toolkit's public
// contract but are not yet imported by non-stub code. The Foundation phase owns
// all dependency pinning; later phases (validation interceptor, error mapping)
// import these for real. Keeping them required here means downstream agents can
// `go build` their packages without running `go get`/`go mod tidy`.
//
// This file is excluded from normal builds by the `tools` build tag; `go mod
// tidy` still records the requires.
package deps

import (
	// protovalidate-go was renamed to buf.build/go/protovalidate at v1.
	_ "buf.build/go/protovalidate"
	_ "google.golang.org/genproto/googleapis/rpc/errdetails"
)
