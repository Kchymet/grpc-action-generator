package interceptor

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	userv1 "github.com/kchymet/grpc-action-generator/gen/user/v1"
)

// unaryInfo is a reusable UnaryServerInfo for the tests.
var unaryInfo = &grpc.UnaryServerInfo{FullMethod: "/test.Service/Method"}

// statusErr is a custom error that carries a gRPC status without being an
// *apperr.Error, exercising the "already a status" passthrough branch without
// depending on apperr's (separately owned) implementation.
type statusErr struct{ st *status.Status }

func (e statusErr) Error() string              { return e.st.Message() }
func (e statusErr) GRPCStatus() *status.Status { return e.st }

func okHandler(resp any) grpc.UnaryHandler {
	return func(ctx context.Context, req any) (any, error) { return resp, nil }
}

func errHandler(err error) grpc.UnaryHandler {
	return func(ctx context.Context, req any) (any, error) { return nil, err }
}

func TestRecovery(t *testing.T) {
	t.Parallel()

	t.Run("recovers panic as Internal", func(t *testing.T) {
		t.Parallel()
		interceptorFn := Recovery()
		resp, err := interceptorFn(context.Background(), "req", unaryInfo,
			func(ctx context.Context, req any) (any, error) { panic("boom") })
		if resp != nil {
			t.Fatalf("resp = %v, want nil", resp)
		}
		if got := status.Code(err); got != codes.Internal {
			t.Fatalf("code = %s, want Internal", got)
		}
		if msg := status.Convert(err).Message(); msg != genericInternalMessage {
			t.Fatalf("message = %q, want %q", msg, genericInternalMessage)
		}
	})

	t.Run("passes through success", func(t *testing.T) {
		t.Parallel()
		resp, err := Recovery()(context.Background(), "req", unaryInfo, okHandler("ok"))
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if resp != "ok" {
			t.Fatalf("resp = %v, want ok", resp)
		}
	})
}

func TestErrorMapping(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		handler  grpc.UnaryHandler
		wantCode codes.Code
		wantResp any
	}{
		{
			name:     "nil error passes response through",
			handler:  okHandler("payload"),
			wantCode: codes.OK,
			wantResp: "payload",
		},
		{
			name:     "existing status error is preserved",
			handler:  errHandler(status.Error(codes.NotFound, "missing")),
			wantCode: codes.NotFound,
		},
		{
			name:     "custom GRPCStatus error is preserved",
			handler:  errHandler(statusErr{st: status.New(codes.PermissionDenied, "nope")}),
			wantCode: codes.PermissionDenied,
		},
		{
			name:     "plain error becomes Internal",
			handler:  errHandler(errors.New("raw failure")),
			wantCode: codes.Internal,
		},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			resp, err := ErrorMapping()(context.Background(), "req", unaryInfo, tt.handler)
			if got := status.Code(err); got != tt.wantCode {
				t.Fatalf("code = %s, want %s", got, tt.wantCode)
			}
			if tt.wantResp != nil && resp != tt.wantResp {
				t.Fatalf("resp = %v, want %v", resp, tt.wantResp)
			}
			if tt.wantCode == codes.Internal {
				if msg := status.Convert(err).Message(); msg != genericInternalMessage {
					t.Fatalf("message = %q, want %q", msg, genericInternalMessage)
				}
			}
		})
	}
}

func TestValidation(t *testing.T) {
	t.Parallel()

	t.Run("valid message passes", func(t *testing.T) {
		t.Parallel()
		// A message with no buf.validate constraints always validates.
		req := &errdetails.ErrorInfo{Reason: "ok"}
		resp, err := Validation()(context.Background(), req, unaryInfo, okHandler("done"))
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if resp != "done" {
			t.Fatalf("resp = %v, want done", resp)
		}
	})

	t.Run("non-proto request is skipped", func(t *testing.T) {
		t.Parallel()
		called := false
		_, err := Validation()(context.Background(), "not-a-proto", unaryInfo,
			func(ctx context.Context, req any) (any, error) { called = true; return nil, nil })
		if err != nil {
			t.Fatalf("err = %v, want nil", err)
		}
		if !called {
			t.Fatal("handler was not called for non-proto request")
		}
	})

	t.Run("constraint violation becomes InvalidArgument with BadRequest", func(t *testing.T) {
		t.Parallel()
		// CreateUserRequest carries buf.validate constraints (email format,
		// name min_len). An empty request violates them, exercising the real
		// protovalidate path hermetically.
		req := &userv1.CreateUserRequest{} // empty email + name -> violations
		resp, err := Validation()(context.Background(), req, unaryInfo,
			func(ctx context.Context, req any) (any, error) {
				t.Fatal("handler must not run on invalid request")
				return nil, nil
			})
		if resp != nil {
			t.Fatalf("resp = %v, want nil", resp)
		}
		if got := status.Code(err); got != codes.InvalidArgument {
			t.Fatalf("code = %s, want InvalidArgument", got)
		}
		st := status.Convert(err)
		var found bool
		for _, d := range st.Details() {
			if br, ok := d.(*errdetails.BadRequest); ok {
				if len(br.GetFieldViolations()) == 0 {
					t.Fatal("BadRequest has no field violations")
				}
				found = true
			}
		}
		if !found {
			t.Fatal("status missing BadRequest detail")
		}
	})
}
