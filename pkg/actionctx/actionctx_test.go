package actionctx

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
)

func TestLogger_DefaultWhenUnset(t *testing.T) {
	t.Parallel()

	if got := Logger(context.Background()); got != slog.Default() {
		t.Fatalf("Logger(empty ctx) = %p, want slog.Default() %p", got, slog.Default())
	}
}

func TestLogger_RoundTrip(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	want := slog.New(slog.NewTextHandler(&buf, nil))
	ctx := WithLogger(context.Background(), want)

	if got := Logger(ctx); got != want {
		t.Fatalf("Logger after WithLogger = %p, want %p", got, want)
	}
}

func TestLogger_NilFallsBackToDefault(t *testing.T) {
	t.Parallel()

	ctx := WithLogger(context.Background(), nil)
	if got := Logger(ctx); got != slog.Default() {
		t.Fatalf("Logger(nil logger) = %p, want slog.Default()", got)
	}
}

func TestPrincipal_RoundTrip(t *testing.T) {
	t.Parallel()

	if _, ok := PrincipalFromContext(context.Background()); ok {
		t.Fatal("PrincipalFromContext(empty) ok = true, want false")
	}

	want := Principal{
		Subject: "user-123",
		Claims:  map[string]any{"role": "admin", "tier": 3},
	}
	ctx := WithPrincipal(context.Background(), want)

	got, ok := PrincipalFromContext(ctx)
	if !ok {
		t.Fatal("PrincipalFromContext after WithPrincipal ok = false, want true")
	}
	if got.Subject != want.Subject {
		t.Fatalf("Subject = %q, want %q", got.Subject, want.Subject)
	}
	if got.Claims["role"] != "admin" || got.Claims["tier"] != 3 {
		t.Fatalf("Claims = %v, want %v", got.Claims, want.Claims)
	}
}

func TestRequestID_RoundTrip(t *testing.T) {
	t.Parallel()

	if got := RequestID(context.Background()); got != "" {
		t.Fatalf("RequestID(empty) = %q, want \"\"", got)
	}

	ctx := WithRequestID(context.Background(), "req-abc")
	if got := RequestID(ctx); got != "req-abc" {
		t.Fatalf("RequestID = %q, want %q", got, "req-abc")
	}
}

func TestKeys_AreIsolated(t *testing.T) {
	t.Parallel()

	// Setting one value must not disturb the others.
	ctx := context.Background()
	ctx = WithRequestID(ctx, "r1")
	ctx = WithPrincipal(ctx, Principal{Subject: "s1"})
	ctx = WithLogger(ctx, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	if RequestID(ctx) != "r1" {
		t.Fatalf("RequestID = %q, want r1", RequestID(ctx))
	}
	if p, ok := PrincipalFromContext(ctx); !ok || p.Subject != "s1" {
		t.Fatalf("Principal = %+v ok=%v, want subject s1", p, ok)
	}
	if Logger(ctx) == slog.Default() {
		t.Fatal("Logger returned default, want injected logger")
	}
}
