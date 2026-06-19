// Package apperr defines the typed error model returned by Actions. The
// error-mapping interceptor translates an *Error into a gRPC *status.Status with
// google.rpc error details. Internal causes are never leaked to clients.
package apperr

import (
	"fmt"
	"sort"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/protoadapt"
)

// Error is a typed domain error carrying a gRPC status code, a machine-readable
// reason, a client-safe message, structured fields, and an optional internal
// cause that is logged but never sent to the client.
type Error struct {
	code    codes.Code
	reason  string
	message string
	fields  map[string]any
	cause   error
}

// Error implements the error interface. The wrapped cause, if any, is included
// in the string form for server-side logging; it is never sent to the client
// (GRPCStatus controls the wire representation).
func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s: %s (%s): %v", e.code, e.message, e.reason, e.cause)
	}
	return fmt.Sprintf("%s: %s (%s)", e.code, e.message, e.reason)
}

// Code returns the gRPC status code associated with the error.
func (e *Error) Code() codes.Code { return e.code }

// Reason returns the machine-readable reason string.
func (e *Error) Reason() string { return e.reason }

// Message returns the client-safe human message.
func (e *Error) Message() string { return e.message }

// Unwrap exposes the internal cause for errors.Is/As.
func (e *Error) Unwrap() error {
	return e.cause
}

// GRPCStatus maps the error to a *status.Status, attaching google.rpc error
// details. An ErrorInfo carrying the reason and any structured fields is always
// attached; when fields are present a BadRequest with one FieldViolation per
// field is attached as well. The internal cause is never placed on the status.
func (e *Error) GRPCStatus() *status.Status {
	st := status.New(e.code, e.message)

	info := &errdetails.ErrorInfo{
		Reason:   e.reason,
		Domain:   "grpc-action-generator",
		Metadata: e.metadata(),
	}

	details := []protoadapt.MessageV1{protoadapt.MessageV1Of(info)}
	if len(e.fields) > 0 {
		br := &errdetails.BadRequest{
			FieldViolations: e.fieldViolations(),
		}
		details = append(details, protoadapt.MessageV1Of(br))
	}

	withDetails, err := st.WithDetails(details...)
	if err != nil {
		// Attaching details should never fail for these well-formed messages;
		// fall back to the bare status rather than panicking.
		return st
	}
	return withDetails
}

// metadata renders the structured fields as the string map ErrorInfo expects,
// with deterministic ordering of keys.
func (e *Error) metadata() map[string]string {
	if len(e.fields) == 0 {
		return nil
	}
	m := make(map[string]string, len(e.fields))
	for k, v := range e.fields {
		m[k] = fmt.Sprintf("%v", v)
	}
	return m
}

// fieldViolations renders the structured fields as BadRequest field violations
// sorted by field name for deterministic output.
func (e *Error) fieldViolations() []*errdetails.BadRequest_FieldViolation {
	keys := make([]string, 0, len(e.fields))
	for k := range e.fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	vs := make([]*errdetails.BadRequest_FieldViolation, 0, len(keys))
	for _, k := range keys {
		vs = append(vs, &errdetails.BadRequest_FieldViolation{
			Field:       k,
			Description: fmt.Sprintf("%v", e.fields[k]),
		})
	}
	return vs
}

// WithField attaches a structured field to the error and returns it for
// chaining.
func (e *Error) WithField(k string, v any) *Error {
	if e.fields == nil {
		e.fields = make(map[string]any)
	}
	e.fields[k] = v
	return e
}

// Invalid maps to codes.InvalidArgument.
func Invalid(reason, message string) *Error {
	return &Error{code: codes.InvalidArgument, reason: reason, message: message}
}

// NotFound maps to codes.NotFound.
func NotFound(reason, message string) *Error {
	return &Error{code: codes.NotFound, reason: reason, message: message}
}

// AlreadyExists maps to codes.AlreadyExists.
func AlreadyExists(reason, message string) *Error {
	return &Error{code: codes.AlreadyExists, reason: reason, message: message}
}

// Permission maps to codes.PermissionDenied.
func Permission(reason, message string) *Error {
	return &Error{code: codes.PermissionDenied, reason: reason, message: message}
}

// Unauthenticated maps to codes.Unauthenticated.
func Unauthenticated(reason, message string) *Error {
	return &Error{code: codes.Unauthenticated, reason: reason, message: message}
}

// Conflict maps to codes.Aborted.
func Conflict(reason, message string) *Error {
	return &Error{code: codes.Aborted, reason: reason, message: message}
}

// Internal maps to codes.Internal. The cause is logged server-side, never sent
// to the client; the client only ever sees the generic "internal error"
// message.
func Internal(reason string, cause error) *Error {
	return &Error{code: codes.Internal, reason: reason, message: "internal error", cause: cause}
}

// Unavailable maps to codes.Unavailable.
func Unavailable(reason, message string) *Error {
	return &Error{code: codes.Unavailable, reason: reason, message: message}
}
