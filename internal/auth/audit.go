package auth

import (
	"context"
	"log/slog"
	"time"
)

// AuditEvent is a structured record of a security-relevant action.
// Sinks receive these for logging, alerting, or shipping to SIEM.
//
// The kind enum is deliberately small. New events should reuse an
// existing kind when the shape fits, or add a new one — never overload
// existing values.
type AuditEvent struct {
	Kind      AuditKind
	UserID    int64  // 0 when no user is identified yet (e.g. login by unknown email)
	Email     string // lowercased; empty when unknown
	IP        string // request remote address
	UserAgent string // truncated to 256 chars by the sink
	Detail    string // free-form human-readable; never include secrets / tokens
	OccurredAt time.Time
}

// AuditKind enumerates the events emitted from the auth surface.
// Keep this list short — large taxonomies are a sign of leaking
// implementation detail into telemetry.
type AuditKind string

const (
	AuditLoginOK              AuditKind = "auth.login.ok"
	AuditLoginFail            AuditKind = "auth.login.fail"
	AuditLoginLockedTrip      AuditKind = "auth.login.locked_trip"
	AuditLoginLockedOut       AuditKind = "auth.login.locked_out"
	AuditSignupOK             AuditKind = "auth.signup.ok"
	AuditSignupFail           AuditKind = "auth.signup.fail"
	AuditRefreshOK            AuditKind = "auth.refresh.ok"
	AuditRefreshFail          AuditKind = "auth.refresh.fail"
	AuditRefreshReuseDetected AuditKind = "auth.refresh.reuse_detected"
	AuditLogout               AuditKind = "auth.logout"
)

// AuditSink receives audit events. Implementations should not block
// the calling goroutine — log + return is the standard contract.
type AuditSink interface {
	Emit(ctx context.Context, ev AuditEvent)
}

// SlogAuditSink writes events as structured slog records at INFO level.
// Reuse detection escalates to WARN so SIEM rules can grep on level.
type SlogAuditSink struct {
	Logger *slog.Logger
}

func NewSlogAuditSink(l *slog.Logger) *SlogAuditSink {
	if l == nil {
		l = slog.Default()
	}
	return &SlogAuditSink{Logger: l}
}

func (s *SlogAuditSink) Emit(ctx context.Context, ev AuditEvent) {
	level := slog.LevelInfo
	switch ev.Kind {
	case AuditRefreshReuseDetected, AuditLoginLockedTrip, AuditLoginLockedOut:
		level = slog.LevelWarn
	}
	ua := ev.UserAgent
	if len(ua) > 256 {
		ua = ua[:256]
	}
	s.Logger.LogAttrs(ctx, level, "audit",
		slog.String("kind", string(ev.Kind)),
		slog.Int64("user_id", ev.UserID),
		slog.String("email", ev.Email),
		slog.String("ip", ev.IP),
		slog.String("user_agent", ua),
		slog.String("detail", ev.Detail),
		slog.Time("occurred_at", ev.OccurredAt),
	)
}

// NoopAuditSink discards events. Useful in tests where you don't care.
type NoopAuditSink struct{}

func (NoopAuditSink) Emit(_ context.Context, _ AuditEvent) {}
