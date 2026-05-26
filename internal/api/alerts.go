package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"flowgreeks/internal/alerts"
	"flowgreeks/internal/auth"
	"flowgreeks/internal/feed"

	"github.com/go-chi/chi/v5"
	"github.com/nats-io/nats.go"
)

// AlertHandlers wires the alerts engine into the api router.
//
// Endpoints (all rooted under /api/alerts):
//
//	GET    /api/alerts/rules           — list rules for current user
//	POST   /api/alerts/rules           — create or replace a rule
//	DELETE /api/alerts/rules/{id}      — remove a rule
//
// User identity is taken from JWT claims when present (auth.Middleware
// mounted on the protected group); X-User-ID stays as a dev escape hatch
// for AUTH_ENABLED=false.
type AlertHandlers struct {
	Engine *alerts.Engine
	Audit  auth.AuditSink // optional; nil = no audit logging
}

// MountAlerts registers the alerts REST surface.
func (h *AlertHandlers) Mount(r chi.Router) {
	r.Get("/api/alerts/rules", h.list)
	r.Post("/api/alerts/rules", h.upsert)
	r.Delete("/api/alerts/rules/{id}", h.delete)
}

// callerUserID resolves the requesting user's id, preferring JWT claims
// (when auth.Middleware is mounted) over the X-User-ID header. The
// header path stays as a dev-mode escape hatch but is rejected when
// the request is in an authenticated scope, so a logged-in user can't
// spoof someone else's id by setting the header on their browser fetch.
func callerUserID(r *http.Request) string {
	if c, ok := auth.FromContext(r.Context()); ok {
		return strconv.FormatInt(c.UserID, 10)
	}
	return r.Header.Get("X-User-ID")
}

// list serves the rules belonging to the requesting user, paginated.
//
// Query params:
//   ?limit=N   default 50, max 200
//   ?offset=N  default 0
//
// Response shape:
//   {"rules": [...], "total": N, "offset": N, "limit": N}
//
// The shape is consistent across pages so a frontend can render
// "showing 1-25 of 312" without juggling header parsing.
func (h *AlertHandlers) list(w http.ResponseWriter, r *http.Request) {
	userID := callerUserID(r)
	limit := parseQueryInt(r, "limit", 50, 1, 200)
	offset := parseQueryInt(r, "offset", 0, 0, 1<<31-1)
	rules, total := h.Engine.ListRulesPage(userID, offset, limit)
	resp := struct {
		Rules  []alerts.Rule `json:"rules"`
		Total  int           `json:"total"`
		Offset int           `json:"offset"`
		Limit  int           `json:"limit"`
	}{
		Rules:  rules,
		Total:  total,
		Offset: offset,
		Limit:  limit,
	}
	if resp.Rules == nil {
		resp.Rules = []alerts.Rule{}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// parseQueryInt parses ?key=N from the request, falling back to def if
// missing or malformed, and clamping to [min, max] so a hostile client
// can't ask for limit=999999 and force a giant allocation.
func parseQueryInt(r *http.Request, key string, def, min, max int) int {
	raw := r.URL.Query().Get(key)
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return def
	}
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func (h *AlertHandlers) upsert(w http.ResponseWriter, r *http.Request) {
	userID := callerUserID(r)
	if userID == "" {
		writeJSONError(w, http.StatusUnauthorized, "missing X-User-ID")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "read body: "+err.Error())
		return
	}
	defer r.Body.Close()
	var rule alerts.Rule
	if err := json.Unmarshal(body, &rule); err != nil {
		writeJSONError(w, http.StatusBadRequest, "decode rule: "+err.Error())
		return
	}
	if rule.ID == "" || rule.Symbol == feed.SymbolUnknown {
		writeJSONError(w, http.StatusBadRequest, "id and symbol are required")
		return
	}
	rule.UserID = userID
	h.Engine.AddRule(rule)
	h.audit(r, "alert.rule.upsert", "id="+rule.ID+" symbol="+rule.Symbol.String())
	w.WriteHeader(http.StatusNoContent)
}

func (h *AlertHandlers) delete(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "missing id")
		return
	}
	if !h.Engine.RemoveRule(id) {
		writeJSONError(w, http.StatusNotFound, "rule not found")
		return
	}
	h.audit(r, "alert.rule.delete", "id="+id)
	w.WriteHeader(http.StatusNoContent)
}

// audit emits a structured event for alert-rule mutations. Same sink
// the auth handlers use, so login + rule-edit history live on the same
// log stream and ship to one SIEM rule.
func (h *AlertHandlers) audit(r *http.Request, kind string, detail string) {
	if h.Audit == nil {
		return
	}
	uid := int64(0)
	email := ""
	if c, ok := auth.FromContext(r.Context()); ok {
		uid = c.UserID
	}
	h.Audit.Emit(r.Context(), auth.AuditEvent{
		Kind:       auth.AuditKind(kind),
		UserID:     uid,
		Email:      email,
		IP:         clientIP(r),
		UserAgent:  r.UserAgent(),
		Detail:     detail,
		OccurredAt: timeNow(),
	})
}

// clientIP returns the best-effort client address. Mirrors the auth
// package helper so we don't have to export private auth internals.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		if i := strings.IndexByte(xff, ','); i > 0 {
			return strings.TrimSpace(xff[:i])
		}
		return strings.TrimSpace(xff)
	}
	return r.RemoteAddr
}

// timeNow is the package-level clock; tests may override it. Default
// is time.Now via init below.
var timeNow = func() time.Time { return time.Now() }

// BrokerSink delivers Triggers to the api Broker as StateKindAlert
// snapshots. WS clients subscribed to /ws/live with kind=alert (or no
// filter) receive them.
type BrokerSink struct {
	Broker *Broker
}

// Deliver wraps the trigger as a Snapshot and publishes.
func (b *BrokerSink) Deliver(t alerts.Trigger) error {
	data, err := json.Marshal(t)
	if err != nil {
		return err
	}
	sym := feed.ParseSymbol(strings.ToUpper(t.Symbol))
	b.Broker.Publish(Snapshot{
		Symbol: sym,
		Kind:   StateKindAlert,
		Data:   data,
		TsNs:   t.TsNs,
	})
	return nil
}

// SubscribeAlertsToNATS wires the alerts engine to the same `state.>`
// stream the cache+broker subscriber consumes. Each gex snapshot is
// decoded into the alerts package's trimmed Snapshot and fed through
// the engine. Returns when ctx is cancelled.
func SubscribeAlertsToNATS(ctx context.Context, nc *nats.Conn, eng *alerts.Engine) error {
	sub, err := nc.Subscribe("state.>", func(m *nats.Msg) {
		sym, kind, ok := parseStateSubject(m.Subject)
		if !ok || kind != StateKindGEX {
			return
		}
		s, err := alerts.DecodeSnapshot(sym, m.Data)
		if err != nil {
			return
		}
		eng.OnSnapshot(s)
	})
	if err != nil {
		return fmt.Errorf("alerts subscribe state.>: %w", err)
	}
	go func() {
		<-ctx.Done()
		_ = sub.Drain()
	}()
	return nil
}
