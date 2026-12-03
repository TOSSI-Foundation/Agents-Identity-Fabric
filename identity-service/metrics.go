// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Prometheus metrics for identity-service. /metrics is served by the same listener
// as the API, so with control-plane mTLS on, a scraper needs an allowlisted client
// certificate. That is why monitoring/prometheus.yml does not scrape it by default.
package main

import (
	"net/http"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
)

const namespace = "aif_identity"

var (
	// httpRequestDuration times every HTTP request by route pattern, method,
	// and status — the overall "how fast does the API respond" view.
	httpRequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "http_request_duration_seconds",
		Help:      "HTTP request duration, in seconds, by route/method/status.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"route", "method", "status"})

	httpRequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "http_requests_total",
		Help:      "Total HTTP requests by route/method/status.",
	}, []string{"route", "method", "status"})

	// enrollStepDuration breaks CreateAgent (the actual "issue a credential"
	// operation — closest thing this system has to "token generation") into
	// its four sub-steps, so a slow enrollment can be attributed to the CA,
	// the ledger, or the wallet instead of just "CreateAgent was slow."
	enrollStepDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: namespace,
		Name:      "enroll_step_duration_seconds",
		Help:      "Duration of each sub-step of agent enrollment, in seconds.",
		Buckets:   prometheus.DefBuckets,
	}, []string{"step"}) // ca_register | ca_enroll | ledger_register | wallet_store

	agentsEnrolledTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "agents_enrolled_total",
		Help:      "Total agents successfully enrolled (cert + DID issued).",
	})

	agentsRevokedTotal = promauto.NewCounter(prometheus.CounterOpts{
		Namespace: namespace,
		Name:      "agents_revoked_total",
		Help:      "Total agents successfully revoked.",
	})
)

// observeEnrollStep records how long one CreateAgent sub-step took.
func observeEnrollStep(step string, start time.Time) {
	enrollStepDuration.WithLabelValues(step).Observe(time.Since(start).Seconds())
}

// statusRecorder wraps http.ResponseWriter to capture the status code written,
// since the standard library gives no way to read it back after the fact.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// withMetrics wraps a handler with a duration + count observation under the
// given route label. The label is supplied explicitly at registration time
// (in newRouter) rather than read back from the request, since net/http's
// ServeMux does not expose the pattern that matched to the handler — this
// keeps cardinality fixed and correct (e.g. "/agents/{id}", not one series
// per literal agent ID).
func withMetrics(route string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		h(rec, r)

		status := strconv.Itoa(rec.status)
		httpRequestDuration.WithLabelValues(route, r.Method, status).Observe(time.Since(start).Seconds())
		httpRequestsTotal.WithLabelValues(route, r.Method, status).Inc()
	}
}
