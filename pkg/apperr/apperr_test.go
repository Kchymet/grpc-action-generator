package apperr

import (
	"errors"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestConstructorsMapToCodes(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		err  *Error
		want codes.Code
	}{
		{"invalid", Invalid("bad", "bad input"), codes.InvalidArgument},
		{"not_found", NotFound("missing", "not here"), codes.NotFound},
		{"already_exists", AlreadyExists("dup", "exists"), codes.AlreadyExists},
		{"permission", Permission("denied", "no"), codes.PermissionDenied},
		{"unauthenticated", Unauthenticated("noauth", "who"), codes.Unauthenticated},
		{"conflict", Conflict("conflict", "retry"), codes.Aborted},
		{"internal", Internal("boom", errors.New("db down")), codes.Internal},
		{"unavailable", Unavailable("down", "later"), codes.Unavailable},
	}

	for _, tt := range tests {
		tt := tt
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.err.Code(); got != tt.want {
				t.Fatalf("Code() = %v, want %v", got, tt.want)
			}
			if got := tt.err.GRPCStatus().Code(); got != tt.want {
				t.Fatalf("GRPCStatus().Code() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestInternalHidesCause(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection refused to 10.0.0.1:5432")
	e := Internal("insert_failed", cause)

	st := e.GRPCStatus()
	if st.Message() != "internal error" {
		t.Fatalf("status message = %q, want generic %q", st.Message(), "internal error")
	}
	if strings.Contains(st.Message(), "connection refused") {
		t.Fatal("status message leaked internal cause")
	}

	// The cause is still reachable server-side via errors.Is/As and Error().
	if !errors.Is(e, cause) {
		t.Fatal("errors.Is did not find wrapped cause")
	}
	if !strings.Contains(e.Error(), "connection refused") {
		t.Fatal("Error() should include cause for server-side logging")
	}

	// But ErrorInfo metadata/details must not carry it.
	for _, d := range st.Details() {
		if info, ok := d.(*errdetails.ErrorInfo); ok {
			for k, v := range info.GetMetadata() {
				if strings.Contains(v, "connection refused") {
					t.Fatalf("metadata[%s] leaked cause: %q", k, v)
				}
			}
		}
	}
}

func TestErrorInfoAttached(t *testing.T) {
	t.Parallel()

	e := NotFound("user_not_found", "no such user")
	st := e.GRPCStatus()

	var info *errdetails.ErrorInfo
	for _, d := range st.Details() {
		if got, ok := d.(*errdetails.ErrorInfo); ok {
			info = got
		}
	}
	if info == nil {
		t.Fatal("expected ErrorInfo detail")
	}
	if info.GetReason() != "user_not_found" {
		t.Fatalf("reason = %q, want %q", info.GetReason(), "user_not_found")
	}
	if info.GetDomain() == "" {
		t.Fatal("expected non-empty domain")
	}
}

func TestWithFieldProducesBadRequest(t *testing.T) {
	t.Parallel()

	e := Invalid("validation_failed", "invalid request").
		WithField("email", "not-an-email").
		WithField("age", -1)

	st := e.GRPCStatus()

	var br *errdetails.BadRequest
	var info *errdetails.ErrorInfo
	for _, d := range st.Details() {
		switch got := d.(type) {
		case *errdetails.BadRequest:
			br = got
		case *errdetails.ErrorInfo:
			info = got
		}
	}

	if br == nil {
		t.Fatal("expected BadRequest detail when fields present")
	}
	if len(br.GetFieldViolations()) != 2 {
		t.Fatalf("got %d field violations, want 2", len(br.GetFieldViolations()))
	}
	// Sorted deterministically: age before email.
	if br.GetFieldViolations()[0].GetField() != "age" {
		t.Fatalf("first violation field = %q, want age", br.GetFieldViolations()[0].GetField())
	}

	if info == nil {
		t.Fatal("expected ErrorInfo alongside BadRequest")
	}
	if info.GetMetadata()["email"] != "not-an-email" {
		t.Fatalf("metadata[email] = %q", info.GetMetadata()["email"])
	}
}

func TestNoBadRequestWithoutFields(t *testing.T) {
	t.Parallel()

	st := Invalid("bad", "bad").GRPCStatus()
	for _, d := range st.Details() {
		if _, ok := d.(*errdetails.BadRequest); ok {
			t.Fatal("did not expect BadRequest when no fields set")
		}
	}
}

func TestImplementsGRPCStatusInterface(t *testing.T) {
	t.Parallel()

	var err error = NotFound("x", "y")
	st, ok := status.FromError(err)
	if !ok {
		t.Fatal("status.FromError did not recognize *Error")
	}
	if st.Code() != codes.NotFound {
		t.Fatalf("code = %v, want NotFound", st.Code())
	}
}
