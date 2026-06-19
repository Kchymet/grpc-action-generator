// Package interceptor provides reusable gRPC unary server interceptors used by
// pkg/runtime to assemble its interceptor chain:
//
//   - Recovery converts a panicking handler into a clean codes.Internal status
//     (and logs the panic + stack server-side) so a single bad request can never
//     take the process down.
//   - ErrorMapping translates the typed *apperr.Error returned by Actions into a
//     gRPC *status.Status (via its GRPCStatus method), passes through errors that
//     already carry a status, and wraps everything else as codes.Internal with a
//     generic, client-safe message.
//   - Validation runs protovalidate over request messages that carry buf.validate
//     constraints, turning a violation into codes.InvalidArgument with a
//     google.rpc BadRequest detail describing each field violation.
//
// All three are plain grpc.UnaryServerInterceptor values so they can be chained
// in any order via grpc.ChainUnaryInterceptor. The recommended order, outermost
// first, is Recovery, ErrorMapping, Validation — Recovery guards everything,
// ErrorMapping normalises whatever the handler (or validation) returns, and
// Validation runs closest to the handler so invalid requests never reach it.
package interceptor

import (
	"context"
	"errors"
	"runtime/debug"

	"buf.build/go/protovalidate"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/kchymet/grpc-action-generator/pkg/actionctx"
	"github.com/kchymet/grpc-action-generator/pkg/apperr"
)

// genericInternalMessage is the client-facing message used whenever an internal
// fault (panic or an unclassified error) is mapped to codes.Internal. Internal
// causes are logged server-side but never leaked to the caller.
const genericInternalMessage = "internal error"

// Recovery returns a unary interceptor that recovers from panics in downstream
// handlers (or inner interceptors), logs the panic together with a stack trace
// via the request-scoped logger, and returns a generic codes.Internal status so
// the panic value is never exposed to the client.
func Recovery() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				actionctx.Logger(ctx).Error("recovered from panic in handler",
					"method", info.FullMethod,
					"panic", r,
					"stack", string(debug.Stack()),
				)
				resp = nil
				err = status.Error(codes.Internal, genericInternalMessage)
			}
		}()
		return handler(ctx, req)
	}
}

// ErrorMapping returns a unary interceptor that normalises handler errors into
// gRPC statuses:
//
//   - an *apperr.Error is mapped via its GRPCStatus (code + google.rpc details);
//   - an error that already carries a gRPC status is passed through unchanged;
//   - anything else is logged server-side and replaced with a generic
//     codes.Internal status so internal failures never leak to the client.
func ErrorMapping() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		resp, err := handler(ctx, req)
		if err == nil {
			return resp, nil
		}
		return resp, mapError(ctx, info, err)
	}
}

// mapError applies the ErrorMapping policy to a single non-nil error.
func mapError(ctx context.Context, info *grpc.UnaryServerInfo, err error) error {
	// Typed domain error: defer to its declared status + details.
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.GRPCStatus().Err()
	}
	// Already a gRPC status error (e.g. from validation or codes.Unimplemented).
	// status.FromError reports ok only when the error carries a GRPCStatus.
	if _, ok := status.FromError(err); ok {
		return err
	}
	// Unclassified error: log the real cause, return a generic internal status.
	actionctx.Logger(ctx).Error("unhandled error mapped to Internal",
		"method", info.FullMethod,
		"error", err.Error(),
	)
	return status.Error(codes.Internal, genericInternalMessage)
}

// Validation returns a unary interceptor that validates incoming request
// messages with protovalidate before the handler runs. Messages without
// buf.validate constraints pass through untouched. A constraint violation is
// turned into a codes.InvalidArgument status carrying a google.rpc BadRequest
// detail; a validator compilation/runtime fault is mapped to codes.Internal.
//
// It uses protovalidate's global validator (lazily compiled and concurrency
// safe), so construction never fails and the interceptor needs no setup.
func Validation() grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if msg, ok := req.(proto.Message); ok {
			if err := protovalidate.Validate(msg); err != nil {
				return nil, validationError(err)
			}
		}
		return handler(ctx, req)
	}
}

// validationError converts a protovalidate error into a gRPC status. Rule
// violations become InvalidArgument + BadRequest field violations; anything else
// (compilation or runtime faults in the constraint program) is Internal.
func validationError(err error) error {
	var verr *protovalidate.ValidationError
	if !errors.As(err, &verr) {
		// CompilationError / RuntimeError: a constraint-definition problem, not a
		// caller mistake. Surface as Internal without leaking internals.
		return status.Error(codes.Internal, genericInternalMessage)
	}

	br := &errdetails.BadRequest{}
	for _, v := range verr.Violations {
		if v == nil || v.Proto == nil {
			continue
		}
		br.FieldViolations = append(br.FieldViolations, &errdetails.BadRequest_FieldViolation{
			Field:       protovalidate.FieldPathString(v.Proto.GetField()),
			Description: v.Proto.GetMessage(),
		})
	}

	st := status.New(codes.InvalidArgument, "validation error")
	if detailed, derr := st.WithDetails(br); derr == nil {
		st = detailed
	}
	return st.Err()
}
