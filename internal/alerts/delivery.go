package alerts

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// Sink is the delivery contract. Implementations must be non-blocking
// or self-bound — Engine.dispatch holds an RLock while calling.
type Sink interface {
	Deliver(t Trigger) error
}

// WebhookSink POSTs each Trigger to the configured URL. Failures are
// silent at the sink boundary; caller can wrap with retry logic later.
type WebhookSink struct {
	URL    string
	Client *http.Client
}

// NewWebhookSink constructs a sink with sensible HTTP client defaults.
func NewWebhookSink(url string) *WebhookSink {
	return &WebhookSink{
		URL: url,
		Client: &http.Client{
			Timeout: 5 * time.Second,
		},
	}
}

// Deliver fires the webhook in a goroutine so a slow endpoint can't
// block the engine's hot path.
func (w *WebhookSink) Deliver(t Trigger) error {
	go func() {
		body, err := json.Marshal(t)
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := w.Client.Do(req)
		if err != nil {
			return
		}
		_ = resp.Body.Close()
	}()
	return nil
}

// FanoutSink broadcasts each Trigger to every subscribed channel. Used
// to feed the dashboard "Alerts" panel via WS without an extra moving
// part. Drop-on-full per subscriber so a slow client cannot back up
// the engine.
type FanoutSink struct {
	mu   sync.RWMutex
	subs map[*fanoutSub]struct{}
}

type fanoutSub struct {
	ch     chan Trigger
	userID string
}

// NewFanoutSink returns an empty broadcaster.
func NewFanoutSink() *FanoutSink {
	return &FanoutSink{subs: make(map[*fanoutSub]struct{}, 16)}
}

// Subscribe registers a new in-process subscriber. userID lets the
// caller filter to one user's alerts; empty string means "all".
func (f *FanoutSink) Subscribe(buf int, userID string) (<-chan Trigger, func()) {
	if buf <= 0 {
		buf = 32
	}
	sub := &fanoutSub{ch: make(chan Trigger, buf), userID: userID}
	f.mu.Lock()
	f.subs[sub] = struct{}{}
	f.mu.Unlock()
	cancel := func() {
		f.mu.Lock()
		if _, ok := f.subs[sub]; ok {
			delete(f.subs, sub)
			close(sub.ch)
		}
		f.mu.Unlock()
	}
	return sub.ch, cancel
}

// Deliver fans out to all subscribers; matches userID when set.
func (f *FanoutSink) Deliver(t Trigger) error {
	f.mu.RLock()
	defer f.mu.RUnlock()
	for sub := range f.subs {
		if sub.userID != "" && sub.userID != t.UserID {
			continue
		}
		select {
		case sub.ch <- t:
		default:
		}
	}
	return nil
}

// String returns a short label for diagnostics.
func (f *FanoutSink) String() string { return fmt.Sprintf("fanout(subs=%d)", len(f.subs)) }
