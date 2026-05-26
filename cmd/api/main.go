// Package main runs the FlowGreeks API server.
//
// Responsibilities:
//   - REST endpoints: /api/snapshot/{symbol}, /api/levels/{symbol}
//   - WebSocket fanout: /ws/live
//   - Subscribes to NATS `state.>` stream and serves cached + live data
//   - /health, /metrics
//
// Auth + rate limit land in M6.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"flowgreeks/internal/alerts"
	"flowgreeks/internal/api"
	"flowgreeks/internal/auth"
	"flowgreeks/internal/bus"
	"flowgreeks/internal/config"
	"flowgreeks/internal/logger"
	"flowgreeks/internal/replay"
	"flowgreeks/internal/trace"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const serviceName = "api"

func main() {
	cfg, err := config.Load()
	if err != nil {
		_, _ = os.Stderr.WriteString("config load failed: " + err.Error() + "\n")
		os.Exit(1)
	}

	log := logger.New(cfg.Log.Format, cfg.Log.Level).With(
		"service", serviceName,
		"env", cfg.AppEnv,
	)

	rootCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// NATS connection for live state stream.
	nc, err := nats.Connect(cfg.NATS.URL,
		nats.Name("flowgreeks-api"),
		nats.MaxReconnects(-1),
		nats.ReconnectWait(time.Second),
	)
	if err != nil {
		log.Error("nats connect failed", "err", err)
		os.Exit(1)
	}
	defer nc.Close()
	log.Info("nats connected", "url", cfg.NATS.URL)

	cache := api.NewCache()
	broker := api.NewBroker()
	if err := api.SubscribeNATS(rootCtx, nc, cache, broker); err != nil {
		log.Error("nats state subscribe failed", "err", err)
		os.Exit(1)
	}

	// Single shared pgxpool. auth, replay, and backtest all hit the
	// same Postgres so independent pools just stack default
	// MaxConns=4×CPU connections × 3 = wasted limits without any
	// isolation benefit. Pool tuning lives in config.PostgresConfig.
	// Best-effort: if Postgres is unreachable at boot, dependent
	// surfaces (/auth/*, /ws/replay, /api/backtest/run) degrade
	// individually; the rest of the api stays up.
	var sharedPool *pgxpool.Pool
	if pool, err := pgxpool.New(rootCtx, cfg.Postgres.DSN()); err == nil {
		pingCtx, pingCancel := context.WithTimeout(rootCtx, 5*time.Second)
		if pingErr := pool.Ping(pingCtx); pingErr != nil {
			log.Warn("postgres ping failed; auth/replay/backtest disabled", "err", pingErr)
			pool.Close()
		} else {
			sharedPool = pool
			go func() {
				<-rootCtx.Done()
				pool.Close()
			}()
			log.Info("postgres pool ready", "dsn_host", cfg.Postgres.Host)
		}
		pingCancel()
	} else {
		log.Warn("postgres connect failed; auth/replay/backtest disabled", "err", err)
	}

	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(traceMiddleware)
	r.Use(requestLogger(log))
	r.Use(api.SecurityHeaders)
	r.Use(corsMiddleware(cfg.API.CORSOrigins))
	r.Use(api.BodyLimit)
	r.Use(api.MetricsMiddleware)

	r.Get("/health", healthHandler)
	r.Get("/health/live", healthHandler)
	var draining atomic.Bool
	r.Get("/health/ready", readinessHandler(nc, cfg, &draining))
	r.Method(http.MethodGet, "/metrics", promhttp.Handler())

	// Auth issuer is set up first so we can decide whether protected
	// routes get gated. JWT_SECRET present + AUTH_ENABLED=true → gate
	// the mutating + user-scoped surface. JWT_SECRET present alone
	// (AUTH_ENABLED=false) → /auth/* works for development but no
	// gating is applied. JWT_SECRET missing → no auth at all.
	authIssuer := setupAuth(rootCtx, cfg, log, r, sharedPool)

	handlers := &api.Handlers{Cache: cache, Broker: broker}
	handlers.MountPublic(r)

	// Alerts engine: subscribes to state.>, evaluates rules, delivers
	// triggers to the broker as StateKindAlert (so /ws/live carries
	// them) plus an in-process fanout sink for diagnostic /admin use.
	alertEng := alerts.NewEngine()
	alertEng.AddSink("broker", &api.BrokerSink{Broker: broker})
	if err := api.SubscribeAlertsToNATS(rootCtx, nc, alertEng); err != nil {
		log.Error("alerts subscribe failed", "err", err)
		os.Exit(1)
	}

	// Protected surface: simulate, alerts CRUD, backtest run. When
	// auth gating is on, every route inside this group requires a
	// valid bearer token.
	protected := chi.NewRouter()
	if cfg.Auth.Enabled && authIssuer != nil {
		protected.Use(auth.Middleware(authIssuer))
		log.Info("auth gate ON — /api/simulate, /api/alerts, /api/backtest require Bearer token")
	} else {
		log.Info("auth gate OFF — protected routes are open")
	}
	// Per-user rate limit on the protected surface. /api/simulate and
	// /api/backtest each carry a 30s deadline server-side, so without
	// a per-user gate a single account could fan out N concurrent
	// requests and saturate compute. Generous default — 60 req / min,
	// burst 30 — won't bother a real client; trips up obvious abuse.
	apiLimiter := auth.NewRateLimiter(1.0, 30)
	go func() {
		<-rootCtx.Done()
		apiLimiter.Close()
	}()
	protected.Use(apiLimiter.MiddlewareKeyed(auth.UserKeyOrIP))
	handlers.MountProtected(protected)
	auditSink := auth.NewSlogAuditSink(log.With("component", "audit"))
	(&api.AlertHandlers{Engine: alertEng, Audit: auditSink}).Mount(protected)
	r.Mount("/", protected)

	live := &api.LiveHandler{
		Broker:  broker,
		Cache:   cache,
		Log:     log,
		Origins: cfg.API.CORSOrigins,
	}
	r.Method(http.MethodGet, "/ws/live", live)

	// Replay WS handler — best-effort. If the shared pool is missing
	// or the publisher fails to construct, the rest of the api stays
	// up; only /ws/replay returns 503.
	if mgr := setupReplayManager(rootCtx, cfg, log, sharedPool); mgr != nil {
		rh := &replay.WSHandler{Manager: mgr, Log: log, Origins: cfg.API.CORSOrigins}
		r.Method(http.MethodGet, "/ws/replay/*", rh)
		log.Info("replay manager ready")
	} else {
		log.Warn("replay manager unavailable; /ws/replay disabled")
	}

	// Backtest endpoint — requires Postgres for the historical
	// dealer_state_1s table compute writes. Mounted inside the
	// protected group so AUTH_ENABLED=true gates it too.
	if sharedPool != nil {
		(&api.BacktestHandlers{Pool: sharedPool}).Mount(protected)
		log.Info("backtest endpoint mounted")
	} else {
		log.Warn("backtest disabled (no postgres pool)")
	}

	srv := &http.Server{
		Addr:              cfg.API.ListenAddr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // 0 for streaming + WS upgrade
		IdleTimeout:       120 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Info("api listening", "addr", cfg.API.ListenAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	select {
	case err := <-serverErr:
		log.Error("server crashed", "err", err)
		os.Exit(1)
	case sig := <-stop:
		log.Info("shutdown signal received", "signal", sig.String())
	}

	// Phase 1: flip readiness to draining and wait the configured grace
	// so load balancers / k8s pull this instance from rotation BEFORE
	// any in-flight request gets cut. Default 5s — covers a 1-2s probe
	// interval with margin. Skipped when SHUTDOWN_DRAIN_DELAY=0.
	draining.Store(true)
	drainDelay := 5 * time.Second
	if v := os.Getenv("SHUTDOWN_DRAIN_DELAY"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			drainDelay = d
		}
	}
	if drainDelay > 0 {
		log.Info("draining: /health/ready now reports 503", "delay", drainDelay.String())
		time.Sleep(drainDelay)
	}

	// Phase 2: stop accepting new connections, finish in-flight ones.
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer shutdownCancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", "err", err)
		os.Exit(1)
	}
	log.Info("api stopped")
}

func healthHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"status":"ok","service":"api"}`))
}

// readinessHandler reports whether the api binary is ready to serve
// real traffic. Checks NATS reachability and Postgres reachability.
// Returns 200 with per-dependency status when all green, 503 otherwise.
//
// Liveness (/health) only signals "process up". Readiness signals
// "dependencies up" — the orchestrator should withhold traffic until
// this returns 200. Using this instead of /health for k8s readinessProbe
// avoids restart loops when Postgres is briefly slow.
//
// During graceful shutdown, draining flips to true; readiness returns
// 503 with status="draining" so the load balancer pulls this instance
// from rotation before in-flight requests time out.
func readinessHandler(nc *nats.Conn, cfg *config.Config, draining *atomic.Bool) http.HandlerFunc {
	return readinessHandlerForState(
		draining,
		func() (bool, string) {
			if nc != nil && nc.IsConnected() {
				return true, ""
			}
			msg := "not connected"
			if nc != nil {
				if le := nc.LastError(); le != nil {
					msg = le.Error()
				} else {
					msg = nc.Status().String()
				}
			}
			return false, msg
		},
		func(ctx context.Context) (bool, string) {
			pool, err := pgxpool.New(ctx, cfg.Postgres.DSN())
			if err != nil {
				return false, "pool: " + err.Error()
			}
			defer pool.Close()
			if perr := pool.Ping(ctx); perr != nil {
				return false, "ping: " + perr.Error()
			}
			return true, ""
		},
	)
}

// readinessHandlerForState is the testable form. draining can be nil
// (always-ready except for dep failure); pass a real flag in production
// so shutdown flips it.
func readinessHandlerForState(draining *atomic.Bool,
	natsCheck func() (bool, string),
	postgresCheck func(context.Context) (bool, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		type depStatus struct {
			OK    bool   `json:"ok"`
			Error string `json:"error,omitempty"`
		}
		out := struct {
			Status  string               `json:"status"`
			Service string               `json:"service"`
			Deps    map[string]depStatus `json:"deps"`
		}{
			Service: "api",
			Deps:    make(map[string]depStatus, 2),
		}
		if draining != nil && draining.Load() {
			out.Status = "draining"
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(out)
			return
		}
		allOK := true

		if ok, msg := natsCheck(); ok {
			out.Deps["nats"] = depStatus{OK: true}
		} else {
			allOK = false
			out.Deps["nats"] = depStatus{Error: msg}
		}

		pingCtx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if ok, msg := postgresCheck(pingCtx); ok {
			out.Deps["postgres"] = depStatus{OK: true}
		} else {
			allOK = false
			out.Deps["postgres"] = depStatus{Error: msg}
		}

		w.Header().Set("Content-Type", "application/json")
		if allOK {
			out.Status = "ready"
			w.WriteHeader(http.StatusOK)
		} else {
			out.Status = "not_ready"
			w.WriteHeader(http.StatusServiceUnavailable)
		}
		_ = json.NewEncoder(w).Encode(out)
	}
}

// readinessHandlerFor is kept as the back-compat entry point used by
// existing tests — always reports ready / not_ready with no draining.
func readinessHandlerFor(natsCheck func() (bool, string),
	postgresCheck func(context.Context) (bool, string)) http.HandlerFunc {
	return readinessHandlerForState(nil, natsCheck, postgresCheck)
}

// setupAuth mounts /auth/{signup,login,me} when JWT_SECRET is set and
// the shared pool is healthy. Returns the issuer (or nil when auth is
// disabled). Pool lifetime is owned by main; setupAuth doesn't close it.
func setupAuth(ctx context.Context, cfg *config.Config, log *slog.Logger, r chi.Router, pool *pgxpool.Pool) *auth.Issuer {
	if cfg.Auth.JWTSecret == "" {
		log.Info("auth disabled (no JWT_SECRET set)")
		return nil
	}
	if pool == nil {
		log.Warn("auth disabled (no postgres pool)")
		return nil
	}
	issuer := auth.NewIssuer(cfg.Auth.JWTSecret)
	store := auth.NewPgStore(pool)
	refreshStore := auth.NewPgRefreshTokenStore(pool)
	// Per-IP rate limit: 5 burst, refilled at 1 token / 12s. Keeps
	// /signup and /login resilient to brute force without affecting
	// legitimate one-off use.
	limiter := auth.NewRateLimiter(1.0/12.0, 5)
	go func() {
		<-ctx.Done()
		limiter.Close()
	}()
	h := &auth.Handlers{
		Store:        store,
		RefreshStore: refreshStore,
		Issuer:       issuer,
		Limiter:      limiter,
		Audit:        auth.NewSlogAuditSink(log.With("component", "audit")),
	}
	h.Mount(r)
	r.With(auth.Middleware(issuer)).Get("/auth/me", h.MeHandler())
	log.Info("auth wired",
		"enabled_gate", cfg.Auth.Enabled,
		"rate_limit", "5/burst, 1/12s",
		"access_ttl", auth.AccessTokenTTL.String(),
		"refresh_ttl", auth.RefreshTokenTTL.String(),
	)
	return issuer
}

// setupReplayManager wires the dependencies a replay session needs:
// the shared pgxpool for the historical reader and a bus.Publisher to
// re-emit ticks onto the same NATS subjects compute consumes from.
// Returns nil if either dependency is missing — the api binary stays
// up without the replay surface in that case. Pool lifetime is owned
// by main; the publisher's Close runs on ctx done.
func setupReplayManager(ctx context.Context, cfg *config.Config, log *slog.Logger, pool *pgxpool.Pool) *replay.Manager {
	if pool == nil {
		return nil
	}
	pub, err := bus.NewPublisher(ctx, cfg.NATS.URL)
	if err != nil {
		log.Warn("replay: nats publisher init failed", "err", err)
		return nil
	}
	go func() {
		<-ctx.Done()
		_ = pub.Close()
	}()

	rd := replay.NewReader(pool)
	return replay.NewManager(rd, pub, log.With("component", "replay"), replay.ManagerOpts{})
}

// corsMiddleware emits permissive CORS headers for the configured origins.
// Empty list = allow any origin (development).
func corsMiddleware(origins []string) func(http.Handler) http.Handler {
	allowAny := len(origins) == 0
	allowed := make(map[string]struct{}, len(origins))
	for _, o := range origins {
		allowed[o] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin != "" {
				if allowAny {
					w.Header().Set("Access-Control-Allow-Origin", origin)
				} else if _, ok := allowed[origin]; ok {
					w.Header().Set("Access-Control-Allow-Origin", origin)
				}
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
				w.Header().Set("Access-Control-Max-Age", "300")
			}
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func requestLogger(log interface {
	Info(msg string, args ...any)
}) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)
			log.Info("http",
				"method", r.Method,
				"path", r.URL.Path,
				"status", ww.Status(),
				"bytes", ww.BytesWritten(),
				"duration_ms", time.Since(start).Milliseconds(),
				"req_id", middleware.GetReqID(r.Context()),
				"trace_id", trace.FromContext(r.Context()),
			)
		})
	}
}

// traceMiddleware extracts an upstream trace id from X-Trace-ID, falling
// back to chi's request id, otherwise generates a fresh one. The id is
// stashed on the request context (via trace.WithID) and echoed back on
// the response so clients can correlate.
func traceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := trace.FromHTTP(r)
		if id == "" {
			if reqID := middleware.GetReqID(r.Context()); reqID != "" {
				id = reqID
			} else {
				id = trace.NewID()
			}
		}
		w.Header().Set(trace.HeaderName, id)
		ctx := trace.WithID(r.Context(), id)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
