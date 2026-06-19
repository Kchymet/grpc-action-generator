// Package actionctx provides typed context accessors for values that the runtime
// interceptors populate and Actions read: a logger and an optional authenticated
// principal. Actions never reach for context.Value string keys directly.
package actionctx

import (
	"context"
	"log/slog"
)

type loggerKey struct{}

type principalKey struct{}

type requestIDKey struct{}

// Principal identifies an authenticated caller. Fields are filled by an auth
// interceptor (opt-in module).
type Principal struct {
	// Subject is the stable identifier of the authenticated caller.
	Subject string
	// Claims carries arbitrary additional attributes about the caller.
	Claims map[string]any
}

// Logger returns the request-scoped logger, or slog.Default() if none was set.
func Logger(ctx context.Context) *slog.Logger {
	if l, ok := ctx.Value(loggerKey{}).(*slog.Logger); ok && l != nil {
		return l
	}
	return slog.Default()
}

// WithLogger returns a copy of ctx carrying the given logger.
func WithLogger(ctx context.Context, l *slog.Logger) context.Context {
	return context.WithValue(ctx, loggerKey{}, l)
}

// PrincipalFromContext returns the authenticated principal, if one is present.
//
// NOTE: the shared contract lists this accessor as Principal(ctx) (Principal,
// bool), but Go does not permit a package-level func and type to share the name
// "Principal". We keep the type named Principal (the domain noun used in
// composite literals and as the WithPrincipal parameter) and expose the accessor
// under the idiomatic FromContext suffix instead.
func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// WithPrincipal returns a copy of ctx carrying the given principal.
func WithPrincipal(ctx context.Context, p Principal) context.Context {
	return context.WithValue(ctx, principalKey{}, p)
}

// RequestID returns the request-scoped correlation id, or "" if none was set.
// The runtime's interceptors populate it (e.g. from inbound metadata or a freshly
// generated id) so that logs and errors across a single request can be correlated.
func RequestID(ctx context.Context) string {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		return id
	}
	return ""
}

// WithRequestID returns a copy of ctx carrying the given request id.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}
