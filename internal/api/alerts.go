package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"flowgreeks/internal/alerts"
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
// User identity comes from the X-User-ID header (M6 auth replaces this).
type AlertHandlers struct {
	Engine *alerts.Engine
}

// MountAlerts registers the alerts REST surface.
func (h *AlertHandlers) Mount(r chi.Router) {
	r.Get("/api/alerts/rules", h.list)
	r.Post("/api/alerts/rules", h.upsert)
	r.Delete("/api/alerts/rules/{id}", h.delete)
}

func (h *AlertHandlers) list(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
	rules := h.Engine.ListRules(userID)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(rules)
}

func (h *AlertHandlers) upsert(w http.ResponseWriter, r *http.Request) {
	userID := r.Header.Get("X-User-ID")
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
	w.WriteHeader(http.StatusNoContent)
}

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
