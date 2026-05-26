package auth

import (
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

// Prometheus metrics for the auth surface. Cardinality is bounded —
// only the result label varies. Per-user / per-email labels would
// blow cardinality on a public signup page.
var (
	loginAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "flowgreeks_auth_login_attempts_total",
		Help: "Total /auth/login attempts, by result.",
	}, []string{"result"}) // ok | fail | locked

	signupAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "flowgreeks_auth_signup_attempts_total",
		Help: "Total /auth/signup attempts, by result.",
	}, []string{"result"}) // ok | fail

	refreshAttempts = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "flowgreeks_auth_refresh_attempts_total",
		Help: "Total /auth/refresh attempts, by result.",
	}, []string{"result"}) // ok | fail | reuse_detected

	logouts = promauto.NewCounter(prometheus.CounterOpts{
		Name: "flowgreeks_auth_logouts_total",
		Help: "Total /auth/logout invocations (idempotent; includes empty-body calls).",
	})

	accountLockouts = promauto.NewCounter(prometheus.CounterOpts{
		Name: "flowgreeks_auth_account_lockouts_total",
		Help: "Total times an account crossed the LockoutThreshold and entered a lock window.",
	})
)

// recordLogin observes the outcome of a login attempt.
func recordLogin(result string) {
	loginAttempts.WithLabelValues(result).Inc()
}

func recordSignup(result string) {
	signupAttempts.WithLabelValues(result).Inc()
}

func recordRefresh(result string) {
	refreshAttempts.WithLabelValues(result).Inc()
}

func recordLogout() { logouts.Inc() }

func recordLockoutTrip() { accountLockouts.Inc() }
